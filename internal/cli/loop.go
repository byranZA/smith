package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/prepare"
	"github.com/byranZA/smith/internal/preset"
	"github.com/byranZA/smith/internal/repofile"
	"github.com/byranZA/smith/internal/secret"
	"github.com/byranZA/smith/internal/session"
	"github.com/byranZA/smith/internal/stack"
	"github.com/byranZA/smith/internal/staging"
	"github.com/byranZA/smith/internal/tracker"
	"github.com/byranZA/smith/internal/workbench"
	"github.com/byranZA/smith/internal/workspace"
)

// loopWiring is what the loop verbs reach the outside world through: the
// tracker, agent launches and lookup, the workbench and pushes, the
// preparation of each task worktree, the hostname, and the git, config home and working directory that locate the repo file.
// On a box it also reaches gh in a repo's clone, the box's configuration and
// staging root, tmux and mise, and to relay a run to a box it reaches ssh,
// declares this smith's version and reacts to a box refusing it for skew.
type loopWiring struct {
	gh       tracker.Runner
	ghIn     func(dir string) tracker.Runner
	box      boxResolver
	root     string
	tmux     session.Runner
	launcher loop.Launcher
	bench    func(ctx context.Context, dir string, req workbench.Request) (loop.Bench, workbench.Lag, error)
	plan     func(ctx context.Context, dir string, req workbench.Request) (branch, base string, err error)
	pusher   func(dir string) loop.Pusher
	preparer loop.Preparer
	// newStack makes the stack a run on a box brings up and down, holding the
	// lease key names in state for branch; nil means a run has none to make.
	newStack func(state, key, branch string) runStack
	// state locates the state home the stack lease lives in; nil takes no
	// lease.
	state    func() (string, error)
	lookPath func(name string) (string, error)
	mise     session.Runner
	hostname func() (string, error)
	git      repofile.Runner
	home     homeResolver
	workdir  workdirResolver
	ssh      connection.Exec
	stage    connection.Exec
	version  string
	skew     skew
	term     terminal
	// signIn runs an agent's status command where the loop runs, and now reads
	// the clock; with no signIn a run checks no sign-in.
	signIn statusRunner
	now    func() time.Time
}

// runStack is the stack a run owns: it brings the stack up and down, and takes
// down one a dead run left behind.
type runStack interface {
	loop.Stacker
	loop.Recoverer
}

// systemLoop is the loop wiring of the operator's own machine: the real gh,
// agents started as processes on smith's own terminal under their task
// worktree's mise, the real git keeping
// the workbench and pushing to origin, the real PATH and the real hostname.
func systemLoop() loopWiring {
	mise := systemMise()
	return loopWiring{
		gh:       connection.System(),
		ghIn:     func(dir string) tracker.Runner { return dirExec{dir: dir} },
		box:      stagedBoxConfig,
		root:     staging.Root,
		tmux:     connection.System(),
		launcher: loop.Process{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Mise: mise},
		bench:    systemBench(os.Getenv),
		plan: func(ctx context.Context, dir string, req workbench.Request) (string, string, error) {
			return workbench.Plan(ctx, connection.System(), dir, req)
		},
		pusher:   func(dir string) loop.Pusher { return loop.Origin{Git: connection.System(), Dir: dir} },
		preparer: prepare.Preparer{Command: connection.System(), Mise: mise},
		newStack: func(state, key, branch string) runStack {
			return &stack.Stack{Command: prepare.Preparer{Command: connection.System(), Mise: mise}, State: state, Key: key, Branch: branch}
		},
		state:    func() (string, error) { return workbench.StateHome(os.Getenv) },
		lookPath: exec.LookPath,
		mise:     connection.System(),
		hostname: os.Hostname,
		git:      connection.System(),
		home:     userConfigHome,
		workdir:  currentDir,
		ssh:      connection.System(),
		stage:    connection.System(),
		version:  resolveVersion(),
		skew:     operatorSkew(),
		term:     secret.NewStdTerminal(),
		signIn:   runStatusCommand,
		now:      time.Now,
	}
}

// systemBench returns what sets up the workbench for req in the repo dir is
// in, with the real git and the state home getenv's environment places, and
// returns how far an adopted work branch is behind its base.
func systemBench(getenv func(string) string) func(ctx context.Context, dir string, req workbench.Request) (loop.Bench, workbench.Lag, error) {
	return func(ctx context.Context, dir string, req workbench.Request) (loop.Bench, workbench.Lag, error) {
		state, err := workbench.StateHome(getenv)
		if err != nil {
			return nil, workbench.Lag{}, fmt.Errorf("set up the work branch for #%d: %w", req.Number, err)
		}
		bench, err := workbench.Setup(ctx, connection.System(), dir, state, req)
		if err != nil {
			return nil, workbench.Lag{}, fmt.Errorf("set up the work branch for #%d: %w", req.Number, err)
		}
		return bench, bench.Lag(), nil
	}
}

// systemMise names the mise executable task worktrees on this machine are
// prepared with and their agents run under: the one a session runs under, when
// it is installed where smith installs it or is on PATH, and empty otherwise,
// which skips the toolchain step and runs agents directly.
func systemMise() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	exe, err := exec.LookPath(workspace.SessionMise(home))
	if err != nil {
		return ""
	}
	return exe
}

// newLoopCmd builds `smith loop`, the verbs that work a spec's tasks, or a
// single task, in the repo smith is run from, reading the tracker through gh.
// Each runs where smith is invoked; on a box, `loop run --repo` starts the run
// in a loop-driven session instead, and `loop run <box>` relays it there.
func newLoopCmd(w loopWiring) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "loop",
		Short: "Work a spec's tasks, or a single task, with a coding agent, one task at a time",
	}
	cmd.AddCommand(newLoopListCmd(w), newLoopRunCmd(w), newLoopPromptCmd())
	return cmd
}

// repo locates the git repo smith is run from, the one whose repo file and
// ejected loop prompt the loop verbs read.
func (w loopWiring) repo(ctx context.Context) (repofile.Repo, error) {
	home, err := w.home()
	if err != nil {
		return repofile.Repo{}, err
	}
	dir, err := w.workdir()
	if err != nil {
		return repofile.Repo{}, err
	}
	repo, err := repofile.Locate(ctx, w.git, dir, home)
	if err != nil {
		return repofile.Repo{}, fmt.Errorf("locate repo: %w", err)
	}
	return repo, nil
}

// onBox reports whether smith is running on a box, where a repo's stack is always on.
func (w loopWiring) onBox(cmd *cobra.Command, verb string, args []string) (bool, error) {
	if w.box == nil {
		return false, nil
	}
	_, err := w.box(invocation(cmd, verb, args))
	var absent *staging.AbsentError
	if errors.As(err, &absent) {
		provisioned, err := staging.Provisioned(w.root)
		if err != nil {
			return false, fmt.Errorf("identify box: %w", err)
		}
		return provisioned, nil
	}
	return err == nil, err
}

// personal reads the synced loop file on a box or the operator's file locally.
func (w loopWiring) personal(onBox bool) (loopfile.File, error) {
	if onBox {
		file, _, err := staging.LoadLoop(w.root)
		if err != nil {
			return loopfile.File{}, fmt.Errorf("resolve loop settings: %w", err)
		}
		return file, nil
	}
	home, err := w.home()
	if err != nil {
		return loopfile.File{}, err
	}
	file, err := loopfile.Load(home)
	if errors.Is(err, os.ErrNotExist) {
		return loopfile.File{}, fmt.Errorf("%w, run smith init to create it", err)
	}
	if err != nil {
		return loopfile.File{}, fmt.Errorf("resolve loop settings: %w", err)
	}
	return file, nil
}

// repoFile reads the shared settings from the invocation checkout.
func (w loopWiring) repoFile(ctx context.Context) (repofile.File, error) {
	repo, err := w.repo(ctx)
	if err != nil {
		return repofile.File{}, fmt.Errorf("resolve loop settings: %w", err)
	}
	file, err := repofile.Load(repo)
	if err != nil {
		return repofile.File{}, fmt.Errorf("resolve loop settings: %w", err)
	}
	return file, nil
}

// prompt loads the loop prompt for the repo smith is run from: its ejected
// copy when it has one, otherwise the built-in.
func (w loopWiring) prompt(ctx context.Context) (loop.Prompt, error) {
	repo, err := w.repo(ctx)
	if err != nil {
		return "", fmt.Errorf("load loop prompt: %w", err)
	}
	return promptIn(repo)
}

// reviewPrompt loads the review prompt for the repo smith is run from, and
// reports whether the repo ejected one: its copy when it has one, otherwise
// the built-in.
func (w loopWiring) reviewPrompt(ctx context.Context) (prompt loop.ReviewPrompt, ejected bool, err error) {
	repo, err := w.repo(ctx)
	if err != nil {
		return "", false, fmt.Errorf("load review prompt: %w", err)
	}
	return reviewPromptIn(repo)
}

// reviewPromptIn loads the review prompt as repo's checkout holds it.
func reviewPromptIn(repo repofile.Repo) (loop.ReviewPrompt, bool, error) {
	prompt, ejected, err := loop.LoadReviewPrompt(repo.ReviewPromptPath())
	if err != nil {
		return "", false, fmt.Errorf("load review prompt: %w", err)
	}
	return prompt, ejected, nil
}

// promptIn loads the loop prompt as repo's checkout holds it: its ejected copy
// when it has one, otherwise the built-in.
func promptIn(repo repofile.Repo) (loop.Prompt, error) {
	prompt, err := loop.LoadPrompt(repo.PromptPath())
	if err != nil {
		return "", fmt.Errorf("load loop prompt: %w", err)
	}
	return prompt, nil
}

// origin returns the pusher that pushes the work branch from the repo smith
// is run in, or nil when settings turn pushing off.
func (w loopWiring) origin(settings loop.Settings) (loop.Pusher, error) {
	if !settings.Pushes() {
		return nil, nil
	}
	dir, err := w.workdir()
	if err != nil {
		return nil, fmt.Errorf("find the repo to push from: %w", err)
	}
	return w.pusher(dir), nil
}

// workbench sets up the work branch for execution in the repo smith is run
// in, the one branch names or, when it is empty, the execution's own, cutting a
// missing one from base, or from origin's default branch when base is empty,
// before any agent runs, and returns how far an adopted one is behind its base.
func (w loopWiring) workbench(ctx context.Context, execution tracker.Execution, branch, base string) (loop.Bench, workbench.Lag, error) {
	dir, err := w.workdir()
	if err != nil {
		return nil, workbench.Lag{}, fmt.Errorf("find the repo to work in: %w", err)
	}
	return w.bench(ctx, dir, workbench.Request{Number: execution.Number, Title: execution.Title, Branch: branch, Base: base})
}

// warnOfLabels writes a warning for each triage label the repo file sets that
// the repo lacks, or for a label check that could not run, and goes on.
func warnOfLabels(cmd *cobra.Command, repo loop.LabelLister, s loop.Settings) error {
	for _, warning := range loop.LabelWarnings(cmd.Context(), repo, s) {
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "smith: warning: %s\n", warning); err != nil {
			return fmt.Errorf("write warning: %w", err)
		}
	}
	return nil
}

// lagWarning renders the warning line for a work branch with lag behind its
// base, or that its lag could not be found, and is empty when neither holds.
func lagWarning(branch string, lag workbench.Lag) string {
	if lag.Err != nil {
		return fmt.Sprintf("smith: warning: could not check whether work branch %s is behind origin/%s: %v\n", branch, lag.Base, lag.Err)
	}
	if lag.Commits == 0 {
		return ""
	}
	commits := "commits"
	if lag.Commits == 1 {
		commits = "commit"
	}
	return fmt.Sprintf("smith: warning: work branch %s is %d %s behind origin/%s: merge or rebase origin/%s into it\n", branch, lag.Commits, commits, lag.Base, lag.Base)
}

// presetFields formats each preset setting with its origin or as unset.
func presetFields(p preset.Resolved) (string, string, string, string) {
	if p.Origin == "" {
		return "unset", "unset", "unset", "unset"
	}
	model, effort := p.Model, p.Effort
	model.Value = cmp.Or(model.Value, "the agent's own default")
	effort.Value = cmp.Or(effort.Value, "the agent's own default")
	name := config.Value{Value: cmp.Or(p.Name, "one-off"), Origin: p.Origin}
	return name.String(), p.Agent.String(), model.String(), effort.String()
}

// presetSummary names a resolved preset and the origin of each agent setting.
func presetSummary(p preset.Resolved) string {
	name, agent, model, effort := presetFields(p)
	return fmt.Sprintf("%s, agent %s, model %s, effort %s", name, agent, model, effort)
}

// reviewReport shows the reviewer or the reason this execution skips review.
func reviewReport(s loop.Settings, choices preset.Choice, execution tracker.Execution, interactive bool) string {
	review, enabled := choices.Review()
	switch {
	case s.NoReview:
		return "off (--no-review)"
	case !enabled:
		return "off (built-in default)"
	case interactive:
		return "off (--interactive)"
	}
	if reason := loop.ReviewBlock(execution); reason != "" {
		return "off (" + reason + ")"
	}
	return presetSummary(review)
}

// settingsReport shows the work preset, review choice, task overrides and run settings.
func settingsReport(s loop.Settings, choices preset.Choice, execution tracker.Execution, interactive bool) string {
	var b strings.Builder
	name, agent, model, effort := presetFields(s.Preset)
	fmt.Fprintf(&b, "preset: %s\nagent:  %s\nmodel:  %s\neffort: %s\n", name, agent, model, effort)
	fmt.Fprintf(&b, "review: %s\n", reviewReport(s, choices, execution, interactive))
	for _, task := range loop.Handable(execution, interactive) {
		if len(task.Presets) == 0 {
			continue
		}
		overrides, err := choices.Task(task)
		if err != nil {
			fmt.Fprintf(&b, "warning: %v\n", err)
			continue
		}
		if overrides.Origin == config.FromTaskLabel {
			fmt.Fprintf(&b, "task #%d: %s\n", task.Number, presetSummary(overrides))
		}
	}
	fmt.Fprintf(&b, "push:   %s\ncap:    %s\nattempts: %s\n", s.Push, s.Cap, s.Attempts)
	if s.Stacks() {
		fmt.Fprintf(&b, "stack:  %s\n", s.Stack)
	} else if s.StackDeclared {
		b.WriteString("stack:  off (--stack turns it on)\n")
	}
	labels := []struct {
		name  string
		value config.Value
	}{{"agent", s.AgentLabel}, {"human", s.HumanLabel}, {"spec", s.SpecLabel}}
	var named []string
	set := false
	for _, label := range labels {
		named = append(named, label.name+" "+label.value.String())
		set = set || label.value.Origin == config.FromRepoFile
	}
	if set {
		fmt.Fprintf(&b, "labels: %s\n", strings.Join(named, ", "))
	}
	return b.String()
}

// newLoopPromptCmd builds `smith loop prompt [role]`, which prints the
// built-in prompt of a role, work by default, with its placeholders unfilled,
// whether or not the repo has ejected its own. Ejecting is saving this output
// as .smith/prompt.md, or .smith/review.md for the review, which smith itself
// never writes.
func newLoopPromptCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "prompt [work|review]",
		Annotations: verbTraits(false, false, false),
		Short:       "Print a built-in loop prompt, to eject or diff against",
		Long: `Print the prompt the loop hands the agent of a role, as built into smith, with
its placeholders unfilled. The role is work, the default, for each task's
agent, or review, for the review agent. It prints the built-in one even when
the repo has its own: save the output as .smith/prompt.md (work) or
.smith/review.md (review) to eject it, or diff a repo's prompt against it.

` + exits(0, 1),
		Example: `  smith loop prompt > .smith/prompt.md
  smith loop prompt review > .smith/review.md
  smith loop prompt | diff - .smith/prompt.md`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var text string
			switch role := append(args, "work")[0]; role {
			case "work":
				text = string(loop.BuiltinPrompt())
			case "review":
				text = string(loop.BuiltinReviewPrompt())
			default:
				return reportInvalid(cmd, fmt.Errorf("unknown role %q: the roles with a prompt are work and review", role))
			}
			if _, err := fmt.Fprint(cmd.OutOrStdout(), text); err != nil {
				return fmt.Errorf("write loop prompt: %w", err)
			}
			return nil
		},
	}
}

// newLoopRunCmd builds `smith loop run <issue>`, which works a spec's tasks,
// or a single task, with a coding agent, or hands one task to an attached agent
// with --interactive. Each task is worked in a worktree of its own and landed
// on the execution's work branch, never in the checkout smith is run from. It
// exits 0 only when the execution is complete or the interactive run's task
// was closed. On a box, --repo starts the run in a loop-driven session instead
// and returns once it is live; a leading box relays the run to that box. An
// --interactive run with nobody at the terminal refuses before anything else.
func newLoopRunCmd(w loopWiring) *cobra.Command {
	limits := loop.DefaultLimits()
	var flags loop.Flags
	var interactive, noPush, inSession bool
	var branch, base, repo string
	cmd := &cobra.Command{
		Use:         "run [<box>] <issue>",
		Annotations: verbTraits(true, true, false),
		Short:       "Work a spec's tasks, or a single task, to completion with a coding agent, on a work branch of its own",
		Long: help(`Work an execution, a spec's tasks or a single task, handing each available
task to a coding agent in its own task worktree, so no agent works in the
checkout the loop runs from. Each closed task is merged into the execution's
work branch, which is pushed to origin. A clean checkout that has the work
branch checked out, the one the loop runs from included, is fast-forwarded
with it. --interactive hands the next task alone to an agent attached to this
terminal. Run here in the foreground, it exits 0 only when the execution is
complete, or the interactive run's task was closed.

Interactive work, unattended work and review request maximum permissions even
locally, with or without a stack. --interactive lets you steer the work at the
terminal. Upgrading smith can remove individual command approvals in interactive
runs. Claude uses --permission-mode bypassPermissions. Mandatory CLI and
environment restrictions still apply.

On your personal machine, the agent can reach your files, credentials and other
repos. On a box it can use passwordless sudo and reach other repos and
provisioned secrets. A worktree offers no isolation. Use a dedicated environment
with scoped credentials for isolation.

Run smith init to create ~/.smith/loop.yaml on your machine.
Each relayed run syncs your current loop file to /etc/smith/loop.yaml on the
box. Direct runs use the last copy synced by setup or relay. Each session
keeps its own settings from preflight through completion.
Choose an agent with --agent or a preset with --preset. Otherwise each task
uses its preset:<name> label, then roles.work. Set roles.review to enable
review of a completed unattended execution.
--agent and --preset pin work and any configured review to one preset.
--model alone pins every task to roles.work and sets the model for both roles.
Review keeps its agent. --effort alone keeps task labels in effect.
Every task for an agent needs a choice before any agent starts.

On a box, --repo starts the run as a loop-driven session in that repo and
returns once the session is live: exit 0 then means the session started, not
that any task was worked. A leading box relays the run over ssh to the smith
installed on that box, which exits with its own code, so a relayed run that
starts its session exits 0 the same way. A box running another version of
smith refuses the relay, which exits 6 unless the box is converged and the run
started again.`, "With nobody at the terminal, --interactive refuses at once, naming the run without it.", skewHelp) + "\n\n" + exits(0, 1, 6),
		Example: `  smith loop run 42 --agent claude
  smith loop run 42 --interactive
  smith loop run devbox 42 --repo api`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			box, args := leading(args, 1)
			if interactive && flags.NoReview {
				return reportInvalid(cmd, errors.New("--no-review cannot be combined with --interactive: an interactive run never reviews"))
			}
			if interactive && !attended(w.term) {
				return refuseUnattended(cmd, "loop run --interactive", attachedInstead(cmd, box, args))
			}
			ref, err := tracker.ParseRef(args[0])
			if err != nil {
				return reportInvalid(cmd, err)
			}
			if err := checkLimits(limits); err != nil {
				return reportInvalid(cmd, err)
			}
			if cmd.Flags().Changed("max-iterations") {
				flags.MaxIterations = &limits.MaxIterations
			}
			if cmd.Flags().Changed("max-attempts") {
				flags.MaxAttempts = &limits.MaxAttempts
			}
			if noPush {
				off := false
				flags.Push = &off
			}
			if box != "" {
				if flags.Stack {
					return reportInvalid(cmd, fmt.Errorf("--stack cannot be used with box %s: a box always runs its stack", box))
				}
				return w.relayRun(cmd, box, sessionRun{issue: args[0], repo: repo, interactive: interactive})
			}
			if repo != "" {
				return w.startSession(cmd, ref, sessionRun{issue: args[0], repo: repo, branch: branch, base: base, interactive: interactive, flags: flags})
			}
			onBox, err := w.onBox(cmd, "loop run", typed(cmd, []string{fmt.Sprint(ref.Number)}))
			if err != nil {
				return reportInvalid(cmd, err)
			}
			flags.Stack = flags.Stack || onBox
			l := loop.Loop{Progress: cmd.ErrOrStderr(), Limits: limits, Launcher: w.launcher, Preparer: w.preparer, Hostname: w.hostname, Box: invocation(cmd, "loop run", nil).Box}
			var personal loopfile.File
			if inSession {
				record, openErr := w.openSessionRecord(cmd.Context())
				if openErr != nil {
					return reportInvalid(cmd, openErr)
				}
				l.Recorder = sessionRecorder{record: record}
				personal, err = sessionPersonal(record)
			} else {
				personal, err = w.personal(onBox)
			}
			if err != nil {
				return abort(cmd, l, ref, tracker.Execution{}, interactive, err)
			}
			execution, err := w.prepare(cmd, ref, &l, flags, branch, base, interactive, personal)
			if err != nil {
				return abort(cmd, l, ref, execution, interactive, err)
			}
			report, succeeded, err := runLoop(cmd.Context(), l, execution, interactive)
			if err != nil {
				return reportInvalid(cmd, err)
			}
			if _, err := fmt.Fprint(cmd.OutOrStdout(), report); err != nil {
				return fmt.Errorf("write report: %w", err)
			}
			if !succeeded {
				return &exitError{code: 1}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&flags.Preset.Preset, "preset", "", "the preset to hand every task to, over the work preset")
	cmd.Flags().StringVar(&flags.Preset.Agent, "agent", "", "the agent to hand each task to, in a one-off preset that takes its model from --model alone")
	cmd.Flags().StringVar(&flags.Preset.Model, "model", "", "sets the model for work and review. With --agent, both use that agent. Without --agent, pins tasks to roles.work and keeps the review agent")
	cmd.Flags().StringVar(&flags.Preset.Effort, "effort", "", "how hard the agent thinks (low, medium, high), over the preset's")
	cmd.Flags().BoolVar(&flags.NoReview, "no-review", false, "skip the review of a complete execution for this run, leaving it unmarked so a later run reviews it")
	cmd.Flags().IntVar(&limits.MaxIterations, "max-iterations", limits.MaxIterations, "most agent runs the loop makes in all (default: no cap; 0 is no cap)")
	cmd.Flags().IntVar(&limits.MaxAttempts, "max-attempts", limits.MaxAttempts, "most agent runs each task or review gets (default: 2)")
	cmd.Flags().BoolVar(&interactive, "interactive", false, "run the next task alone, with the agent attached to this terminal")
	cmd.Flags().StringVar(&branch, "branch", "", "the work branch, used exactly as named (default: the spec's or task's smith/<n>-<slug> branch)")
	cmd.Flags().StringVar(&base, "base", "", "the branch on origin a new work branch is cut from (default: origin's default branch)")
	cmd.Flags().BoolVar(&flags.Stack, "stack", false, "off a box, bring the repo file's stack up before the agent and down at the end, as a box always does")
	cmd.Flags().BoolVar(&noPush, "no-push", false, "push nothing after each closed task, over the repo file")
	cmd.Flags().StringVar(&repo, "repo", "", "on a box, the repo to start a loop-driven session in, rather than running here")
	cmd.Flags().BoolVar(&inSession, inSessionFlag, false, "the run is a loop-driven session's root process, recording how it ends in the session record")
	if err := cmd.Flags().MarkHidden(inSessionFlag); err != nil {
		panic(fmt.Sprintf("hide --%s: %v", inSessionFlag, err))
	}
	return cmd
}

// prepare runs a loop run's preflight here and sets up its work branch,
// filling l in as it goes, and returns the execution it admitted. On a
// refusal, which may already be reported on cmd, l holds as much as was set
// up and the execution is what was admitted, if anything, so the run can be
// aborted. Interactive, it checks only the agent of the task it will hand out.
func (w loopWiring) prepare(cmd *cobra.Command, ref tracker.Ref, l *loop.Loop, flags loop.Flags, branch, base string, interactive bool, personal loopfile.File) (tracker.Execution, error) {
	file, err := w.repoFile(cmd.Context())
	if err != nil {
		return tracker.Execution{}, err
	}
	settings, presets, err := loop.ResolveSettings(flags, file, personal)
	if err != nil {
		return tracker.Execution{}, fmt.Errorf("resolve loop settings: %w", err)
	}
	if flags.NoReview {
		_, l.NoReview = presets.Review()
		presets = presets.WithoutReview()
	}
	prompt, err := w.prompt(cmd.Context())
	if err != nil {
		return tracker.Execution{}, err
	}
	reviewPrompt, ejected, err := w.reviewPrompt(cmd.Context())
	if err != nil {
		return tracker.Execution{}, err
	}
	if err := w.refuseHeldStack(cmd, settings); err != nil {
		return tracker.Execution{}, err
	}
	admitted, err := w.admit(cmd, ref, settings, w.gh, interactive)
	if err != nil {
		return tracker.Execution{}, err
	}
	if err := checkAgents(cmd, presets, admitted.execution, interactive, ejected, w.lookPath); err != nil {
		return admitted.execution, err
	}
	l.Tracker, l.Presets, l.Prompt = admitted.github, presets, prompt
	l.Limits.MaxIterations, l.Limits.MaxAttempts = settings.MaxIterations, settings.MaxAttempts
	if resolved, ok := presets.Review(); ok {
		l.Review = &loop.Review{Preset: resolved, Prompt: reviewPrompt}
	}
	if l.Pusher, err = w.origin(settings); err != nil {
		return admitted.execution, err
	}
	bench, lag, err := w.workbench(cmd.Context(), admitted.execution, branch, base)
	if err != nil {
		return admitted.execution, err
	}
	l.Bench = bench
	if w.state != nil {
		state, err := w.state()
		if err != nil {
			return admitted.execution, err
		}
		l.ToolsDir = filepath.Join(state, "tools")
	}
	if w.newStack != nil {
		stacker, err := w.stacker(cmd.Context(), bench.WorkBranch())
		if err != nil {
			return admitted.execution, err
		}
		if settings.StackRuns {
			l.Stack, l.Recoverer = stacker, stacker
		}
	}
	if l.Placements, err = w.placements(cmd, ref); err != nil {
		return admitted.execution, err
	}
	if _, err := fmt.Fprint(cmd.ErrOrStderr(), lagWarning(bench.WorkBranch(), lag)); err != nil {
		return admitted.execution, fmt.Errorf("write warning: %w", err)
	}
	if err := w.warnOfSignIn(cmd, presets.Work().Agent.Value); err != nil {
		return admitted.execution, err
	}
	if _, err := fmt.Fprint(cmd.OutOrStdout(), settingsReport(settings, presets, admitted.execution, interactive)); err != nil {
		return admitted.execution, fmt.Errorf("write report: %w", err)
	}
	return admitted.execution, nil
}

// warnOfSignIn warns on cmd's stderr when the login of the agent called name,
// read where the loop runs, ends soon. It never blocks the run: a sign-in that
// cannot be read, an env credential, and an agent that reports no end give no
// warning.
func (w loopWiring) warnOfSignIn(cmd *cobra.Command, name string) error {
	if w.signIn == nil || w.now == nil {
		return nil
	}
	adapter, err := agent.Lookup(name)
	if err != nil {
		return nil
	}
	login, ok := adapter.(agent.Login)
	if !ok {
		return nil
	}
	stdout, code := w.signIn(cmd.Context(), login.StatusCommand())
	in := login.ParseStatus(stdout, code)
	if in.Method != agent.MethodLogin {
		return nil
	}
	for _, warning := range agent.Assess(name, in, w.now()).Warnings {
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "smith: warning: %s\n", warning); err != nil {
			return fmt.Errorf("write warning: %w", err)
		}
	}
	return nil
}

// abort reports on cmd why a loop run with l failed before it could start,
// when that is not reported yet. An unattended run is then concluded as
// failed: in the session record when it is a session's root process, and on
// the issue of execution once it was admitted, else of ref.
func abort(cmd *cobra.Command, l loop.Loop, ref tracker.Ref, execution tracker.Execution, interactive bool, failed error) error {
	reported := failed
	var exit *exitError
	if !errors.As(failed, &exit) {
		reported = reportInvalid(cmd, failed)
	}
	if interactive {
		return reported
	}
	issue := ref.Number
	if number, _ := execution.Issue(); number != 0 {
		issue = number
	}
	if err := l.Abort(cmd.Context(), issue, failed); err != nil {
		return errors.Join(reported, err)
	}
	return reported
}

// admission is what a loop run's preflight found: the tracker, and the
// execution it admitted.
type admission struct {
	github    tracker.GitHub
	execution tracker.Execution
}

// checkAgents validates the execution's presets, review prompt compatibility and
// installation on the execution host before the run starts.
func checkAgents(cmd *cobra.Command, presets preset.Choice, execution tracker.Execution, interactive, ejected bool, lookPath func(string) (string, error)) error {
	if err := presets.Check(execution); err != nil {
		return reportInvalid(cmd, fmt.Errorf("choose the presets of %s: %w", loop.Name(execution), err))
	}
	if resolved, ok := presets.Review(); ok && !interactive && !ejected {
		allowed, err := loop.AllowsBuiltinReview(resolved.Agent.Value, execution)
		if err != nil {
			return reportInvalid(cmd, err)
		}
		if !allowed {
			return reportInvalid(cmd, fmt.Errorf("the review would run on %s, which has no subagents, and the built-in review prompt needs them: "+
				"eject the review prompt with `smith loop prompt review > .smith/review.md` and point it at a subagent tool, or pass --no-review", resolved.Agent.Value))
		}
	}
	names, err := loop.Agents(presets, execution, interactive)
	if err != nil {
		return reportInvalid(cmd, fmt.Errorf("choose the agents of %s: %w", loop.Name(execution), err))
	}
	for _, name := range names {
		if _, err := lookPath(name); err != nil {
			return reportInvalid(cmd, fmt.Errorf("agent %s is not installed: %w", name, err))
		}
	}
	return nil
}

// admit runs the preflight a loop run shares wherever it runs: it warns of
// triage labels the repo lacks, and reads and admits the execution ref names
// through gh, as a run attached to the terminal when interactive. Each refusal is already reported
// on cmd. Whether its agents are installed is the caller's to check, with
// checkAgents, against the PATH the run will have.
func (w loopWiring) admit(cmd *cobra.Command, ref tracker.Ref, settings loop.Settings, gh tracker.Runner, interactive bool) (admission, error) {
	github := tracker.NewGitHub(gh, settings.Labels())
	if err := warnOfLabels(cmd, github, settings); err != nil {
		return admission{}, err
	}
	number, err := github.Local(cmd.Context(), ref)
	if err != nil {
		return admission{}, reportInvalid(cmd, err)
	}
	execution, err := github.Execution(cmd.Context(), number)
	if err != nil {
		return admission{}, reportInvalid(cmd, err)
	}
	if err := loop.Admit(execution, settings.Labels(), interactive); err != nil {
		return admission{}, reportInvalid(cmd, err)
	}
	return admission{github: github, execution: execution}, nil
}

// runLoop works execution with l, unattended to completion or, when
// interactive, one task attached to the terminal, and returns the report of
// how it ended and whether it succeeded: the execution complete, or the
// interactive task closed.
func runLoop(ctx context.Context, l loop.Loop, execution tracker.Execution, interactive bool) (string, bool, error) {
	name := loop.Name(execution)
	number, _ := execution.Issue()
	if !interactive {
		outcome, err := l.Run(ctx, number)
		if err != nil {
			return "", false, fmt.Errorf("work %s: %w", name, err)
		}
		return outcome.Report(name, l.Limits) + loop.WorkBranchReport(outcome.WorkBranch), outcome.Complete(), nil
	}
	outcome, err := l.RunInteractive(ctx, number)
	if err != nil {
		return "", false, fmt.Errorf("work %s interactively: %w", name, err)
	}
	return interactiveReport(name, outcome) + loop.WorkBranchReport(outcome.WorkBranch), outcome.Succeeded(), nil
}

// interactiveReport renders how an interactive run ended: whether the task it
// handed was closed or, with no task to hand, why not.
func interactiveReport(name string, outcome loop.InteractiveOutcome) string {
	switch {
	case !outcome.Handed:
		return loop.Outcome{Remaining: outcome.Remaining}.Report(name, loop.Limits{})
	case outcome.Closed():
		return fmt.Sprintf("task #%d closed\n", outcome.Task.Number)
	default:
		return fmt.Sprintf("task #%d still open\n", outcome.Task.Number)
	}
}

// checkLimits refuses an attempts limit below one and a negative cap, naming
// the flag.
func checkLimits(limits loop.Limits) error {
	if limits.MaxIterations < 0 {
		return fmt.Errorf("--max-iterations must be at least 0, got %d", limits.MaxIterations)
	}
	if limits.MaxAttempts < 1 {
		return fmt.Errorf("--max-attempts must be at least 1, got %d", limits.MaxAttempts)
	}
	return nil
}

// newLoopListCmd builds `smith loop list <issue>`, which names the next
// available task of a spec, or of a single task, and sorts what remains, after
// the loop settings in force, running no agent and changing
// nothing in the tracker. Exit 0 once the issue is read, whatever it holds; an
// issue that cannot be read is reported naming why.
func newLoopListCmd(w loopWiring) *cobra.Command {
	var branch, base string
	limits := loop.DefaultLimits()
	var stackFlag bool
	var asJSON *bool
	cmd := &cobra.Command{
		Use:         "list <issue>",
		Annotations: verbTraits(false, false, false),
		Short:       "Show the next task the loop would run, and what remains",
		Long: `Read a spec or a single task from the tracker and print the loop settings in
force, the next task "smith loop run" would hand an agent, and what remains of
the execution. It also names the work branch and the base branch a run would
use, derived as "smith loop run" derives them, and creates neither. It changes
nothing, and exits 0 once the issue is read, whatever it holds. It shows the
work and review presets, task overrides and their sources. If the loop file
is missing, it reports that and still lists the tasks.

` + exits(0, 1),
		Example: `  smith loop list 42
  smith loop list 42 --max-iterations 5`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := tracker.ParseRef(args[0])
			if err != nil {
				return reportInvalid(cmd, err)
			}
			onBox, err := w.onBox(cmd, "loop list", typed(cmd, args))
			if err != nil {
				return reportInvalid(cmd, err)
			}
			if err := checkLimits(limits); err != nil {
				return reportInvalid(cmd, err)
			}
			flags := loop.Flags{Stack: onBox || stackFlag}
			if cmd.Flags().Changed("max-iterations") {
				flags.MaxIterations = &limits.MaxIterations
			}
			if cmd.Flags().Changed("max-attempts") {
				flags.MaxAttempts = &limits.MaxAttempts
			}
			file, err := w.repoFile(cmd.Context())
			if err != nil {
				return reportInvalid(cmd, err)
			}
			personal, err := w.personal(onBox)
			var notice string
			if errors.Is(err, os.ErrNotExist) {
				notice = fmt.Sprintf("loop file: missing (%v)\n", err)
			} else if err != nil {
				return reportInvalid(cmd, err)
			}
			settings, choices, err := loop.ResolveSettings(flags, file, personal)
			if err != nil {
				return reportInvalid(cmd, fmt.Errorf("resolve loop settings: %w", err))
			}
			github := tracker.NewGitHub(w.gh, settings.Labels())
			number, err := github.Local(cmd.Context(), ref)
			if err != nil {
				return reportInvalid(cmd, err)
			}
			execution, err := github.Execution(cmd.Context(), number)
			if err != nil {
				return reportInvalid(cmd, err)
			}
			dir, err := w.workdir()
			if err != nil {
				return reportInvalid(cmd, fmt.Errorf("find the repo to work in: %w", err))
			}
			workBranch, workBase, err := w.plan(cmd.Context(), dir, workbench.Request{Number: execution.Number, Title: execution.Title, Branch: branch, Base: base})
			if err != nil {
				return reportInvalid(cmd, fmt.Errorf("find the work branch for #%d: %w", execution.Number, err))
			}
			if *asJSON {
				return writeDocument(cmd.OutOrStdout(), newLoopListDocument(execution, loop.Survey(execution), workBranch))
			}
			report := notice + settingsReport(settings, choices, execution, false) + branchReport(workBranch, workBase) + listReport(execution, loop.Survey(execution))
			if _, err := fmt.Fprint(cmd.OutOrStdout(), report); err != nil {
				return fmt.Errorf("write report: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "the work branch a run would use, named exactly (default: the spec's or task's smith/<n>-<slug> branch)")
	cmd.Flags().StringVar(&base, "base", "", "the branch on origin a run would cut a new work branch from (default: origin's default branch)")
	cmd.Flags().IntVar(&limits.MaxIterations, "max-iterations", limits.MaxIterations, "show the settings of a run capped at this many agent runs in all (0 is no cap)")
	cmd.Flags().IntVar(&limits.MaxAttempts, "max-attempts", limits.MaxAttempts, "show the settings of a run giving each task or review this many agent runs")
	cmd.Flags().BoolVar(&stackFlag, "stack", false, "off a box, show the settings of a run that brings the repo file's stack up, as a box always does")
	asJSON = addJSONFlag(cmd)
	return cmd
}

// branchReport renders the work branch and the base branch a run would use, in
// the layout of the settings lines above it.
func branchReport(branch, base string) string {
	return fmt.Sprintf("branch: %s\nbase:   %s\n", branch, base)
}

// listReport renders the execution, its next task, and one line for each kind
// of task that remains, leaving out the kinds it has none of.
func listReport(execution tracker.Execution, remaining loop.Remaining) string {
	var b strings.Builder
	_, title := execution.Issue()
	fmt.Fprintf(&b, "%s %s\n", loop.Name(execution), title)
	switch next, ok := remaining.Next(); {
	case ok:
		fmt.Fprintf(&b, "next: #%d %s\n", next.Number, next.Title)
	case remaining.Complete():
		b.WriteString("next: none, spec complete\n")
	default:
		b.WriteString("next: none\n")
	}
	b.WriteString(loop.Kinds(remaining, loop.Limits{}, true))
	return b.String()
}

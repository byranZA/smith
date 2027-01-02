package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/hint"
	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/preset"
	"github.com/byranZA/smith/internal/relay"
	"github.com/byranZA/smith/internal/repofile"
	"github.com/byranZA/smith/internal/session"
	"github.com/byranZA/smith/internal/staging"
	"github.com/byranZA/smith/internal/tracker"
	"github.com/byranZA/smith/internal/workbench"
)

// sessionRun is a `loop run --repo` as the operator asked for it: the issue as
// they typed it, the declared repo to run in, the work branch and base they
// named, whether they asked for an interactive run, and the settings flags.
type sessionRun struct {
	issue       string
	repo        string
	branch      string
	base        string
	interactive bool
	flags       loop.Flags
}

// startSession runs a loop run's preflight on this box in the foreground, then
// starts a loop-driven session in the repo's worktree for the work branch,
// whose root process is the same loop run without --repo, and reports how to
// watch it. Every refusal comes before creating a worktree, and a live session
// on the work branch is one. Settings, presets and prompt are checked where the
// root process will read them, each open task's preset among them, and a new
// branch is cut from the commit they were checked at. The issue is read with
// gh, and the agent looked up, under the mise exec the session's root process
// runs under, since a relayed smith's own PATH is stripped.
func (w loopWiring) startSession(cmd *cobra.Command, ref tracker.Ref, run sessionRun) error {
	inv := invocation(cmd, "loop run", typed(cmd, []string{run.issue}))
	if run.interactive {
		return reportInvalid(cmd, fmt.Errorf("--interactive cannot run in a loop-driven session: start a human session with `%s` and run `smith loop run %s --interactive` in it",
			inv.Usage("session start", "--repo "+run.repo+" --branch <branch>"), run.issue))
	}
	box, err := w.box(inv)
	var absent *staging.AbsentError
	if errors.As(err, &absent) {
		return reportInvalid(cmd, fmt.Errorf("--repo names a repo on a box, and smith is not running on one: run `smith loop run %s` from inside the repo here", run.issue))
	}
	if err != nil {
		return reportInvalid(cmd, err)
	}
	env, err := sessionEnv(box, w.root, w.git, w.tmux, nil, inv)
	if err != nil {
		return reportInvalid(cmd, err)
	}
	clone, err := env.Clone(run.repo)
	if err != nil {
		return reportInvalid(cmd, err)
	}
	req := session.StartRequest{Repo: run.repo, Branch: run.branch, Base: run.base}
	personal, snapshot, err := w.sessionSettings(cmd, inv.Box)
	if err != nil {
		return reportInvalid(cmd, err)
	}
	req.LoopFile = snapshot
	run.flags.Stack = true
	plan, err := w.effective(cmd, env, clone, req, run.flags, personal)
	if err != nil {
		return reportInvalid(cmd, err)
	}
	gh := session.UnderMise(env, w.ghIn(clone), run.repo, "")
	admitted, err := w.admit(cmd, ref, plan.settings, gh, false)
	if err != nil {
		return err
	}
	number, title := admitted.execution.Issue()
	branch := cmp.Or(run.branch, workbench.Branch(number, title))
	if req.Branch == "" {
		req.Branch = branch
		derived, err := w.effective(cmd, env, clone, req, run.flags, personal)
		if err != nil {
			return reportInvalid(cmd, err)
		}
		if derived.settings != plan.settings {
			admitted, err = w.admit(cmd, ref, derived.settings, gh, false)
			if err != nil {
				return err
			}
		}
		plan = derived
	}
	lookPath := func(name string) (string, error) {
		return session.LookPath(cmd.Context(), env, w.mise, run.repo, branch, name)
	}
	if err := checkAgents(cmd, plan.presets, admitted.execution, false, plan.reviewEjected, lookPath); err != nil {
		return err
	}
	if err := refuseLive(cmd, env, run.repo, branch); err != nil {
		return reportInvalid(cmd, err)
	}
	if err := w.refuseHeldStackOf(cmd, plan.settings, clone); err != nil {
		return err
	}
	if plan.source.Dir != "" {
		if err := placementsOf(box, run.repo, w, inv).Check(cmd.Context(), plan.source.Dir); err != nil {
			return reportInvalid(cmd, err)
		}
	}
	if _, err := fmt.Fprint(cmd.OutOrStdout(), settingsReport(plan.settings, plan.presets, admitted.execution, false)); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	if plan.source.Cut {
		req.Base = plan.source.Ref
	}
	req.Command = rootCommand(cmd, run.issue, branch)
	started, err := session.Start(cmd.Context(), env, req)
	if err != nil {
		return reportInvalid(cmd, err)
	}
	return writeLoopStarted(cmd, env.Hint, started)
}

// refuseLive refuses when the session for branch of repo is live, naming it
// and how to watch or stop it: one driver works a branch at a time.
func refuseLive(cmd *cobra.Command, env session.Env, repo, branch string) error {
	live, err := session.List(cmd.Context(), env, session.Filter{Repo: repo, State: session.LiveOnly})
	if err != nil {
		return fmt.Errorf("look for a live session on branch %s: %w", branch, err)
	}
	name := session.DeriveName(repo, branch)
	if !slices.ContainsFunc(live, func(s session.Session) bool { return s.Name == name }) {
		return nil
	}
	return fmt.Errorf("session %s is live on branch %s: watch it with `%s`, or stop it with `%s` and run again",
		name, branch, env.Hint.Command("session attach", name), env.Hint.Command("session stop", name))
}

// inSessionFlag is the hidden flag that tells a loop run it is a loop-driven
// session's root process.
const inSessionFlag = "in-session"

// rootCommand is the loop run a loop-driven session's root process is: this
// box's smith running the issue with every flag the operator set but --repo,
// on exactly the work branch the session is for, recording how it ends in the
// session record.
func rootCommand(cmd *cobra.Command, issue, branch string) []string {
	argv := []string{relay.BoxSmith, "loop", "run", issue}
	cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if f.Changed && f.Name != "repo" && f.Name != "branch" && f.Name != inSessionFlag {
			argv = append(argv, "--"+f.Name+"="+f.Value.String())
		}
	})
	return append(argv, "--branch="+branch, "--"+inSessionFlag)
}

// openSessionRecord opens the record for the root process's worktree.
func (w loopWiring) openSessionRecord(ctx context.Context) (session.Record, error) {
	dir, err := w.workdir()
	if err != nil {
		return session.Record{}, fmt.Errorf("find the session's worktree: %w", err)
	}
	record, err := session.OpenRecord(ctx, w.git, dir)
	if err != nil {
		return session.Record{}, fmt.Errorf("open the session record: %w", err)
	}
	return record, nil
}

// sessionPersonal loads the loop file saved at session preflight.
func sessionPersonal(record session.Record) (loopfile.File, error) {
	snapshot, err := record.LoopFile()
	if err != nil {
		return loopfile.File{}, fmt.Errorf("read session settings: %w", err)
	}
	if snapshot == nil {
		return loopfile.File{}, errors.New("missing session loop file")
	}
	file, err := loopfile.Parse(snapshot)
	if err != nil {
		return loopfile.File{}, fmt.Errorf("parse session settings: %w", err)
	}
	return file, nil
}

// sessionRecorder records how a loop-driven session's run ended in its
// session record.
type sessionRecorder struct {
	record session.Record
}

// Record keeps ending as the session's outcome. The report is the stop
// comment's to keep; the session record holds the outcome alone.
func (r sessionRecorder) Record(ending loop.Ending, _ string) error {
	if err := r.record.Conclude(string(ending)); err != nil {
		return fmt.Errorf("record the session's outcome: %w", err)
	}
	return nil
}

// writeLoopStarted reports the loop-driven session that was started and the
// commands, spelled for inv, to attach to it and to list the box's sessions.
func writeLoopStarted(cmd *cobra.Command, inv hint.Invocation, s session.Session) error {
	if _, err := fmt.Fprintf(cmd.OutOrStdout(), "session %s is live on branch %s of %s, driven by the loop\nattach: %s\nlist:   %s\n",
		s.Name, s.Branch, s.Repo, inv.Command("session attach", s.Name), inv.Command("session list")); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}

// sessionPlan holds the settings and prompts' source for a session before it starts.
type sessionPlan struct {
	settings      loop.Settings
	presets       preset.Choice
	source        session.Source
	reviewEjected bool
}

// effective resolves the run against the personal catalogue and the repo files
// the session will see, checking both prompts before creating a worktree.
func (w loopWiring) effective(cmd *cobra.Command, env session.Env, clone string, req session.StartRequest, flags loop.Flags, personal loopfile.File) (sessionPlan, error) {
	source, err := session.SourceOf(cmd.Context(), env, req)
	if err != nil {
		return sessionPlan{}, fmt.Errorf("find the loop settings a session would run: %w", err)
	}
	var file repofile.File
	var ejected bool
	if source.Dir == "" {
		file, ejected, err = w.committed(cmd, clone, source.Ref)
	} else {
		file, ejected, err = w.checkedOut(cmd.Context(), source.Dir)
	}
	if err != nil {
		return sessionPlan{}, err
	}
	settings, presets, err := loop.ResolveSettings(flags, file, personal)
	if err != nil {
		return sessionPlan{}, fmt.Errorf("resolve loop settings: %w", err)
	}
	if flags.NoReview {
		presets = presets.WithoutReview()
	}
	return sessionPlan{settings: settings, presets: presets, source: source, reviewEjected: ejected}, nil
}

// checkedOut reads the repo file and checks the prompts in the existing checkout.
func (w loopWiring) checkedOut(ctx context.Context, dir string) (repofile.File, bool, error) {
	home, err := w.home()
	if err != nil {
		return repofile.File{}, false, err
	}
	repo, err := repofile.Locate(ctx, w.git, dir, home)
	if err != nil {
		return repofile.File{}, false, fmt.Errorf("resolve loop settings in %s: %w", dir, err)
	}
	file, err := repofile.Load(repo)
	if err != nil {
		return repofile.File{}, false, fmt.Errorf("resolve loop settings: %w", err)
	}
	if _, err := promptIn(repo); err != nil {
		return repofile.File{}, false, err
	}
	_, ejected, err := reviewPromptIn(repo)
	return file, ejected, err
}

// committed reads the repo file and checks the prompts at ref without a checkout.
func (w loopWiring) committed(cmd *cobra.Command, clone, ref string) (repofile.File, bool, error) {
	commit, err := repofile.Committed(cmd.Context(), w.git, clone, ref)
	if err != nil {
		return repofile.File{}, false, fmt.Errorf("resolve loop settings: %w", err)
	}
	if commit.Ejected {
		if _, err := loop.ParsePrompt(ref+":.smith/prompt.md", commit.Prompt); err != nil {
			return repofile.File{}, false, fmt.Errorf("load loop prompt: %w", err)
		}
	}
	if commit.ReviewEjected {
		if _, err := loop.ParseReviewPrompt(ref+":.smith/review.md", commit.ReviewPrompt); err != nil {
			return repofile.File{}, false, fmt.Errorf("load review prompt: %w", err)
		}
	}
	return commit.File, commit.ReviewEjected, nil
}

// dirExec launches commands from dir, the way gh finds the repo whose issues
// it reads when smith itself runs elsewhere.
type dirExec struct {
	dir string
}

// Run launches name with args from the directory, streaming the given
// stdin/stdout/stderr, and returns the process error.
func (d dirExec) Run(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = d.dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run %s in %s: %w", name, d.dir, err)
	}
	return nil
}

// sessionSettings keeps the validated bytes for this run independent of later syncs.
func (w loopWiring) sessionSettings(cmd *cobra.Command, box string) (loopfile.File, []byte, error) {
	if box == "" {
		personal, data, err := staging.LoadLoop(w.root)
		if err != nil {
			return loopfile.File{}, nil, fmt.Errorf("resolve session settings: %w", err)
		}
		return personal, data, nil
	}
	personal, file, err := staging.ReceiveLoop(cmd.InOrStdin())
	if err != nil {
		return loopfile.File{}, nil, fmt.Errorf("resolve session settings from relay: %w", err)
	}
	stream, err := staging.Encode(staging.Tree{Loop: file})
	if err != nil {
		return loopfile.File{}, nil, fmt.Errorf("encode loop file: %w", err)
	}
	args := []string{"-n", relay.BoxSmith, "machine", "stage-config"}
	if err := w.stage.Run(cmd.Context(), "sudo", args, bytes.NewReader(stream), io.Discard, cmd.ErrOrStderr()); err != nil {
		return loopfile.File{}, nil, fmt.Errorf("sync loop file: %w", err)
	}
	return personal, file.Bytes, nil
}

// relayRun relays a loop run to box, as the on-box `loop run --repo` with
// every flag the operator set, streaming back its preflight output and exit
// status and never attaching. A run naming no repo, or asking to be
// interactive, is refused before anything travels, and a box refusing the
// relay for version skew is reacted to as for the session verbs.
func (w loopWiring) relayRun(cmd *cobra.Command, box string, run sessionRun) error {
	if run.interactive {
		return reportInvalid(cmd, fmt.Errorf("--interactive cannot run on a box: start a human session with `smith session start %s --repo %s --branch <branch>` and run `smith loop run %s --interactive` in it",
			box, cmp.Or(run.repo, "<repo>"), run.issue))
	}
	if run.repo == "" {
		return reportInvalid(cmd, fmt.Errorf("loop run on box %s needs --repo naming the repo on the box to run in", box))
	}
	target, err := relayTarget(w.home, box)
	if err != nil {
		return reportInvalid(cmd, err)
	}
	home, err := w.home()
	if err != nil {
		return reportInvalid(cmd, err)
	}
	stream, err := staging.EncodeLoop(home)
	if err != nil {
		return reportInvalid(cmd, err)
	}
	verb := relay.Verb{Target: target, Box: box, Version: w.version, Args: append([]string{"loop", "run"}, typed(cmd, []string{run.issue})...)}
	send := func() error {
		return relay.SendWithInput(cmd.Context(), connection.New(verb.Target, w.ssh), verb, bytes.NewReader(stream), cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	return reportRelay(cmd, w.skew.react(cmd, box, send))
}

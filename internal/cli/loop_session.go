package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/hint"
	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/relay"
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

// startSession validates the selected commit in the foreground and starts the loop there under mise.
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
	personal, snapshot, err := w.sessionSettings(cmd, inv.Box)
	if err != nil {
		return reportInvalid(cmd, err)
	}
	run.flags.Stack = true
	gh := session.UnderMise(env, w.ghIn(clone), run.repo, "")
	discovery, err := discover(cmd.Context(), gh, ref)
	if err != nil {
		return reportInvalid(cmd, err)
	}
	number, title := discovery.WorkBranchIssue()
	git := session.UnderMise(env, w.git, run.repo, env.Dir(run.repo))
	selection, err := workbench.Select(cmd.Context(), git, clone, workbench.Request{Number: number, Title: title, Branch: run.branch, Base: run.base})
	if err != nil {
		return reportInvalid(cmd, err)
	}
	branch := selection.WorkBranch()
	files, err := committedInstructions(cmd.Context(), w.git, clone, selection.Commit())
	if err != nil {
		return reportInvalid(cmd, err)
	}
	settings, presets, err := loop.ResolveSettings(run.flags, files.file, personal)
	if err != nil {
		return reportInvalid(cmd, err)
	}
	if run.flags.NoReview {
		presets = presets.WithoutReview()
	}
	admitted, err := admit(cmd, discovery, settings, gh, false)
	if err != nil {
		return err
	}
	lookPath := func(name string) (string, error) {
		return session.LookPath(cmd.Context(), env, w.mise, run.repo, branch, name)
	}
	if err := checkAgents(cmd, presets, admitted.execution, false, files.ejected, lookPath); err != nil {
		return err
	}
	if err := w.refuseHeldStackOf(cmd, settings, clone); err != nil {
		return err
	}
	if err := admitted.recheck(cmd.Context(), settings.Labels(), false); err != nil {
		return reportInvalid(cmd, err)
	}
	req := session.StartRequest{
		Repo: run.repo, Branch: branch, LoopFile: snapshot,
		Commit: selection.Commit(), ComparisonBase: selection.Base(),
		Command: rootCommand(cmd, run.issue, branch),
		Apply: func(ctx context.Context, dir string) error {
			if dir != "" {
				if err := placementsOf(box, run.repo, w, inv).Check(ctx, dir); err != nil {
					return fmt.Errorf("check session placements: %w", err)
				}
			}
			bench, err := selection.Apply(ctx, "")
			if err != nil {
				return fmt.Errorf("start work branch %s: %w", branch, err)
			}
			if _, err := fmt.Fprint(cmd.ErrOrStderr(), lagWarning(branch, bench.Lag())); err != nil {
				return fmt.Errorf("write warning: %w", err)
			}
			return nil
		},
	}
	started, err := session.Start(cmd.Context(), env, req)
	if err != nil {
		return reportInvalid(cmd, err)
	}
	if _, err := fmt.Fprint(cmd.OutOrStdout(), settingsReport(settings, presets, admitted.execution, false)); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return writeLoopStarted(cmd, env.Hint, started)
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
func sessionPersonal(snapshot session.Snapshot) (loopfile.File, error) {
	if snapshot.LoopFile == nil {
		return loopfile.File{}, errors.New("missing session loop file")
	}
	file, err := loopfile.Parse(snapshot.LoopFile)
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

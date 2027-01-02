package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/staging"
	"github.com/byranZA/smith/internal/workbench"
)

// loopSudo runs the staging command in the box's temporary state directory.
type loopSudo struct {
	root   string
	saved  chan struct{}
	resume chan struct{}
}

func (s loopSudo) Run(_ context.Context, name string, args []string, stdin io.Reader, stdout, _ io.Writer) error {
	if name != "sudo" || strings.Join(args, " ") != "-n /usr/local/bin/smith machine stage-config" {
		return fmt.Errorf("unexpected command %s %q", name, args)
	}
	bundle, err := staging.Decode(stdin)
	if err != nil {
		return err
	}
	_, err = staging.Apply(s.root, bundle, func(*os.File, string) error { return nil }, stdout)
	if err == nil && s.saved != nil {
		close(s.saved)
		<-s.resume
	}
	return err
}

// loopSSH runs the box's command with the streams and arguments ssh received.
type loopSSH struct {
	box loopWiring
	cut bool
}

func (s loopSSH) Run(_ context.Context, _ string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	words := strings.Fields(args[len(args)-1])
	for i := range words {
		words[i] = strings.Trim(words[i], "'")
	}
	root := &cobra.Command{Use: "smith", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().String("relayed-from", "", "")
	root.PersistentFlags().String(relayedBoxFlag, "", "")
	if s.box.stage == nil {
		s.box.stage = loopSudo{root: s.box.root}
	}
	if s.cut {
		stdin = io.LimitReader(stdin, 8)
	}
	root.AddCommand(newLoopCmd(s.box))
	root.SetArgs(words[1:])
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if code := codeFromError(root.Execute()); code != 0 {
		return relayExit(code)
	}
	return nil
}

func TestInterruptedLoopTransferKeepsThePreviousFile(t *testing.T) {
	tmux := &tmuxBox{}
	box, _ := sessionLoop(t, readySpec(), tmux)
	box = withLoopFile(t, box, opusLoopFile)
	local := withLoopFile(t, laptopLoop(t, loopSSH{box: box, cut: true}, nil), "# new settings\n")
	_, stderr, code := runLoopRun(t, local, "dev", "42", "--repo", "smith", "--agent", "codex")
	_, data, err := staging.LoadLoop(box.root)
	if code != 1 || !strings.Contains(stderr, "receive loop file") || len(started(tmux)) != 0 || err != nil || string(data) != opusLoopFile {
		t.Errorf("interrupted run exited %d, stderr %q, sessions %q, saved %q, %v, want a transfer error and the previous file", code, stderr, started(tmux), data, err)
	}
}

func TestRelayedRunReportsAStagingFailureBeforeStarting(t *testing.T) {
	tmux := &tmuxBox{}
	box, _ := sessionLoop(t, readySpec(), tmux)
	box = withLoopFile(t, box, opusLoopFile)
	box.stage = &fakeSSHRelay{err: relayExit(1)}
	local := withLoopFile(t, laptopLoop(t, loopSSH{box: box}, nil), "# new settings\n")
	_, stderr, code := runLoopRun(t, local, "dev", "42", "--repo", "smith", "--agent", "codex")
	_, data, err := staging.LoadLoop(box.root)
	if code != 1 || !strings.Contains(stderr, "sync loop file") || len(started(tmux)) != 0 || err != nil || string(data) != opusLoopFile {
		t.Errorf("failed sync exited %d, stderr %q, sessions %q, saved %q, %v, want a sync error and the previous file", code, stderr, started(tmux), data, err)
	}
}

func TestRelayedNoReviewLeavesTheReviewerForADirectRun(t *testing.T) {
	gh := readySpec()
	box, workspace := sessionLoop(t, gh, &tmuxBox{})
	box = withLoopFile(t, box, "")
	local := withLoopFile(t, laptopLoop(t, loopSSH{box: box}, nil), opusLoopFile+"  review: codex\n")
	out, stderr, code := runLoopRun(t, local, "dev", "42", "--repo", "smith", "--no-review")
	if code != 0 || strings.Contains(out, "review: codex") {
		t.Fatalf("relayed --no-review exited %d, stdout %q, stderr %q, want review off", code, out, stderr)
	}
	box.workdir = func() (string, error) {
		return filepath.Join(workspace, "smith", "worktrees", "smith-42-the-loop"), nil
	}
	box.lookPath = onPath
	box.launcher = &fakeAgent{gh: gh}
	out, stderr, code = runLoopRun(t, box, "42", "--branch=smith/42-the-loop", "--max-iterations=1")
	if !strings.Contains(out, "review: codex (loop file)") {
		t.Errorf("direct run exited %d, stdout %q, stderr %q, want configured reviewer codex", code, out, stderr)
	}
}

func TestRelayedSessionsKeepTheirOwnSettingsAfterDisconnect(t *testing.T) {
	tmux := &tmuxBox{}
	box, _ := sessionLoop(t, readySpec(), tmux)
	box = withLoopFile(t, box, "")
	for _, tt := range []struct {
		branch, file, preset string
	}{
		{"first", opusLoopFile + "  review: codex\n", "opus"},
		{"second", "presets: {fast: {agent: codex}}\nroles: {work: fast}\n", "fast"},
	} {
		local := withLoopFile(t, laptopLoop(t, loopSSH{box: box}, nil), tt.file)
		out, stderr, code := runLoopRun(t, local, "dev", "42", "--repo", "smith", "--branch", tt.branch)
		if code != 0 || !strings.Contains(out, "preset: "+tt.preset+" (loop file)") {
			t.Fatalf("preflight %s exited %d, stdout %q, stderr %q, want preset %s", tt.branch, code, out, stderr, tt.preset)
		}
	}
	launches := started(tmux)
	if len(launches) != 2 {
		t.Fatalf("tmux launches = %q, want two", launches)
	}
	for i, want := range [][]string{{"claude", "codex"}, {"codex"}} {
		argv := launches[i]
		dir := argv[6]
		gh := readySpec()
		root := box
		root.workdir = func() (string, error) { return dir, nil }
		root.gh, root.lookPath = gh, onPath
		launcher := &reviewingAgent{
			recordingAgent: recordingAgent{fakeAgent: fakeAgent{gh: gh}},
			findings:       filepath.Join(t.TempDir(), "review-42.json"),
		}
		root.launcher = launcher
		root.source = fakeSource(func(_ context.Context, _ string, req workbench.Request) (loop.Bench, workbench.Lag, error) {
			return reviewingBench{benchAt: benchAt{branch: req.Branch}, file: launcher.findings}, workbench.Lag{}, nil
		})
		run := slices.Index(argv, "run")
		if run < 0 {
			t.Fatalf("tmux command %q, want loop run", argv)
		}
		out, stderr, code := runLoopRun(t, root, argv[run+1], argv[run+2:]...)
		var agents []string
		for _, cmd := range launcher.commands {
			agents = append(agents, cmd.Name)
		}
		if code != 0 || !slices.Equal(agents, want) {
			t.Errorf("detached run in %s exited %d, stdout %q, stderr %q, agents %q, want %q", dir, code, out, stderr, agents, want)
		}
	}
}

func TestOverlappingRelaysPreflightTheirOwnFiles(t *testing.T) {
	box, _ := sessionLoop(t, readySpec(), &tmuxBox{})
	saved, resume := make(chan struct{}), make(chan struct{})
	first := box
	first.stage = loopSudo{root: box.root, saved: saved, resume: resume}
	a := withLoopFile(t, laptopLoop(t, loopSSH{box: first}, nil), opusLoopFile)
	b := withLoopFile(t, laptopLoop(t, loopSSH{box: box}, nil), "presets: {fast: {agent: codex}}\nroles: {work: fast}\n")
	done := make(chan struct{})
	go func() {
		defer close(done)
		out, stderr, code := runLoopRun(t, a, "dev", "42", "--repo", "smith", "--branch", "first")
		if code != 0 || !strings.Contains(out, "preset: opus (loop file)") {
			t.Errorf("first relay exited %d, stdout %q, stderr %q, want opus", code, out, stderr)
		}
	}()
	select {
	case <-saved:
	case <-done:
		t.Fatal("first relay ended before syncing")
	}
	out, stderr, code := runLoopRun(t, b, "dev", "42", "--repo", "smith", "--branch", "second")
	close(resume)
	<-done
	if code != 0 || !strings.Contains(out, "preset: fast (loop file)") {
		t.Errorf("second relay exited %d, stdout %q, stderr %q, want fast", code, out, stderr)
	}
}

func TestRelayedRunChecksTheNewAgentOnTheBox(t *testing.T) {
	tmux := &tmuxBox{}
	box, _ := sessionLoop(t, readySpec(), tmux)
	box = withLoopFile(t, box, opusLoopFile)
	box.mise = &boxMise{installed: []string{"claude"}}
	local := withLoopFile(t, laptopLoop(t, loopSSH{box: box}, nil), "presets: {new: {agent: codex}}\nroles: {work: new}\n")
	_, stderr, code := runLoopRun(t, local, "dev", "42", "--repo", "smith")
	if code != 1 || !strings.Contains(stderr, "agent codex is not installed") || len(started(tmux)) != 0 {
		t.Errorf("relayed run exited %d, stderr %q, sessions %q, want missing codex before launch", code, stderr, started(tmux))
	}
}

func TestRelayedRunRefreshesTheLoopFileForDirectRuns(t *testing.T) {
	tmux := &tmuxBox{}
	box, _ := sessionLoop(t, readySpec(), tmux)
	box = withLoopFile(t, box, "presets: {old: {agent: codex}}\nroles: {work: old}\n")
	local := withLoopFile(t, laptopLoop(t, loopSSH{box: box}, nil), opusLoopFile)
	out, stderr, code := runLoopRun(t, local, "dev", "42", "--repo", "smith")
	if code != 0 || !strings.Contains(out, "preset: opus (loop file)") || len(started(tmux)) != 1 {
		t.Fatalf("relayed run exited %d, stdout %q, stderr %q, sessions %q, want opus in one session", code, out, stderr, started(tmux))
	}
	_, data, err := staging.LoadLoop(box.root)
	if err != nil || string(data) != opusLoopFile {
		t.Errorf("saved loop file = %q, %v, want %q", data, err, opusLoopFile)
	}
}

func TestRelayedRunRefusesAnInvalidOrMissingLocalFileBeforeSSH(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, file, want string
	}{
		{"missing", "", "smith init"},
		{"invalid", "unknown: true", "unknown"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ssh := &fakeSSHRelay{}
			local := laptopLoop(t, ssh, nil)
			home, err := local.home()
			if err != nil {
				t.Fatal(err)
			}
			path := loopfile.Path(home)
			if tt.file == "" {
				err = os.Remove(path)
			} else {
				err = os.WriteFile(path, []byte(tt.file), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			_, stderr, code := runLoopRun(t, local, "dev", "42", "--repo", "smith", "--agent", "codex")
			if code != 1 || !strings.Contains(stderr, path) || !strings.Contains(stderr, tt.want) || len(ssh.calls) != 0 {
				t.Errorf("relayed run exited %d, stderr %q, ssh %q, want %s and %q before ssh", code, stderr, ssh.calls, path, tt.want)
			}
		})
	}
}

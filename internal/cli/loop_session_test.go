package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/hint"
	"github.com/byranZA/smith/internal/misetrust"
	"github.com/byranZA/smith/internal/session"
	"github.com/byranZA/smith/internal/staging"
	"github.com/byranZA/smith/internal/tracker"
)

// boxMise stands in for mise on a box, recording the argv it was handed and
// finding under mise exec only the programs in installed.
type boxMise struct {
	installed []string
	calls     [][]string
	onLookup  func()
}

func (m *boxMise) Run(_ context.Context, name string, args []string, _ io.Reader, stdout, _ io.Writer) error {
	m.calls = append(m.calls, append([]string{name}, args...))
	if m.onLookup != nil {
		m.onLookup()
		m.onLookup = nil
	}
	program := args[len(args)-1]
	if !slices.Contains(m.installed, program) {
		return errors.New("exit status 1")
	}
	_, err := io.WriteString(stdout, "/home/smith/.local/share/mise/shims/"+program+"\n")
	return err
}

// boxGh stands in for gh in a clone on a box, recording the argv it was
// handed: gh is found only under mise exec, as the relayed PATH lacks it.
type boxGh struct {
	tracker *fakeTracker
	calls   [][]string
}

func (g *boxGh) Run(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	g.calls = append(g.calls, append([]string{name}, args...))
	argv := untrusted(append([]string{name}, args...))
	name, args = argv[0], argv[1:]
	if filepath.Base(name) != "mise" || len(args) < 3 || args[0] != "exec" || args[1] != "--" {
		return fmt.Errorf("exec: %q: executable file not found in $PATH", name)
	}
	return g.tracker.Run(ctx, args[2], args[3:], stdin, stdout, stderr)
}

// boxGit requires mise for remote Git operations, as on a box with a credential helper.
type boxGit struct{}

func (boxGit) Run(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	argv := untrusted(append([]string{name}, args...))
	if i := slices.Index(argv, "exec"); i >= 0 && len(argv) > i+2 && argv[i+2] == "git" {
		return connection.System().Run(ctx, "git", argv[i+3:], stdin, stdout, stderr)
	}
	if name == "git" && (slices.Contains(args, "ls-remote") || slices.Contains(args, "fetch")) {
		return errors.New("origin needs the credential helper under mise exec")
	}
	return connection.System().Run(ctx, name, args, stdin, stdout, stderr)
}

// sessionLoop is loop wiring on a box whose workspace holds the bare clone of
// "smith", driving the tmux server tmux, where mise finds claude and codex and
// the relayed PATH finds no agent at all.
func sessionLoop(t *testing.T, gh *fakeTracker, tmux *tmuxBox) (loopWiring, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	workspace := t.TempDir()
	writeBareRepo(t, workspace, "smith")
	return loopWiring{
		gh:       gh,
		ghIn:     func(string) tracker.Runner { return &boxGh{tracker: gh} },
		launcher: &idleAgent{},
		lookPath: offPath,
		mise:     &boxMise{installed: []string{"claude", "codex"}},
		git:      boxGit{},
		tmux:     tmux,
		box:      resolvedBox(workspace, "smith"),
		root:     t.TempDir(),
	}, workspace
}

// readySpec is a tracker holding spec #42, "Spec: the loop", with task #43 ready for an agent.
func readySpec() *fakeTracker {
	return &fakeTracker{issues: map[string]string{
		"42": specJSON(43),
		"43": taskJSON(43, "OPEN", "ready-for-agent"),
	}}
}

// started returns the tmux new-session argv tmux was handed.
func started(tmux *tmuxBox) [][]string {
	var calls [][]string
	for _, c := range tmux.calls {
		if len(c) > 1 && c[1] == "new-session" {
			calls = append(calls, c)
		}
	}
	return calls
}

func TestDirectSessionKeepsAnEmptyStarterAcrossASync(t *testing.T) {
	gh := readySpec()
	w, workspace := sessionLoop(t, gh, &tmuxBox{})
	w = withLoopFile(t, w, "")
	if _, stderr, code := runLoopRun(t, w, "42", "--repo", "smith", "--agent", "codex"); code != 0 {
		t.Fatalf("loop run --repo exited %d, stderr %q, want success", code, stderr)
	}
	w = withLoopFile(t, w, opusLoopFile+"limits: {agent_runs: 5}\n")
	dir := filepath.Join(workspace, "smith", "worktrees", "smith-42-the-loop")
	w.workdir = func() (string, error) { return dir, nil }
	w.lookPath = onPath
	w.launcher = &fakeAgent{gh: gh}
	stdout, stderr, code := runLoopRun(t, w, "42", "--branch=smith/42-the-loop", "--in-session", "--agent", "codex")
	if code != 0 || !strings.Contains(stdout, "cap:    none (built-in default)") {
		t.Errorf("session root exited %d, stdout %q, stderr %q, want the starter's uncapped run", code, stdout, stderr)
	}
}

func TestLoopRunSelectsAFreshWorkBranchAfterASession(t *testing.T) {
	gh := readySpec()
	w, workspace := sessionLoop(t, gh, &tmuxBox{})
	w = withLoopFile(t, w, opusLoopFile)
	if _, stderr, code := runLoopRun(t, w, "42", "--repo", "smith"); code != 0 {
		t.Fatalf("loop run --repo exited %d, stderr %q, want success", code, stderr)
	}
	dir := filepath.Join(workspace, "smith", "worktrees", "smith-42-the-loop")
	w.workdir = func() (string, error) { return dir, nil }
	w.lookPath = onPath
	w.launcher = &fakeAgent{gh: gh}
	w.source = systemSource(os.Getenv)
	cmd := newLoopCmd(inRepo(t, w))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"run", "42", "--branch=smith/42-the-loop", "--in-session"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("loop run --in-session: %v, output %q", err, out.String())
	}
	out.Reset()
	cmd.SetArgs([]string{"run", "42", "--branch=team/next", "--in-session=false"})
	if err := cmd.Execute(); err != nil || !strings.Contains(out.String(), "work branch: team/next\n") {
		t.Errorf("loop run --branch=team/next after session: %v, output %q, want success on team/next", err, out.String())
	}
}

func TestSessionRootRecordsFailureForAMissingSnapshot(t *testing.T) {
	tmux := &tmuxBox{}
	box, workspace := sessionLoop(t, readySpec(), tmux)
	box = withLoopFile(t, box, opusLoopFile)
	if _, stderr, code := runLoopRun(t, box, "42", "--repo", "smith"); code != 0 {
		t.Fatalf("loop run --repo exited %d, stderr %q, want success", code, stderr)
	}
	dir := filepath.Join(workspace, "smith", "worktrees", "smith-42-the-loop")
	record, err := session.OpenRecord(t.Context(), box.git, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := record.Conclude("complete"); err != nil {
		t.Fatal(err)
	}
	box.workdir = func() (string, error) { return dir, nil }
	box.lookPath = onPath
	_, stderr, code := runLoopRun(t, box, "42", "--branch=smith/42-the-loop", "--in-session")
	if code != 1 || !strings.Contains(stderr, "missing session loop file") {
		t.Errorf("session root exited %d, stderr %q, want missing session loop file", code, stderr)
	}
	stopSession(t, box.box, tmux, "smith-smith-42-the-loop")
	row := listedRow(t, box.box, tmux, "smith-smith-42-the-loop")
	if got := strings.Join(row[1:], " "); got != "stopped - 0 loop failed" {
		t.Errorf("session list row = %q, want %q", got, "stopped - 0 loop failed")
	}
}

func TestDirectSessionKeepsItsPreflightSettingsAcrossASync(t *testing.T) {
	tmux := &tmuxBox{}
	gh := readySpec()
	w, workspace := sessionLoop(t, gh, tmux)
	w = withLoopFile(t, w, opusLoopFile)
	if _, stderr, code := runLoopRun(t, w, "42", "--repo", "smith"); code != 0 {
		t.Fatalf("loop run --repo exited %d, stderr %q, want success", code, stderr)
	}
	w = withLoopFile(t, w, "presets: {main: {agent: codex}}\nroles: {work: main}\n")
	dir := filepath.Join(workspace, "smith", "worktrees", "smith-42-the-loop")
	w.workdir = func() (string, error) { return dir, nil }
	w.lookPath = onPath
	w.launcher = &fakeAgent{gh: gh}
	stdout, stderr, code := runLoopRun(t, w, "42", "--branch=smith/42-the-loop", "--in-session")
	if code != 0 || !strings.Contains(stdout, "preset: opus (loop file)") {
		t.Errorf("session root exited %d, stdout %q, stderr %q, want preflight preset opus", code, stdout, stderr)
	}
}

func TestDirectSessionPreflightsTheSyncedLoopFile(t *testing.T) {
	tmux := &tmuxBox{}
	w, _ := sessionLoop(t, readySpec(), tmux)
	w = withLoopFile(t, w, opusLoopFile+"  review: codex\nlimits: {agent_runs: 5}\n")
	stdout, stderr, code := runLoopRun(t, w, "42", "--repo", "smith")
	if code != 0 || !strings.Contains(stdout, "preset: opus (loop file)") || !strings.Contains(stdout, "review: codex (loop file)") || !strings.Contains(stdout, "cap:    5 agent runs (loop file)") || len(started(tmux)) != 1 {
		t.Errorf("loop run --repo exited %d, stdout %q, stderr %q, sessions %q, want synced opus and cap 5", code, stdout, stderr, started(tmux))
	}
}

func TestLoopRunOnABoxStartsASessionWhoseRootProcessIsTheLoop(t *testing.T) {
	tmux := &tmuxBox{}
	w, workspace := sessionLoop(t, readySpec(), tmux)

	_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith", "--max-iterations", "3", "--agent", "codex")

	if code != 0 {
		t.Fatalf("exit %d, stderr %q; want 0", code, stderr)
	}
	dir := filepath.Join(workspace, "smith", "worktrees", "smith-42-the-loop")
	want := [][]string{{"tmux", "new-session", "-d", "-s", "smith/smith-smith-42-the-loop", "-c", dir, "sh", "-c", misetrust.Script, filepath.Join(workspace, "smith"), "mise", "exec", "--",
		"/usr/local/bin/smith", "loop", "run", "42", "--agent=codex", "--max-iterations=3", "--branch=smith/42-the-loop", "--in-session"}}
	if got := started(tmux); !reflect.DeepEqual(got, want) {
		t.Errorf("tmux new-session = %q, want %q", got, want)
	}
}

func TestLoopRunOnABoxRejectsAnUnknownPresetBeforeDiscovery(t *testing.T) {
	gh := &boxGh{tracker: readySpec()}
	w, _ := sessionLoop(t, gh.tracker, &tmuxBox{})
	w.ghIn = func(string) tracker.Runner { return gh }
	w = withLoopFile(t, w, opusLoopFile)

	_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith", "--preset", "missing")

	if code == 0 || !strings.Contains(stderr, `--preset names preset "missing"`) || len(gh.calls) != 0 {
		t.Errorf("loop run --repo smith --preset missing exited %d, stderr %q, gh calls %q, want preset error before discovery", code, stderr, gh.calls)
	}
}

func TestLoopRunOnABoxReadsTheIssueWithGhUnderMiseExec(t *testing.T) {
	gh := &boxGh{tracker: readySpec()}
	w, workspace := sessionLoop(t, gh.tracker, &tmuxBox{})
	var dirs []string
	w.ghIn = func(dir string) tracker.Runner {
		dirs = append(dirs, dir)
		return gh
	}

	_, stderr, code := runLoopRun(t, w, "42", "--agent", "claude", "--repo", "smith")

	if code != 0 {
		t.Fatalf("exit %d, stderr %q; want 0", code, stderr)
	}
	want := []string{"sh", "-c", misetrust.Script, filepath.Join(workspace, "smith"), "mise", "exec", "--", "gh", "issue", "view", "42"}
	if len(gh.calls) == 0 || !reflect.DeepEqual(gh.calls[0][:len(want)], want) {
		t.Errorf("gh ran %q, want a first call beginning %q", gh.calls, want)
	}
	if clone := filepath.Join(workspace, "smith", "repo.git"); len(dirs) == 0 || dirs[0] != clone {
		t.Errorf("gh ran in %q, want %q", dirs, clone)
	}
}

func TestLoopRunOnABoxNamesTheSessionAndHowToWatchIt(t *testing.T) {
	w, _ := sessionLoop(t, readySpec(), &tmuxBox{})

	stdout, stderr, code := runLoopRun(t, w, "42", "--agent", "claude", "--repo", "smith")

	want := "session smith-smith-42-the-loop is live on branch smith/42-the-loop of smith, driven by the loop\n" +
		"attach: smith session attach smith-smith-42-the-loop\n" +
		"list:   smith session list\n"
	if code != 0 || !strings.HasSuffix(stdout, want) {
		t.Errorf("exit %d, stdout %q, stderr %q; want 0 and stdout ending %q", code, stdout, stderr, want)
	}
}

func TestLoopRunOnABoxRelayedNamesTheBoxInTheCommandsItPrints(t *testing.T) {
	w, _ := sessionLoop(t, readySpec(), &tmuxBox{})
	w.stage = loopSudo{root: w.root}
	root := &cobra.Command{Use: "smith", SilenceUsage: true, SilenceErrors: true}
	root.SetIn(strings.NewReader(`""`))
	root.PersistentFlags().String(relayedBoxFlag, "", "")
	root.AddCommand(newLoopCmd(inRepo(t, w)))
	root.SetArgs([]string{"loop", "run", "42", "--agent", "claude", "--repo", "smith", "--" + relayedBoxFlag, "dev"})
	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)

	code := codeFromError(root.Execute())
	stdout, stderr := out.String(), errBuf.String()

	if code != 0 || !strings.HasSuffix(stdout, "attach: smith session attach dev smith-smith-42-the-loop\nlist:   smith session list dev\n") {
		t.Errorf("exit %d, stdout %q, stderr %q; want the commands spelled for box dev", code, stdout, stderr)
	}
}

func TestLoopRunOnABoxOnAChosenBranchNamesTheSessionAfterIt(t *testing.T) {
	tmux := &tmuxBox{}
	w, workspace := sessionLoop(t, readySpec(), tmux)

	_, stderr, code := runLoopRun(t, w, "42", "--agent", "claude", "--repo", "smith", "--branch", "feat/x")

	if code != 0 {
		t.Fatalf("exit %d, stderr %q; want 0", code, stderr)
	}
	dir := filepath.Join(workspace, "smith", "worktrees", "feat-x")
	want := [][]string{{"tmux", "new-session", "-d", "-s", "smith/smith-feat-x", "-c", dir, "sh", "-c", misetrust.Script, filepath.Join(workspace, "smith"), "mise", "exec", "--",
		"/usr/local/bin/smith", "loop", "run", "42", "--agent=claude", "--branch=feat/x", "--in-session"}}
	if got := started(tmux); !reflect.DeepEqual(got, want) {
		t.Errorf("tmux new-session = %q, want %q", got, want)
	}
}

func TestLoopRunOnABoxRefusesAMovedLocalTip(t *testing.T) {
	tmux := &tmuxBox{}
	w, workspace := sessionLoop(t, readySpec(), tmux)
	bare := filepath.Join(workspace, "smith", "repo.git")
	const branch = "smith/42-the-loop"
	gitIn(t, bare, "branch", branch, "main")
	w.mise = &boxMise{installed: []string{"claude", "codex"}, onLookup: func() {
		tip := gitIn(t, bare, "commit-tree", "main^{tree}", "-p", "main", "-m", "another writer")
		gitIn(t, bare, "update-ref", "refs/heads/"+branch, tip)
	}}

	stdout, stderr, code := runLoopRun(t, w, "42", "--agent", "claude", "--repo", "smith")

	if code == 0 || stdout != "" || !strings.Contains(stderr, branch+" moved since selection") || len(started(tmux)) != 0 {
		t.Errorf("loop run --repo exited %d, stdout %q, stderr %q, sessions %q, want refusal naming the moved branch, empty stdout and no session", code, stdout, stderr, started(tmux))
	}
}

func TestLoopRunOnABoxRefusesALiveSessionOnTheWorkBranch(t *testing.T) {
	tmux := &tmuxBox{}
	w, workspace := sessionLoop(t, readySpec(), tmux)
	standUp(t, resolvedBox(workspace, "smith"), tmux, "smith", "smith/42-the-loop")
	before := len(started(tmux))
	dir := filepath.Join(workspace, "smith", "worktrees", "smith-42-the-loop")
	tip := gitIn(t, dir, "rev-parse", "HEAD")
	boxBranch(t, filepath.Join(workspace, "smith", "repo.git"), "smith/42-the-loop", "push: false\n")

	stdout, stderr, code := runLoopRun(t, w, "42", "--agent", "claude", "--repo", "smith")

	if got := gitIn(t, dir, "rev-parse", "HEAD"); got != tip || !tmux.live["smith/smith-smith-42-the-loop"] {
		t.Errorf("live session HEAD = %s, want %s and session still live", got, tip)
	}
	want := "session smith-smith-42-the-loop is live on branch smith/42-the-loop: watch it with `smith session attach smith-smith-42-the-loop`, or stop it with `smith session stop smith-smith-42-the-loop` and run again"
	if code == 0 || stdout != "" || !strings.Contains(stderr, want) || len(started(tmux)) != before {
		t.Errorf("exit %d, stdout %q, stderr %q, new sessions %d; want non-zero naming the live session, empty stdout and none started", code, stdout, stderr, len(started(tmux))-before)
	}
}

func TestLoopRunOnABoxReusesAStoppedSessionsWorktree(t *testing.T) {
	tmux := &tmuxBox{}
	w, workspace := sessionLoop(t, readySpec(), tmux)
	resolve := resolvedBox(workspace, "smith")
	standUp(t, resolve, tmux, "smith", "smith/42-the-loop")
	dir := filepath.Join(workspace, "smith", "worktrees", "smith-42-the-loop")
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("by hand\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "notes.txt")
	gitIn(t, dir, "commit", "-m", "notes")
	stopSession(t, resolve, tmux, "smith-smith-42-the-loop")
	bare := filepath.Join(workspace, "smith", "repo.git")
	origin := gitIn(t, bare, "remote", "get-url", "origin")
	gitIn(t, dir, "push", "origin", "HEAD")
	gitIn(t, origin, "switch", "smith/42-the-loop")
	gitIn(t, origin, "commit", "--allow-empty", "-m", "incoming")
	tip := gitIn(t, origin, "rev-parse", "HEAD")
	gitIn(t, origin, "switch", "main")

	_, stderr, code := runLoopRun(t, w, "42", "--agent", "claude", "--repo", "smith")

	if code != 0 || !tmux.live["smith/smith-smith-42-the-loop"] {
		t.Fatalf("exit %d, stderr %q; want 0 and the session live again", code, stderr)
	}
	if got := gitIn(t, dir, "rev-parse", "HEAD"); got != tip {
		t.Errorf("resumed session HEAD = %s, want %s", got, tip)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Errorf("the stopped session's worktree was not reused: %v", err)
	}
}

func TestLoopRunOnABoxThatFailsItsPreflightStartsNothing(t *testing.T) {
	tests := []struct {
		name   string
		issue  string
		repo   string
		gh     *fakeTracker
		onMise []string
		want   string
	}{
		{"agent not installed", "42", "smith", readySpec(), nil, "agent claude is not installed"},
		{"issue unreadable", "999", "smith", readySpec(), []string{"claude"}, "#999"},
		{"spec with no tasks", "42", "smith", &fakeTracker{issues: map[string]string{"42": specJSON()}}, []string{"claude"}, "#42 has no tasks"},
		{"task for a human", "43", "smith", &fakeTracker{issues: map[string]string{"43": taskJSON(43, "OPEN", "ready-for-human")}}, []string{"claude"}, "#43 is meant for a human"},
		{"repo not on the box", "42", "nope", readySpec(), []string{"claude"}, `repo "nope" is not declared`},
		{"tracker unreachable", "42", "smith", &fakeTracker{stderr: "gh: To get started with GitHub CLI, please run:  gh auth login\n"}, []string{"claude"}, "gh auth login"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tmux := &tmuxBox{}
			w, workspace := sessionLoop(t, tc.gh, tmux)
			w.mise = &boxMise{installed: tc.onMise}

			_, stderr, code := runLoopRun(t, w, tc.issue, "--agent", "claude", "--repo", tc.repo)

			_, statErr := os.Stat(filepath.Join(workspace, "smith", "worktrees"))
			if code == 0 || !strings.Contains(stderr, tc.want) || len(tmux.calls) != 0 || !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("exit %d, stderr %q, tmux %q, worktrees %v; want non-zero naming %q, no session and no worktree", code, stderr, tmux.calls, statErr, tc.want)
			}
		})
	}
}

func TestLoopRunWithARepoOffABoxIsRefused(t *testing.T) {
	tmux := &tmuxBox{}
	w, _ := sessionLoop(t, readySpec(), tmux)
	w.box = func(inv hint.Invocation) (boxConfig, error) {
		return boxConfig{}, &staging.AbsentError{Path: "/var/lib/smith/blueprint.yaml", Hint: inv}
	}

	_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith")

	want := "--repo names a repo on a box, and smith is not running on one: run `smith loop run 42` from inside the repo here"
	if code == 0 || !strings.Contains(stderr, want) || len(tmux.calls) != 0 {
		t.Errorf("exit %d, stderr %q; want non-zero with %q", code, stderr, want)
	}
}

func TestLoopRunInteractiveWithARepoIsRefused(t *testing.T) {
	tmux := &tmuxBox{}
	w, _ := sessionLoop(t, readySpec(), tmux)

	_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith", "--interactive")

	want := "--interactive cannot run in a loop-driven session: start a human session with `smith session start --repo smith --branch <branch>` and run `smith loop run 42 --interactive` in it"
	if code == 0 || !strings.Contains(stderr, want) || len(tmux.calls) != 0 {
		t.Errorf("exit %d, stderr %q; want non-zero with %q", code, stderr, want)
	}
}

func TestLoopRunWithoutARepoRunsInTheForegroundAndStartsNoSession(t *testing.T) {
	tmux := &tmuxBox{}
	gh := readySpec()
	claude := &fakeAgent{gh: gh}
	w := loopWiring{gh: gh, launcher: claude, lookPath: onPath, mise: &boxMise{}, tmux: tmux}

	stdout, stderr, code := runLoopRun(t, w, "42", "--agent", "claude")

	if code != 0 || !reflect.DeepEqual(claude.handed, []string{"43"}) || !strings.Contains(stdout, "spec #42 complete") || len(tmux.calls) != 0 {
		t.Errorf("exit %d, handed %v, stdout %q, stderr %q, tmux %q; want the loop run here and no session", code, claude.handed, stdout, stderr, tmux.calls)
	}
}

func TestLoopRunOnABoxUsesPersonalWorkWithPushFromTheFetchedBase(t *testing.T) {
	tmux := &tmuxBox{}
	w, workspace := sessionLoop(t, readySpec(), tmux)
	upstream := gitStdout(t, filepath.Join(workspace, "smith", "repo.git"), "remote", "get-url", "origin")
	writeRepoFile(t, upstream, "repo.yaml", "push: false\n")
	runGit(t, upstream, "add", ".smith")
	runGit(t, upstream, "commit", "-m", "repo file")
	w = withLoopFile(t, w, opusLoopFile)
	w.mise = &boxMise{installed: []string{"claude"}}

	stdout, stderr, code := runLoopRun(t, w, "42", "--repo", "smith")

	if code != 0 || !strings.Contains(stdout, "preset: opus (loop file)") || !strings.Contains(stdout, "push:   off (repo file)") || len(started(tmux)) != 1 {
		t.Errorf("loop run --repo exited %d, stdout %q, stderr %q, sessions %q, want personal opus with push off from the fetched base", code, stdout, stderr, started(tmux))
	}
}

func TestLoopRunOnABoxRejectsDirtyStoppedWorktrees(t *testing.T) {
	tests := []struct {
		name, file, content string
	}{
		{"repo file", "repo.yaml", "push: false\n"},
		{"loop prompt", "prompt.md", "work {{NOPE}}\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tmux := &tmuxBox{}
			w, workspace := sessionLoop(t, readySpec(), tmux)
			resolve := resolvedBox(workspace, "smith")
			standUp(t, resolve, tmux, "smith", "smith/42-the-loop")
			stopSession(t, resolve, tmux, "smith-smith-42-the-loop")
			dir := filepath.Join(workspace, "smith", "worktrees", "smith-42-the-loop")
			writeRepoFile(t, dir, tc.file, tc.content)
			tip := gitIn(t, dir, "rev-parse", "HEAD")
			boxBranch(t, filepath.Join(workspace, "smith", "repo.git"), "smith/42-the-loop", "push: false\n")
			w = withLoopFile(t, w, opusLoopFile)
			before := len(started(tmux))

			stdout, stderr, code := runLoopRun(t, w, "42", "--repo", "smith")

			if code == 0 || stdout != "" || !strings.Contains(stderr, "uncommitted changes") || len(started(tmux)) != before {
				t.Errorf("exit %d, stdout %q, stderr %q, new sessions %d; want non-zero naming uncommitted changes, empty stdout and none started", code, stdout, stderr, len(started(tmux))-before)
			}
			if got := gitIn(t, dir, "rev-parse", "HEAD"); got != tip || gitIn(t, dir, "status", "--porcelain") == "" {
				t.Errorf("dirty session HEAD = %s, want %s with edits intact", got, tip)
			}
		})
	}
}

// writeRepoFile writes content to the named file under dir's .smith directory.
func writeRepoFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".smith"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".smith", name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoopRunOnABoxFindsAnAgentOnlyMiseHasAndStartsTheSession(t *testing.T) {
	tmux := &tmuxBox{}
	w, _ := sessionLoop(t, readySpec(), tmux)

	_, stderr, code := runLoopRun(t, w, "42", "--agent", "claude", "--repo", "smith")

	if code != 0 || len(started(tmux)) != 1 {
		t.Errorf("exit %d, stderr %q, sessions started %d; want 0 and one session for an agent only mise finds", code, stderr, len(started(tmux)))
	}
}

func TestLoopRunOnABoxLooksTheAgentUpUnderTheMiseItsSessionRunsUnder(t *testing.T) {
	tmux := &tmuxBox{}
	w, workspace := sessionLoop(t, readySpec(), tmux)
	installed := filepath.Join(os.Getenv("HOME"), ".local", "bin", "mise")
	if err := os.MkdirAll(filepath.Dir(installed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installed, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolve := resolvedBox(workspace, "smith")
	standUp(t, resolve, tmux, "smith", "smith/42-the-loop")
	stopSession(t, resolve, tmux, "smith-smith-42-the-loop")
	mise := &boxMise{installed: []string{"claude"}}
	w.mise = mise

	_, stderr, code := runLoopRun(t, w, "42", "--agent", "claude", "--repo", "smith")

	launches := started(tmux)
	if code != 0 || len(mise.calls) != 1 || len(launches) == 0 {
		t.Fatalf("exit %d, stderr %q, mise %q, tmux %q; want 0, one lookup and a launch", code, stderr, mise.calls, launches)
	}
	dir := realDir(t, filepath.Join(workspace, "smith", "worktrees", "smith-42-the-loop"))
	lookup, launch := mise.calls[0], launches[len(launches)-1]
	trust := realDir(t, filepath.Join(workspace, "smith"))
	if got, want := []string{realDir(t, lookup[3]), lookup[4], lookup[5], realDir(t, lookup[6])}, []string{trust, installed, "-C", dir}; !reflect.DeepEqual(got, want) {
		t.Errorf("agent lookup ran %q, want it to start trusting %q with %q", lookup, trust, want[1:])
	}
	if got, want := []string{realDir(t, launch[6]), realDir(t, launch[10]), launch[11], launch[12]}, []string{dir, trust, installed, "exec"}; !reflect.DeepEqual(got, want) {
		t.Errorf("session launch ran %q, want it in %q under %q", launch, dir, installed)
	}
}

// realDir is dir with its symlinks resolved, as git reports a worktree.
func realDir(t *testing.T, dir string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// checkedOutPlacingLoop is a session loop whose smith repo declares a
// placement at .env and already has a stopped session's worktree whose
// .gitignore holds ignore.
func checkedOutPlacingLoop(t *testing.T, ignore string) (loopWiring, *tmuxBox) {
	t.Helper()
	tmux := &tmuxBox{}
	w, workspace := sessionLoop(t, readySpec(), tmux)
	plain := resolvedBox(workspace, "smith")
	standUp(t, plain, tmux, "smith", "smith/42-the-loop")
	stopSession(t, plain, tmux, "smith-smith-42-the-loop")
	w.box, w.root = resolvedBoxPlacing(workspace, "smith", ".env"), stageRepoPlacement(t, "smith", ".env", "TOKEN=1\n")
	dir := filepath.Join(workspace, "smith", "worktrees", "smith-42-the-loop")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(ignore), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".gitignore")
	gitIn(t, dir, "commit", "-m", "ignore rules")
	return w, tmux
}

func TestLoopRunOnABoxRefusesAnUnignoredPlacementInTheExistingCheckoutBeforeStartingASession(t *testing.T) {
	w, tmux := checkedOutPlacingLoop(t, "node_modules\n")
	before := len(started(tmux))

	stdout, stderr, code := runLoopRun(t, w, "42", "--agent", "claude", "--repo", "smith")

	if code == 0 || stdout != "" || len(started(tmux)) != before || !strings.Contains(stderr, ".env") || !strings.Contains(stderr, ".gitignore") {
		t.Errorf("exit %d, stdout %q, stderr %q, new sessions %d; want non-zero naming .env and .gitignore, empty stdout and no session", code, stdout, stderr, len(started(tmux))-before)
	}
}

func TestLoopRunOnABoxStartsASessionWhenTheExistingCheckoutIgnoresThePlacement(t *testing.T) {
	w, tmux := checkedOutPlacingLoop(t, ".env\n")
	before := len(started(tmux))

	_, stderr, code := runLoopRun(t, w, "42", "--agent", "claude", "--repo", "smith")

	if code != 0 || len(started(tmux)) != before+1 {
		t.Errorf("exit %d, stderr %q, new sessions %d; want 0 and one session", code, stderr, len(started(tmux))-before)
	}
}

func TestLoopRunOnABoxWithoutACheckoutLeavesPlacementChecksToTheTaskWorktrees(t *testing.T) {
	tmux := &tmuxBox{}
	w, workspace := sessionLoop(t, readySpec(), tmux)
	w.box, w.root = resolvedBoxPlacing(workspace, "smith", ".env"), stageRepoPlacement(t, "smith", ".env", "TOKEN=1\n")

	_, stderr, code := runLoopRun(t, w, "42", "--agent", "claude", "--repo", "smith")

	if code != 0 || len(started(tmux)) != 1 {
		t.Errorf("exit %d, stderr %q, sessions %d; want 0 and one session", code, stderr, len(started(tmux)))
	}
}

package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/loop"
)

// gitIn runs git with args in dir, failing the test on error, and returns its trimmed output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=smith", "-c", "user.email=smith@example.com"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// committingAgent is a fakeAgent that first commits a file named for its task in the directory it runs in.
type committingAgent struct {
	recordingAgent
	t *testing.T
}

func (c *committingAgent) Launch(ctx context.Context, cmd agent.Command) error {
	task := strings.Fields(strings.SplitN(cmd.Args[len(cmd.Args)-1], "issue **#", 2)[1])[0]
	if err := os.WriteFile(filepath.Join(cmd.Dir, task+".txt"), []byte(task+"\n"), 0o644); err != nil {
		return err
	}
	gitIn(c.t, cmd.Dir, "add", task+".txt")
	gitIn(c.t, cmd.Dir, "commit", "-m", "task "+task)
	return c.recordingAgent.Launch(ctx, cmd)
}

// stateIn is an environment lookup whose XDG_STATE_HOME is xdg and whose HOME is unset.
func stateIn(xdg string) func(string) string {
	return func(name string) string { return map[string]string{"XDG_STATE_HOME": xdg}[name] }
}

func TestLoopRunWorksATaskOfANonBareCloneInTheStateHome(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	remote, clone := filepath.Join(root, "remote.git"), filepath.Join(root, "clone")
	gitIn(t, root, "init", "--bare", "-b", "main", remote)
	gitIn(t, root, "clone", remote, clone)
	gitIn(t, clone, "commit", "--allow-empty", "-m", "seed")
	gitIn(t, clone, "push", "origin", "main")
	xdg, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	claude := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWiring{
		gh:       gh,
		launcher: claude,
		source:   systemSource(stateIn(xdg)),
		pusher:   func(dir string) loop.Pusher { return loop.Origin{Git: connection.System(), Dir: dir} },
		lookPath: onPath,
		git:      connection.System(),
		workdir:  func() (string, error) { return clone, nil },
	}

	_, stderr, code := runLoopRun(t, w, "42", "--agent", "claude")

	want := filepath.Join(xdg, "smith", "worktrees") + string(filepath.Separator)
	if code != 0 || len(claude.commands) != 1 || !strings.HasPrefix(claude.commands[0].Dir, want) {
		t.Errorf("exit %d, stderr %q, agents ran in %v; want 0 and one agent under %s", code, stderr, claude.commands, want)
	}
}

func TestLoopRunLandsEachTaskOnANewWorkBranchAndPushesItLeavingTheCheckoutAlone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	remote, clone := filepath.Join(root, "remote.git"), filepath.Join(root, "clone")
	gitIn(t, root, "init", "--bare", "-b", "main", remote)
	gitIn(t, root, "clone", remote, clone)
	gitIn(t, clone, "commit", "--allow-empty", "-m", "seed")
	gitIn(t, clone, "push", "origin", "main")
	if err := os.WriteFile(filepath.Join(clone, "wip.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	checkout := func() []string {
		return []string{gitIn(t, clone, "symbolic-ref", "HEAD"), gitIn(t, clone, "rev-parse", "HEAD"), gitIn(t, clone, "status", "--porcelain")}
	}
	before := checkout()
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43, 44), "43": taskJSON(43, "OPEN", "ready-for-agent"), "44": taskJSON(44, "OPEN", "ready-for-agent")}}
	w := loopWiring{
		gh:       gh,
		launcher: &committingAgent{recordingAgent: recordingAgent{fakeAgent: fakeAgent{gh: gh}}, t: t},
		source:   systemSource(stateIn(t.TempDir())),
		pusher:   func(dir string) loop.Pusher { return loop.Origin{Git: connection.System(), Dir: dir} },
		lookPath: onPath,
		git:      connection.System(),
		workdir:  func() (string, error) { return clone, nil },
	}

	stdout, stderr, code := runLoopRun(t, w, "42", "--agent", "claude")

	if code != 0 || !strings.HasSuffix(stdout, workBranch) {
		t.Fatalf("exit %d, stdout %q, stderr %q; want 0 and the work branch named", code, stdout, stderr)
	}
	landed := gitIn(t, remote, "log", "--format=%s", "smith/42-the-loop")
	if want := "task 44\ntask 43\nseed"; landed != want {
		t.Errorf("origin's smith/42-the-loop holds %q, want %q", landed, want)
	}
	if after := checkout(); !slices.Equal(after, before) {
		t.Errorf("operator's checkout branch, HEAD and status = %q, want them unchanged as %q", after, before)
	}
}

func TestLoopRunInteractiveWorksTheTaskInAWorktreeThenLandsAndPushesItLeavingTheCheckoutAlone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	remote, clone := filepath.Join(root, "remote.git"), filepath.Join(root, "clone")
	gitIn(t, root, "init", "--bare", "-b", "main", remote)
	gitIn(t, root, "clone", remote, clone)
	gitIn(t, clone, "commit", "--allow-empty", "-m", "seed")
	gitIn(t, clone, "push", "origin", "main")
	if err := os.WriteFile(filepath.Join(clone, "wip.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	checkout := func() []string {
		return []string{gitIn(t, clone, "symbolic-ref", "HEAD"), gitIn(t, clone, "rev-parse", "HEAD"), gitIn(t, clone, "status", "--porcelain")}
	}
	before := checkout()
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43, 44), "43": taskJSON(43, "OPEN", "ready-for-agent"), "44": taskJSON(44, "OPEN", "ready-for-agent")}}
	claude := &committingAgent{recordingAgent: recordingAgent{fakeAgent: fakeAgent{gh: gh}}, t: t}
	w := loopWiring{
		gh:       gh,
		launcher: claude,
		source:   systemSource(stateIn(t.TempDir())),
		pusher:   func(dir string) loop.Pusher { return loop.Origin{Git: connection.System(), Dir: dir} },
		lookPath: onPath,
		git:      connection.System(),
		workdir:  func() (string, error) { return clone, nil },
	}

	stdout, stderr, code := runLoopRun(t, w, "42", "--agent", "claude", "--interactive")

	if code != 0 || !strings.HasSuffix(stdout, "task #43 closed\n"+workBranch) {
		t.Fatalf("exit %d, stdout %q, stderr %q; want 0 with #43 closed and the work branch named", code, stdout, stderr)
	}
	landed := gitIn(t, remote, "log", "--format=%s", "smith/42-the-loop")
	if want := "task 43\nseed"; landed != want {
		t.Errorf("origin's smith/42-the-loop holds %q, want %q", landed, want)
	}
	if after := checkout(); !slices.Equal(after, before) {
		t.Errorf("operator's checkout branch, HEAD and status = %q, want them unchanged as %q", after, before)
	}
}

// localRun uses real Git for the run and its task worktrees.
func localRun(t *testing.T, clone string, gh *fakeTracker, agent loop.Launcher) loopWiring {
	t.Helper()
	return loopWiring{
		gh: gh, launcher: agent, lookPath: onPath, git: connection.System(),
		workdir: func() (string, error) { return clone, nil },
		source:  systemSource(stateIn(t.TempDir())),
	}
}

func TestLoopRunUsesTheRenamedWorkBranchDespiteABrokenBase(t *testing.T) {
	t.Parallel()
	clone := clonedRepo(t)
	writeRepoFile(t, clone, "repo.yaml", "push: [\n")
	gitIn(t, clone, "add", ".smith")
	gitIn(t, clone, "commit", "-m", "broken base")
	gitIn(t, clone, "push", "origin", "main")
	gitIn(t, clone, "switch", "-c", "smith/42-old-title")
	writeRepoFile(t, clone, "repo.yaml", "push: false\n")
	writeRepoFile(t, clone, "prompt.md", "From work: issue **#{{TASK_NUMBER}} now")
	gitIn(t, clone, "add", ".smith")
	gitIn(t, clone, "commit", "-m", "work instructions")
	tip := gitIn(t, clone, "rev-parse", "HEAD")
	gitIn(t, clone, "push", "origin", "HEAD")
	gitIn(t, clone, "switch", "main")
	gitIn(t, clone, "branch", "-D", "smith/42-old-title")
	gh := readySpec()
	agent := &committingAgent{recordingAgent: recordingAgent{fakeAgent: fakeAgent{gh: gh}}, t: t}
	w := localRun(t, clone, gh, agent)

	stdout, stderr, code := runLoopRun(t, w, "42", "--agent", "claude")

	if code != 0 || !strings.Contains(stdout, "push:   off (repo file)") || len(agent.commands) != 1 {
		t.Fatalf("loop run exited %d, stdout %q, stderr %q, launches %d, want push off and one launch", code, stdout, stderr, len(agent.commands))
	}
	if got := agent.commands[0].Args; !slices.Contains(got, "From work: issue **#43 now") {
		t.Errorf("agent arguments = %q, want the work branch prompt", got)
	}
	if got := gitIn(t, clone, "rev-parse", "smith/42-old-title^"); got != tip {
		t.Errorf("first task parent = %s, want %s", got, tip)
	}
}

func TestLoopRunRejectsInvalidCommittedInstructionsBeforeAgentLookup(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		file, content string
	}{
		{"repo.yaml", "push: [\n"},
		{"prompt.md", "{{UNKNOWN}}"},
		{"review.md", "{{UNKNOWN}}"},
	} {
		t.Run(tt.file, func(t *testing.T) {
			t.Parallel()
			clone := clonedRepo(t)
			gitIn(t, clone, "switch", "-c", "team/docs")
			writeRepoFile(t, clone, tt.file, tt.content)
			gitIn(t, clone, "add", ".smith")
			gitIn(t, clone, "commit", "-m", "invalid instructions")
			gitIn(t, clone, "push", "origin", "HEAD")
			gitIn(t, clone, "switch", "main")
			gitIn(t, clone, "branch", "-D", "team/docs")
			agent := &idleAgent{}
			w := localRun(t, clone, readySpec(), agent)
			w.lookPath = func(name string) (string, error) {
				t.Fatalf("looked up %s before rejecting %s", name, tt.file)
				return "", nil
			}

			_, stderr, code := runLoopRun(t, w, "42", "--branch", "team/docs", "--agent", "claude")

			if code == 0 || !strings.Contains(stderr, ".smith/"+tt.file) || agent.runs != 0 {
				t.Errorf("loop run exited %d, stderr %q, launches %d, want refusal naming %s before launch", code, stderr, agent.runs, tt.file)
			}
			if got := gitIn(t, clone, "branch", "--format=%(refname:short)"); got != "main" {
				t.Errorf("local branches = %q, want only main", got)
			}
		})
	}
}

// pushInstructions publishes a commit on origin without keeping a local branch.
func pushInstructions(t *testing.T, clone, branch, prompt string) string {
	t.Helper()
	gitIn(t, clone, "switch", "-c", branch)
	writeRepoFile(t, clone, "prompt.md", prompt)
	gitIn(t, clone, "add", ".smith")
	gitIn(t, clone, "commit", "-m", branch)
	tip := gitIn(t, clone, "rev-parse", "HEAD")
	gitIn(t, clone, "push", "origin", "HEAD")
	gitIn(t, clone, "switch", "main")
	gitIn(t, clone, "branch", "-D", branch)
	return tip
}

func TestLoopRunStartsFromTheSelectedCommitDespiteCheckoutEdits(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, branch, source string
		flags                []string
	}{
		{"new from release", "smith/42-the-loop", "release", []string{"--base", "release"}},
		{"exact name despite ambiguity", "team/docs", "team/docs", []string{"--branch", "team/docs"}},
		{"absent explicit name", "team/new", "release", []string{"--branch", "team/new", "--base", "release"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clone := clonedRepo(t)
			if tt.branch != "smith/42-the-loop" {
				gitIn(t, clone, "branch", "smith/42-local")
				gitIn(t, clone, "push", "origin", "HEAD:smith/42-remote")
			}
			tip := pushInstructions(t, clone, tt.source, "Committed: issue **#{{TASK_NUMBER}} now")
			writeRepoFile(t, clone, "prompt.md", "{{INVALID}}")
			writeRepoFile(t, clone, "repo.yaml", "push: false\n")
			gh := readySpec()
			agent := &committingAgent{recordingAgent: recordingAgent{fakeAgent: fakeAgent{gh: gh}}, t: t}
			w := localRun(t, clone, gh, agent)

			stdout, stderr, code := runLoopRun(t, w, "42", append([]string{"--agent", "claude"}, tt.flags...)...)

			if code != 0 || !strings.Contains(stdout, "push:   on (built-in default)") || len(agent.commands) != 1 {
				t.Fatalf("loop run exited %d, stdout %q, stderr %q, launches %d, want default push and one launch", code, stdout, stderr, len(agent.commands))
			}
			if got := agent.commands[0].Args; !slices.Contains(got, "Committed: issue **#43 now") {
				t.Errorf("agent arguments = %q, want the committed prompt", got)
			}
			if got := gitIn(t, clone, "rev-parse", tt.branch+"^"); got != tip {
				t.Errorf("first task parent = %s, want %s", got, tip)
			}
		})
	}
}

func TestLoopRunRejectsAmbiguousOrProtectedBranchesBeforeLaunch(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		flags, want []string
	}{
		{"ambiguous", nil, []string{"smith/42-local", "smith/42-remote"}},
		{"default", []string{"--branch", "main"}, []string{"main", "default branch"}},
		{"base", []string{"--branch", "release"}, []string{"release", "base"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clone := clonedRepo(t)
			gitIn(t, clone, "branch", "smith/42-local")
			gitIn(t, clone, "push", "origin", "HEAD:smith/42-remote", "HEAD:release")
			before := gitIn(t, clone, "for-each-ref", "refs/heads")
			agent := &idleAgent{}
			w := localRun(t, clone, readySpec(), agent)

			_, stderr, code := runLoopRun(t, w, "42", append([]string{"--base", "release", "--agent", "claude"}, tt.flags...)...)

			if code == 0 || agent.runs != 0 || gitIn(t, clone, "for-each-ref", "refs/heads") != before {
				t.Errorf("loop run exited %d, stderr %q, launches %d, want refusal before changing branches or launching", code, stderr, agent.runs)
			}
			for _, name := range tt.want {
				if !strings.Contains(stderr, name) {
					t.Errorf("stderr = %q, want %q", stderr, name)
				}
			}
		})
	}
}

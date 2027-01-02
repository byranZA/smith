package cli

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBoxRunAdoptsTheFullWorkBranchName(t *testing.T) {
	tmux := &tmuxBox{}
	gh := readySpec()
	w, workspace := sessionLoop(t, gh, tmux)
	bare := filepath.Join(workspace, "smith", "repo.git")
	const branch = "smith/42-request-maximum-permissions-for-interactive-agent-runs"
	tip := boxBranch(t, bare, branch, "push: false\n")
	gitIn(t, bare, "fetch", "origin", branch)
	gitIn(t, bare, "branch", branch, tip)

	checkBoxStart(t, w, tmux, branch, tip, "42")
	checkBoxTask(t, w, tmux, gh, tip, "43")
}

func TestBoxRunAdoptsAnOriginOnlyBranch(t *testing.T) {
	for _, tt := range []struct {
		name, branch string
		flags        []string
	}{
		{"generated", "smith/42-the-loop", nil},
		{"explicit", "team/docs", []string{"--branch", "team/docs"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tmux := &tmuxBox{}
			gh := readySpec()
			w, workspace := sessionLoop(t, gh, tmux)
			bare := filepath.Join(workspace, "smith", "repo.git")
			tip := boxBranch(t, bare, tt.branch, "push: false\n")
			checkBoxStart(t, w, tmux, tt.branch, tip, "42", tt.flags...)
			checkBoxTask(t, w, tmux, gh, tip, "43")
		})
	}
}

func TestBoxRunRejectsInvalidPromptsBeforeAgentLookup(t *testing.T) {
	for _, file := range []string{"prompt.md", "review.md"} {
		t.Run(file, func(t *testing.T) {
			tmux := &tmuxBox{}
			w, workspace := sessionLoop(t, readySpec(), tmux)
			mise := &boxMise{}
			w.mise = mise
			bare := filepath.Join(workspace, "smith", "repo.git")
			origin := gitIn(t, bare, "remote", "get-url", "origin")
			gitIn(t, origin, "switch", "-c", "smith/42-docs")
			writeRepoFile(t, origin, file, "work {{NOPE}}\n")
			gitIn(t, origin, "add", ".smith")
			gitIn(t, origin, "commit", "-m", "bad prompt")
			gitIn(t, origin, "switch", "main")
			_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith", "--agent", "claude")
			if code == 0 || !strings.Contains(stderr, file) || !strings.Contains(stderr, "{{NOPE}}") || len(mise.calls) != 0 || len(started(tmux)) != 0 || gitIn(t, bare, "branch", "--list", "smith/*") != "" {
				t.Errorf("loop run exited %d, stderr %q, agent lookups %q, sessions %q, want %s rejected before lookup or startup", code, stderr, mise.calls, started(tmux), file)
			}
		})
	}
}

func TestBoxRunRejectsUnsafeSelectionBeforeDetach(t *testing.T) {
	for _, tt := range []struct {
		name, local, want string
	}{
		{"ambiguous", "smith/42-local", "smith/42-local"},
		{"divergent", "smith/42-docs", "diverged"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tmux := &tmuxBox{}
			w, workspace := sessionLoop(t, readySpec(), tmux)
			bare := filepath.Join(workspace, "smith", "repo.git")
			boxBranch(t, bare, "smith/42-docs", "push: false\n")
			gitIn(t, bare, "branch", tt.local, "main")
			dir := filepath.Join(t.TempDir(), "local")
			gitIn(t, bare, "worktree", "add", dir, tt.local)
			gitIn(t, dir, "commit", "--allow-empty", "-m", "local")
			tip := gitIn(t, dir, "rev-parse", "HEAD")
			_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith", "--agent", "claude")
			if code == 0 || !strings.Contains(stderr, "smith/42-docs") || !strings.Contains(stderr, tt.want) || len(started(tmux)) != 0 || gitIn(t, dir, "rev-parse", "HEAD") != tip {
				t.Errorf("loop run exited %d, stderr %q, sessions %q, want %s refusal preserving %s", code, stderr, started(tmux), tt.name, tip)
			}
		})
	}
}

func TestBoxRunUsesTheParentsLabelsForAChild(t *testing.T) {
	tmux := &tmuxBox{}
	gh := specWithChildren()
	gh.labels = []string{"go", "stop", "epic"}
	gh.issues["44"] = strings.Replace(gh.issues["44"], "ready-for-agent", "go", 1)
	w, workspace := sessionLoop(t, gh, tmux)
	bare := filepath.Join(workspace, "smith", "repo.git")
	const branch = "smith/42-parent"
	tip := boxBranch(t, bare, branch, configuredLabels+"push: false\n")
	checkBoxStart(t, w, tmux, branch, tip, "44")
	checkBoxTask(t, w, tmux, gh, tip, "44")
}

// boxBranch commits the instructions on origin and restores its default branch.
func boxBranch(t *testing.T, bare, branch, settings string) string {
	t.Helper()
	origin := gitIn(t, bare, "remote", "get-url", "origin")
	gitIn(t, origin, "switch", "-c", branch)
	writeRepoFile(t, origin, "repo.yaml", settings)
	writeRepoFile(t, origin, "prompt.md", "Validated: issue **#{{TASK_NUMBER}} now")
	gitIn(t, origin, "add", ".smith")
	gitIn(t, origin, "commit", "-m", "docs")
	tip := gitIn(t, origin, "rev-parse", "HEAD")
	gitIn(t, origin, "switch", "main")
	return tip
}

func TestBoxRunKeepsTheValidatedCommitWhenOriginAdvances(t *testing.T) {
	tmux := &tmuxBox{}
	gh := readySpec()
	w, workspace := sessionLoop(t, gh, tmux)
	bare := filepath.Join(workspace, "smith", "repo.git")
	const branch = "smith/42-the-loop"
	tip := boxBranch(t, bare, branch, "push: false\n")
	checkBoxStart(t, w, tmux, branch, tip, "42")

	origin := gitIn(t, bare, "remote", "get-url", "origin")
	gitIn(t, origin, "switch", branch)
	writeRepoFile(t, origin, "repo.yaml", "push: true\n")
	writeRepoFile(t, origin, "prompt.md", "Changed: issue **#{{TASK_NUMBER}} now")
	gitIn(t, origin, "commit", "-am", "new settings")
	gitIn(t, origin, "switch", "main")
	checkBoxTask(t, w, tmux, gh, tip, "43")
}

// runBoxRoot runs the command tmux received in the session checkout.
func runBoxRoot(t *testing.T, w loopWiring, tmux *tmuxBox, gh *fakeTracker) (*committingAgent, string, string, int) {
	t.Helper()
	call := started(tmux)[0]
	dir := call[6]
	agent := &committingAgent{recordingAgent: recordingAgent{fakeAgent: fakeAgent{gh: gh}}, t: t}
	w.launcher = agent
	w.lookPath = onPath
	w.workdir = func() (string, error) { return dir, nil }

	args := call[slices.Index(call, "run")+1:]
	stdout, stderr, code := runLoopRun(t, w, args[0], args[1:]...)
	return agent, stdout, stderr, code
}

func checkBoxTask(t *testing.T, w loopWiring, tmux *tmuxBox, gh *fakeTracker, tip, task string) {
	t.Helper()
	agent, stdout, stderr, code := runBoxRoot(t, w, tmux, gh)
	if code != 0 || !strings.Contains(stdout, "push:   off (repo file)") || len(agent.handed) != 1 || agent.handed[0] != task {
		t.Fatalf("session root exited %d, stdout %q, stderr %q, handed %v, want push off and task %s", code, stdout, stderr, agent.handed, task)
	}
	if got := agent.commands[0].Args; !slices.Contains(got, "Validated: issue **#"+task+" now") {
		t.Errorf("agent arguments = %q, want validated prompt for #%s", got, task)
	}
	if got := gitIn(t, started(tmux)[0][6], "rev-parse", "HEAD^"); got != tip {
		t.Errorf("first task's parent = %s, want %s", got, tip)
	}
}

func TestBoxRootRefusesALocalMoveAfterPreflight(t *testing.T) {
	tmux := &tmuxBox{}
	gh := readySpec()
	w, workspace := sessionLoop(t, gh, tmux)
	bare := filepath.Join(workspace, "smith", "repo.git")
	const branch = "smith/42-the-loop"
	tip := boxBranch(t, bare, branch, "push: false\n")
	checkBoxStart(t, w, tmux, branch, tip, "42")
	dir := started(tmux)[0][6]
	gitIn(t, dir, "commit", "--allow-empty", "-m", "human work")
	moved := gitIn(t, dir, "rev-parse", "HEAD")
	agent, _, stderr, code := runBoxRoot(t, w, tmux, gh)
	if code == 0 || !strings.Contains(stderr, "moved since selection") || len(agent.handed) != 0 || gitIn(t, dir, "rev-parse", "HEAD") != moved {
		t.Errorf("session root exited %d, stderr %q, handed %v, want refusal preserving %s", code, stderr, agent.handed, moved)
	}
}

func checkBoxStart(t *testing.T, w loopWiring, tmux *tmuxBox, branch, tip, issue string, flags ...string) {
	t.Helper()
	stdout, stderr, code := runLoopRun(t, w, issue, append([]string{"--repo", "smith", "--agent", "claude"}, flags...)...)
	calls := started(tmux)
	if code != 0 || len(calls) != 1 || !strings.Contains(stdout, "push:   off (repo file)") || !strings.Contains(stdout, "on branch "+branch+" of smith") {
		t.Fatalf("loop run %s exited %d, stdout %q, stderr %q, sessions %q, want push off on %s", issue, code, stdout, stderr, calls, branch)
	}
	dir := calls[0][6]
	if got := gitIn(t, dir, "rev-parse", "HEAD"); got != tip {
		t.Errorf("session HEAD = %s, want %s", got, tip)
	}
	if got := gitIn(t, dir, "branch", "--show-current"); got != branch {
		t.Errorf("session branch = %s, want %s", got, branch)
	}
}

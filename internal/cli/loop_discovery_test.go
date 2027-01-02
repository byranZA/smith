package cli

import (
	"slices"
	"strings"
	"testing"
)

// branchWithLabels commits the custom triage labels on a branch off main.
func branchWithLabels(t *testing.T, branch string) string {
	t.Helper()
	clone := clonedRepo(t)
	gitIn(t, clone, "switch", "-c", branch)
	writeRepoFile(t, clone, "repo.yaml", configuredLabels)
	gitIn(t, clone, "add", ".smith")
	gitIn(t, clone, "commit", "-m", "branch labels")
	gitIn(t, clone, "switch", "main")
	return clone
}

func TestLoopRunAdmitsOnlyTheNamedTaskUnderItsWorkBranchLabels(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, branch, issue string
	}{
		{"native parent", "smith/42-parent", specWithChildren().issues["44"]},
		{"Part of reference", "smith/42-parent", strings.Replace(taskJSON(44, "OPEN", "ready-for-agent"), `"body":""`, `"body":"Part of #42"`, 1)},
		{"standalone", "smith/44-alone", taskJSON(44, "OPEN", "ready-for-agent")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clone := branchWithLabels(t, tt.branch)
			gh := specWithChildren()
			if tt.name == "standalone" {
				gh = &fakeTracker{issues: map[string]string{}}
			}
			gh.labels = []string{"go", "stop", "epic"}
			gh.issues["44"] = strings.Replace(tt.issue, "ready-for-agent", "go", 1)
			agent := &committingAgent{recordingAgent: recordingAgent{fakeAgent: fakeAgent{gh: gh}}, t: t}
			w := localRun(t, clone, gh, agent)

			_, stderr, code := runLoopRun(t, w, "44", "--agent", "claude", "--no-push")

			if code != 0 || !slices.Equal(agent.handed, []string{"44"}) {
				t.Fatalf("loop run 44 exited %d, handed %v, stderr %q, want #44 alone", code, agent.handed, stderr)
			}
			if got := gitIn(t, clone, "log", "-1", "--format=%s", tt.branch); got != "task 44" {
				t.Errorf("last commit on %s = %q, want task 44", tt.branch, got)
			}
		})
	}
}

func TestLoopRunRefusesAnUnavailableChildUnderItsParentsLabels(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, issue, want string
	}{
		{"human ownership", strings.Replace(specWithChildren().issues["44"], "ready-for-agent", `ready-for-agent"},{"name":"go"},{"name":"stop`, 1), "#44 is meant for a human"},
		{"open blocker", strings.Replace(taskJSON(44, "OPEN", "go", 43), `"body":""`, `"body":"Part of #42"`, 1), "#44 is blocked by #43"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clone := branchWithLabels(t, "smith/42-parent")
			gh := specWithChildren()
			gh.labels = []string{"go", "stop", "epic"}
			gh.issues["44"] = tt.issue
			agent := &idleAgent{}
			w := localRun(t, clone, gh, agent)
			before := gitIn(t, clone, "rev-parse", "smith/42-parent")

			_, stderr, code := runLoopRun(t, w, "44", "--agent", "claude")

			if code == 0 || !strings.Contains(stderr, tt.want) || agent.runs != 0 {
				t.Errorf("loop run 44 exited %d, stderr %q, launches %d, want refusal naming %q before launch", code, stderr, agent.runs, tt.want)
			}
			if got := gitIn(t, clone, "rev-parse", "smith/42-parent"); got != before {
				t.Errorf("parent branch after refusal = %q, want %q", got, before)
			}
		})
	}
}

func TestLoopRunRefusesAChangedIdentityDuringAgentLookup(t *testing.T) {
	t.Parallel()
	gh := specWithChildren()
	gh.issues["45"] = taskJSON(45, "OPEN", "ready-for-agent")
	agent := &fakeAgent{gh: gh}
	clone := clonedRepo(t)
	w := localRun(t, clone, gh, agent)
	w.lookPath = func(name string) (string, error) {
		gh.issues["44"] = strings.TrimSuffix(gh.issues["44"], "}") + `,"subIssues":{"nodes":[{"number":45}]}}`
		return onPath(name)
	}

	_, stderr, code := runLoopRun(t, w, "44", "--agent", "claude", "--no-push")

	if code == 0 || len(agent.handed) != 0 || !strings.Contains(stderr, "#44 changed execution identity") {
		t.Errorf("loop run 44 exited %d, handed %v, stderr %q, want a refusal naming the changed identity before launch", code, agent.handed, stderr)
	}
	if got := commentsOn(gh, "44"); len(got) != 1 || !strings.Contains(got[0], "#44 changed execution identity") {
		t.Errorf("loop run 44 posted %q, want one stop report naming the changed identity on #44", got)
	}
	if got := gitIn(t, clone, "branch", "--list"); got != "* main" {
		t.Errorf("local branches after refusal = %q, want only main", got)
	}
}

func TestLoopRunUsesTheNamedIssuesBranchWhenItsChildrenOnlyHavePartOfLinks(t *testing.T) {
	t.Parallel()
	clone := branchWithLabels(t, "smith/44-nested")
	gh := specWithChildren()
	gh.labels = []string{"go", "stop", "epic"}
	gh.issues["45"] = strings.Replace(taskJSON(45, "OPEN", "go"), `"body":""`, `"body":"Part of #44"`, 1)
	gh.partOf = map[string]string{
		`issue list --state all --limit 1000 --search "Part of #44" in:body --json number,body`: `[{"number":45,"body":"Part of #44"}]`,
	}
	agent := &fakeAgent{gh: gh}
	w := localRun(t, clone, gh, agent)

	stdout, stderr, code := runLoopRun(t, w, "44", "--agent", "claude")

	if code != 0 || !slices.Equal(agent.handed, []string{"45"}) || !strings.Contains(stdout, "smith/44-nested") {
		t.Errorf("loop run 44 exited %d, handed %v, stdout %q, stderr %q, want #45 alone on smith/44-nested", code, agent.handed, stdout, stderr)
	}
}

func TestLoopRunRefusesAChildMarkedAsASpecOnItsParentsBranch(t *testing.T) {
	t.Parallel()
	clone := branchWithLabels(t, "smith/42-parent")
	gitIn(t, clone, "push", "origin", "smith/42-parent")
	gitIn(t, clone, "branch", "-D", "smith/42-parent")
	gh := specWithChildren()
	gh.labels = []string{"go", "stop", "epic"}
	gh.issues["44"] = strings.Replace(gh.issues["44"], "ready-for-agent", "epic", 1)
	agent := &idleAgent{}
	w := localRun(t, clone, gh, agent)
	before := gitIn(t, clone, "worktree", "list", "--porcelain")

	_, stderr, code := runLoopRun(t, w, "44", "--agent", "claude")

	want := `#44 belongs to #42 but the selected spec label "epic" makes #44 a spec on its own branch`
	if code == 0 || !strings.Contains(stderr, want) || agent.runs != 0 {
		t.Errorf("loop run 44 exited %d, stderr %q, launches %d, want refusal naming %q before launch", code, stderr, agent.runs, want)
	}
	if got := gitIn(t, clone, "branch", "--list"); got != "* main" {
		t.Errorf("local branches after refusal = %q, want only main", got)
	}
	if got := gitIn(t, clone, "worktree", "list", "--porcelain"); got != before {
		t.Errorf("worktrees after refusal = %q, want %q", got, before)
	}
}

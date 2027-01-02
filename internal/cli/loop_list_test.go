package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/config"
)

// clonedRepo returns a real clone whose origin is a real bare repo with main
// as its default branch.
func clonedRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	remote, clone := filepath.Join(dir, "remote.git"), filepath.Join(dir, "clone")
	gitIn(t, dir, "init", "--bare", "--initial-branch=main", remote)
	gitIn(t, dir, "clone", remote, clone)
	gitIn(t, clone, "checkout", "-B", "main")
	gitIn(t, clone, "commit", "--allow-empty", "-m", "seed")
	gitIn(t, clone, "push", "origin", "main")
	return clone
}

func TestLoopListNamesTheDefaultWorkBranchAndBase(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{
		"42": `{"number":42,"title":"Agent guide","state":"OPEN","body":"","labels":[],"blockedBy":{"nodes":[]}}`,
	}}

	stdout, stderr, code := runLoopList(t, gh, "42")

	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	if want := "branch: smith/42-agent-guide\nbase:   main\n"; !strings.Contains(stdout, want) {
		t.Errorf("stdout =\n%s\nwant it to contain %q", stdout, want)
	}
}

func TestLoopListPreviewsCommittedSettingsWithoutMovingLocalWork(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, source, branch, base string
	}{
		{"origin only", "smith/42-old", "smith/42-old", "main"},
		{"behind", "smith/42-old", "smith/42-old", "main"},
		{"new from release", "release", "smith/42-the-loop", "release"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clone := branchWithLabels(t, tt.source)
			gitIn(t, clone, "switch", tt.source)
			writeRepoFile(t, clone, "repo.yaml", configuredLabels+"push: false\n")
			gitIn(t, clone, "commit", "-am", "disable push")
			gitIn(t, clone, "push", "origin", "HEAD")
			if tt.name == "behind" {
				gitIn(t, clone, "reset", "--hard", "main")
			} else {
				gitIn(t, clone, "switch", "main")
				gitIn(t, clone, "branch", "-D", tt.source)
			}
			writeRepoFile(t, clone, "repo.yaml", "push: true\n")
			gh := labelledSpec()
			idle := &idleAgent{}
			w := localRun(t, clone, gh, idle)
			w.lookPath = offPath
			w = withLoopFile(t, w, opusLoopFile)

			stdout, stderr, code := previewWithoutMovingWork(t, w, "42", "--base", tt.base)

			want := "branch: " + tt.branch + "\nbase:   " + tt.base + "\n"
			if code != 0 || idle.runs != 0 || !strings.Contains(stdout, want) ||
				!strings.Contains(stdout, "push:   off (repo file)") || !strings.Contains(stdout, "next: #43 Task 43") {
				t.Errorf("loop list exited %d, stdout %q, stderr %q, launches %d, want %q with push off and #43 available", code, stdout, stderr, idle.runs, want)
			}
		})
	}
}

// previewWithoutMovingWork checks local branch tips, checkouts and session operations across a preview.
func previewWithoutMovingWork(t *testing.T, w loopWiring, ref string, flags ...string) (string, string, int) {
	t.Helper()
	clone := rootOf(t, w)
	localWork := func() string {
		return gitIn(t, clone, "for-each-ref", "refs/heads") + gitIn(t, clone, "worktree", "list", "--porcelain") +
			gitIn(t, clone, "status", "--porcelain")
	}
	tmux := &tmuxBox{live: map[string]bool{"smith/smith-42-old": true}}
	w.tmux = tmux
	before := localWork()
	stdout, stderr, code := runLoopListIn(t, w, ref, flags...)
	if after := localWork(); after != before {
		t.Errorf("local work after list = %q, want %q", after, before)
	}
	if len(tmux.calls) != 0 {
		t.Errorf("loop list called tmux %q, want no session operations", tmux.calls)
	}
	return stdout, stderr, code
}

func TestLoopListRefusesUnsafeSourcesWithoutMovingLocalWork(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, want string
	}{
		{"divergence", "smith/42-old has diverged"},
		{"fetch failure", "fetch origin's missing"},
		{"invalid prompt", ".smith/prompt.md"},
		{"conflicting child identity", `#44 belongs to #42 but the selected spec label "epic" makes #44 a spec on its own branch`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gh := specWithChildren()
			var clone string
			flags := []string{"--json"}
			switch tt.name {
			case "divergence":
				clone = checkoutBehind(t, "Incoming: issue **#{{TASK_NUMBER}} now")
				gitIn(t, clone, "commit", "--allow-empty", "-m", "local")
			case "fetch failure":
				clone = clonedRepo(t)
				flags = append(flags, "--base", "missing")
			case "invalid prompt":
				clone = checkoutBehind(t, "{{UNKNOWN}}")
			case "conflicting child identity":
				clone = branchWithLabels(t, "smith/42-parent")
				gh.issues["44"] = strings.Replace(gh.issues["44"], "ready-for-agent", "epic", 1)
			}
			w := localRun(t, clone, gh, &idleAgent{})

			stdout, stderr, code := previewWithoutMovingWork(t, w, "44", flags...)

			if code == 0 || stdout != "" || !strings.Contains(stderr, tt.want) {
				t.Errorf("loop list exited %d, stdout %q, stderr %q, want failure with empty stdout and %q", code, stdout, stderr, tt.want)
			}
		})
	}
}

func TestLoopListCreatesNoBranch(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{
		"42": `{"number":42,"title":"Agent guide","state":"OPEN","body":"","labels":[],"blockedBy":{"nodes":[]}}`,
	}}
	clone := clonedRepo(t)
	refs := func() string {
		return gitIn(t, clone, "for-each-ref", "refs/heads") + gitIn(t, clone, "worktree", "list")
	}
	before := refs()
	w := localRun(t, clone, gh, &fakeAgent{gh: gh})

	_, stderr, code := runLoopListIn(t, w, "42")

	if after := refs(); code != 0 || after != before {
		t.Errorf("exit code = %d, refs after =\n%s\nwant 0 and refs unchanged from\n%s(stderr: %s)", code, after, before, stderr)
	}
}

func TestLoopListNamesAnAdoptedWorkBranchOfTheSpecsNumber(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{
		"42": `{"number":42,"title":"Agent guide","state":"OPEN","body":"","labels":[],"blockedBy":{"nodes":[]}}`,
	}}
	clone := clonedRepo(t)
	gitIn(t, clone, "branch", "smith/42-old-title")

	stdout, stderr, code := runLoopListIn(t, localRun(t, clone, gh, &fakeAgent{gh: gh}), "42")

	if want := "branch: smith/42-old-title\nbase:   main\n"; code != 0 || !strings.Contains(stdout, want) {
		t.Errorf("exit code = %d, stdout =\n%s\nwant 0 and %q (stderr: %s)", code, stdout, want, stderr)
	}
}

func TestLoopListNamesTheBranchAndBaseTheFlagsGive(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{
		"42": `{"number":42,"title":"Agent guide","state":"OPEN","body":"","labels":[],"blockedBy":{"nodes":[]}}`,
	}}
	cmd := newLoopCmd(inRepo(t, loopWiring{gh: gh, launcher: &fakeAgent{gh: gh}, lookPath: onPath}))
	cmd.SetArgs([]string{"list", "42", "--branch", "feature/x", "--base", "develop"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if want := "branch: feature/x\nbase:   develop\n"; !strings.Contains(out.String(), want) {
		t.Errorf("stdout =\n%s\nwant it to contain %q", out.String(), want)
	}
}

func TestLoopListShowsTheFlagCapAlongsideRepoPushPolicy(t *testing.T) {
	t.Parallel()
	w, _ := repoWith(t, readySpec(), &idleAgent{}, "push: false\n")
	w = withLoopFile(t, w, "limits: {agent_runs: 5}\n")

	stdout, stderr, code := runLoopListIn(t, w, "42", "--max-iterations", "2")

	want := "push:   off (repo file)\ncap:    2 agent runs (--max-iterations)\n"
	if code != 0 || !strings.Contains(stdout, want) {
		t.Errorf("exit %d, stdout %q, stderr %q, want %q", code, stdout, stderr, want)
	}
}

func TestLoopListShowsNoCapFromMaxIterationsZero(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}

	stdout, stderr, code := runLoopListIn(t, loopWiring{gh: gh, launcher: &idleAgent{}, lookPath: onPath}, "42", "--max-iterations", "0")

	if code != 0 || !strings.Contains(stdout, "cap:    none (--max-iterations)\n") {
		t.Errorf("exit %d, stdout %q, stderr %q; want the cap line none (flag)", code, stdout, stderr)
	}
}

func TestLoopListShowsTheAttemptsFromMaxAttempts(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}

	stdout, stderr, code := runLoopListIn(t, loopWiring{gh: gh, launcher: &idleAgent{}, lookPath: onPath}, "42", "--max-attempts", "1")

	if code != 0 || !strings.Contains(stdout, "attempts: 1 (--max-attempts)\n") {
		t.Errorf("exit %d, stdout %q, stderr %q; want the attempts line 1 (flag)", code, stdout, stderr)
	}
}

func TestLoopListRefusesLimitsBelowTheirMinimum(t *testing.T) {
	for _, tc := range []struct{ flag, value string }{{"--max-iterations", "-1"}, {"--max-attempts", "0"}} {
		flag := tc.flag
		t.Run(flag, func(t *testing.T) {
			gh := &fakeTracker{issues: map[string]string{}}

			_, stderr, code := runLoopListIn(t, loopWiring{gh: gh, launcher: &idleAgent{}, lookPath: onPath}, "42", flag, tc.value)

			if code == 0 || !strings.Contains(stderr, flag) || len(gh.ran) != 0 {
				t.Errorf("exit %d, stderr %q, ran %v; want non-zero naming %s, gh never run", code, stderr, gh.ran, flag)
			}
		})
	}
}

func TestLoopListPreviewsPersonalRolesAndTaskOverrides(t *testing.T) {
	t.Parallel()
	gh := readySpec()
	gh.issues["43"] = presetTask(43, "OPEN", "hard")
	idle := &idleAgent{}
	w, _ := repoWith(t, gh, idle, "")
	w = withLoopFile(t, w, `presets:
  daily: {agent: claude, model: sonnet, effort: medium}
  audit: {agent: codex, model: check, effort: high}
  hard: {agent: claude, model: opus, effort: high}
roles: {work: daily, review: audit}
limits: {agent_runs: 5, task_attempts: 1}
`)

	stdout, stderr, code := runLoopListIn(t, w, "42")

	want := "preset: daily (loop file)\n" +
		"agent:  claude (loop file)\n" +
		"model:  sonnet (loop file)\n" +
		"effort: medium (loop file)\n" +
		"review: audit (loop file), agent codex (loop file), model check (loop file), effort high (loop file)\n" +
		"task #43: hard (task label), agent claude (task label), model opus (task label), effort high (task label)\n" +
		"push:   on (built-in default)\n" +
		"cap:    5 agent runs (loop file)\n" +
		"attempts: 1 (loop file)\n"
	if code != 0 || idle.runs != 0 || !strings.HasPrefix(stdout, want) {
		t.Errorf("loop list exited %d, stdout %q, stderr %q, launches %d, want %q without launching an agent", code, stdout, stderr, idle.runs, want)
	}
}

func TestLoopListShowsReviewOffForAChildTask(t *testing.T) {
	t.Parallel()
	w := loopWith(t, specWithChildren(), &idleAgent{}, opusLoopFile+"  review: codex\n")

	stdout, stderr, code := runLoopListIn(t, w, "44")

	if code != 0 || !strings.Contains(stdout, "review: off (child task)\n") {
		t.Errorf("loop list 44 exited %d, stdout %q, stderr %q, want review off for a child task", code, stdout, stderr)
	}
}

func TestLoopListExplainsAnUnresolvedTaskPreset(t *testing.T) {
	t.Parallel()
	gh := readySpec()
	gh.issues["43"] = presetTask(43, "OPEN", "missing")
	w := loopWith(t, gh, &idleAgent{}, opusLoopFile)

	stdout, stderr, code := runLoopListIn(t, w, "42")

	want := `#43's label preset:missing names preset "missing", which the loop file does not define`
	if code != 0 || !strings.Contains(stdout, want) || !strings.Contains(stdout, "available: #43") {
		t.Errorf("loop list exited %d, stdout %q, stderr %q, want %q and available #43", code, stdout, stderr, want)
	}
}

func TestLoopListShowsRemainingWorkWithoutALoopFile(t *testing.T) {
	t.Parallel()
	home := config.NewHome(t.TempDir())
	w, _ := repoWith(t, readySpec(), &idleAgent{}, "")
	w.home = func() (config.Home, error) { return home, nil }

	stdout, stderr, code := runLoopListIn(t, w, "42")

	if code != 0 || !strings.Contains(stdout, "loop file: missing") || !strings.Contains(stdout, "loop.yaml") ||
		!strings.Contains(stdout, "smith init") || !strings.Contains(stdout, "available: #43") {
		t.Errorf("loop list exited %d, stdout %q, stderr %q, want missing loop.yaml guidance and available #43", code, stdout, stderr)
	}
}

func TestLoopListShowsPersonalLimitsEvenWhenTheRepoFileHasLimits(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, file, want string
	}{
		{"limits omitted", "", "cap:    none (built-in default)\nattempts: 2 (built-in default)\n"},
		{"limits set", "limits: {agent_runs: 5, task_attempts: 1}\n", "cap:    5 agent runs (loop file)\nattempts: 1 (loop file)\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			idle := &idleAgent{}
			w, _ := repoWith(t, threeTaskSpec(), idle, "push: false\n")
			w = withLoopFile(t, w, tt.file)

			stdout, stderr, code := runLoopListIn(t, w, "42")

			if code != 0 || idle.runs != 0 || !strings.Contains(stdout, tt.want) {
				t.Errorf("loop list exited %d, stdout %q, stderr %q, launches %d, want %q without launching an agent", code, stdout, stderr, idle.runs, tt.want)
			}
		})
	}
}

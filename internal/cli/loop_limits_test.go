package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/workbench"
)

func TestLoopRunWithNoCapWorksMoreThanTenAgentRuns(t *testing.T) {
	issues := map[string]string{}
	var numbers []int
	for n := 43; n < 58; n++ {
		numbers = append(numbers, n)
		issues[fmt.Sprint(n)] = taskJSON(n, "OPEN", "ready-for-agent")
	}
	issues["42"] = specJSON(numbers...)
	idle := &idleAgent{}

	stdout, _, _ := runLoopRun(t, loopWiring{gh: &fakeTracker{issues: issues}, launcher: idle, lookPath: onPath}, "42", "--agent", "claude")

	if idle.runs != 30 || strings.Contains(stdout, "cap of") {
		t.Errorf("%d agent runs, stdout %q; want 30 runs (2 attempts of 15 tasks) and no cap reached", idle.runs, stdout)
	}
}

func TestLoopRunWithMaxIterationsZeroShowsNoCapFromTheFlag(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}

	stdout, _, _ := runLoopRun(t, loopWiring{gh: gh, launcher: &idleAgent{}, lookPath: onPath}, "42", "--agent", "claude", "--max-iterations", "0")

	if !strings.Contains(stdout, "cap:    none (--max-iterations)\n") {
		t.Errorf("stdout %q; want the cap line none (flag)", stdout)
	}
}

func TestLoopRunWithMaxIterationsShowsTheCapFromTheFlag(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}

	stdout, _, _ := runLoopRun(t, loopWiring{gh: gh, launcher: &idleAgent{}, lookPath: onPath}, "42", "--agent", "claude", "--max-iterations", "3")

	if !strings.Contains(stdout, "cap:    3 agent runs (--max-iterations)\n") {
		t.Errorf("stdout %q; want the cap line 3 (flag)", stdout)
	}
}

// threeTaskSpec is a spec of three open tasks for an agent.
func threeTaskSpec() *fakeTracker {
	return &fakeTracker{issues: map[string]string{
		"42": specJSON(43, 44, 45),
		"43": taskJSON(43, "OPEN", "ready-for-agent"),
		"44": taskJSON(44, "OPEN", "ready-for-agent"),
		"45": taskJSON(45, "OPEN", "ready-for-agent"),
	}}
}

func TestLoopRunStopsAtTheLoopFileCap(t *testing.T) {
	t.Parallel()
	idle := &idleAgent{}
	w := loopWith(t, threeTaskSpec(), idle, "limits:\n  agent_runs: 2\n")

	stdout, _, code := runLoopRun(t, w, "42", "--agent", "claude")

	if code == 0 || idle.runs != 2 || !strings.Contains(stdout, "reached the cap of 2 agent runs") {
		t.Errorf("exit %d after %d agent runs, stdout =\n%s\nwant non-zero after 2 runs", code, idle.runs, stdout)
	}
}

func TestLoopRunShowsTheLoopFileAsTheCapOrigin(t *testing.T) {
	t.Parallel()
	w := loopWith(t, threeTaskSpec(), &idleAgent{}, "limits:\n  agent_runs: 2\n")

	stdout, _, _ := runLoopRun(t, w, "42", "--agent", "claude")

	if !strings.Contains(stdout, "cap:    2 agent runs (loop file)\n") {
		t.Errorf("stdout =\n%s\nwant the cap line 2 agent runs (loop file)", stdout)
	}
}

func TestLoopRunFlagOverridesTheLoopFileCap(t *testing.T) {
	t.Parallel()
	idle := &idleAgent{}
	w := loopWith(t, threeTaskSpec(), idle, "limits:\n  agent_runs: 2\n")

	stdout, _, _ := runLoopRun(t, w, "42", "--agent", "claude", "--max-iterations", "5")

	if idle.runs != 5 || !strings.Contains(stdout, "reached the cap of 5 agent runs") {
		t.Errorf("%d agent runs, stdout =\n%s\nwant the cap of 5 to stop the run", idle.runs, stdout)
	}
}

func TestLoopRunOverridesBothLimitsForOneRun(t *testing.T) {
	t.Parallel()
	idle := &idleAgent{}
	const content = "limits: {agent_runs: 5, task_attempts: 1}\n"
	w := loopWith(t, threeTaskSpec(), idle, content)
	home, err := w.home()
	if err != nil {
		t.Fatal(err)
	}

	stdout, stderr, _ := runLoopRun(t, w, "42", "--agent", "claude", "--max-iterations", "0", "--max-attempts", "3")

	after, err := os.ReadFile(loopfile.Path(home))
	if err != nil {
		t.Fatal(err)
	}
	want := "cap:    none (--max-iterations)\nattempts: 3 (--max-attempts)\n"
	if idle.runs != 9 || !strings.Contains(stdout, want) || strings.Contains(stdout, "cap of") || string(after) != content {
		t.Errorf("loop run launched %d agents, stdout %q, stderr %q, loop file %q, want 9 launches with %q and the original file", idle.runs, stdout, stderr, after, want)
	}
}

func TestLoopRunRefusesInvalidLoopFileLimitsBeforeLaunch(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		key, value string
	}{
		{"agent_runs", "-1"},
		{"agent_runs", "0"},
		{"task_attempts", "0"},
	} {
		t.Run(tt.key+" "+tt.value, func(t *testing.T) {
			t.Parallel()
			idle := &idleAgent{}
			w := loopWith(t, threeTaskSpec(), idle, "limits:\n  "+tt.key+": "+tt.value+"\n")
			home, err := w.home()
			if err != nil {
				t.Fatal(err)
			}
			path := loopfile.Path(home)

			_, stderr, code := runLoopRun(t, w, "42", "--agent", "claude")

			if code == 0 || idle.runs != 0 || !strings.Contains(stderr, path) || !strings.Contains(stderr, "limits."+tt.key) {
				t.Errorf("exit %d after %d runs, stderr %q, want a refusal naming %s and limits.%s", code, idle.runs, stderr, path, tt.key)
			}
		})
	}
}

func TestLoopRunGivesATaskTheLoopFileAttempts(t *testing.T) {
	t.Parallel()
	idle := &idleAgent{}
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	w := loopWith(t, gh, idle, "limits:\n  task_attempts: 3\n")

	stdout, _, _ := runLoopRun(t, w, "42", "--agent", "claude")

	if idle.runs != 3 || !strings.Contains(stdout, "attempts: 3 (loop file)\n") {
		t.Errorf("%d agent runs, stdout =\n%s\nwant 3 runs and attempts: 3 (loop file)", idle.runs, stdout)
	}
}

func TestLoopRunFlagOverridesTheLoopFileAttempts(t *testing.T) {
	t.Parallel()
	idle := &idleAgent{}
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	w := loopWith(t, gh, idle, "limits:\n  task_attempts: 3\n")

	stdout, _, _ := runLoopRun(t, w, "42", "--agent", "claude", "--max-attempts", "1")

	if idle.runs != 1 || !strings.Contains(stdout, "attempts: 1 (--max-attempts)\n") {
		t.Errorf("%d agent runs, stdout =\n%s\nwant 1 run and attempts: 1 (--max-attempts)", idle.runs, stdout)
	}
}

func TestLoopRunGivesTheReviewTheLoopFileAttempts(t *testing.T) {
	t.Parallel()
	idle := &idleAgent{}
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "CLOSED", "ready-for-agent")}}
	w := loopWith(t, gh, idle, opusLoopFile+"  review: codex\nlimits:\n  task_attempts: 3\n")
	findings := filepath.Join(t.TempDir(), "smith", "review-42.json")
	w.source = fakeSource(func(_ context.Context, _ string, req workbench.Request) (loop.Bench, workbench.Lag, error) {
		return reviewingBench{benchAt: benchAt{branch: workbench.Branch(req.Number, req.Title)}, file: findings}, workbench.Lag{}, nil
	})

	stdout, stderr, code := runLoopRun(t, w, "42")

	if code == 0 || idle.runs != 3 {
		t.Errorf("exit %d after %d agent runs, stdout =\n%s\nstderr %q; want non-zero after 3 review attempts", code, idle.runs, stdout, stderr)
	}
}

func TestLoopRunSharesThePersonalCapAcrossTasksAndReview(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name             string
		tasks            []int
		lastDir, outcome string
	}{
		{"review uses the fifth run", []int{43, 44, 45, 46}, "/bench/review", "the review failed"},
		{"five tasks defer review", []int{43, 44, 45, 46, 47}, "/bench/47", "reached the cap of 5 agent runs"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gh := &fakeTracker{issues: map[string]string{"42": specJSON(tt.tasks...)}}
			for _, n := range tt.tasks {
				gh.issues[fmt.Sprint(n)] = taskJSON(n, "OPEN", "ready-for-agent")
			}
			launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
			w := loopWith(t, gh, launcher, opusLoopFile+"  review: codex\nlimits: {agent_runs: 5, task_attempts: 1}\n")
			findings := filepath.Join(t.TempDir(), "review-42.json")
			w.source = fakeSource(func(_ context.Context, _ string, req workbench.Request) (loop.Bench, workbench.Lag, error) {
				return reviewingBench{benchAt: benchAt{branch: workbench.Branch(req.Number, req.Title)}, file: findings}, workbench.Lag{}, nil
			})

			stdout, stderr, code := runLoopRun(t, w, "42")

			cmds := launcher.commands
			if code == 0 || len(cmds) != 5 || cmds[4].Dir != tt.lastDir || !strings.Contains(stdout, tt.outcome) {
				t.Errorf("loop run exited %d, launched in %v, stdout %q, stderr %q, want five launches ending in %s with %q", code, cmds, stdout, stderr, tt.lastDir, tt.outcome)
			}
		})
	}
}

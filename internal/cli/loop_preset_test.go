package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/workbench"
)

// presetTask is task n, open or closed by state, ready for an agent and
// carrying a preset: label for each of presets.
func presetTask(n int, state string, presets ...string) string {
	labels := []string{`{"name":"ready-for-agent"}`}
	for _, p := range presets {
		labels = append(labels, fmt.Sprintf(`{"name":"preset:%s"}`, p))
	}
	return fmt.Sprintf(`{"number":%d,"title":"Task %d","state":%q,"body":"","labels":[%s],"blockedBy":{"nodes":[]}}`, n, n, state, strings.Join(labels, ","))
}

// countingBench counts the work branches w sets up.
func countingBench(w loopWiring) (loopWiring, *int) {
	var benches int
	w.source = fakeSource(func(ctx context.Context, dir string, req workbench.Request) (loop.Bench, workbench.Lag, error) {
		benches++
		return fakeBench(ctx, dir, req)
	})
	return w, &benches
}

func TestLoopRunRequiresAnAgentForEveryOpenAgentTaskBeforeLaunch(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		flags []string
		task  string
	}{
		{"unlabelled after a valid label", nil, presetTask(44, "OPEN")},
		{"effort alone", []string{"--effort", "high"}, presetTask(44, "OPEN")},
		{"model pins over the label", []string{"--model", "opus"}, presetTask(44, "CLOSED")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gh := &fakeTracker{issues: map[string]string{
				"42": specJSON(43, 44),
				"43": presetTask(43, "OPEN", "deep"),
				"44": tt.task,
			}}
			idle := &idleAgent{}
			clone := clonedRepo(t)

			w := loopWiring{
				gh:       gh,
				launcher: idle,
				lookPath: onPath,
				git:      connection.System(),
				workdir:  func() (string, error) { return clone, nil },
				source:   systemSource(stateIn(t.TempDir())),
				plan:     planIn(clone),
			}

			w = withLoopFile(t, w, "presets:\n  deep: {agent: codex}\n")
			_, stderr, code := runLoopRun(t, w, "42", tt.flags...)

			branches := gitIn(t, clone, "branch", "--format=%(refname:short)")
			if code == 0 || !strings.Contains(stderr, "roles.work") || !strings.Contains(stderr, "--agent") || !strings.Contains(stderr, "--preset") || branches != "main" || idle.runs != 0 {
				t.Errorf("loop run %v exited %d, stderr %q, branches %q, %d launches, want agent guidance, only main and zero launches", tt.flags, code, stderr, branches, idle.runs)
			}
		})
	}
}

func TestLoopRunUsesATaskLabelWithoutAWorkRole(t *testing.T) {
	t.Parallel()
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": presetTask(43, "OPEN", "deep")}}
	launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, launcher, "presets:\n  deep: {agent: codex}\n")
	w.lookPath = installedOnly("codex")

	_, stderr, code := runLoopRun(t, w, "42", "--effort", "high")

	if code != 0 || len(launcher.commands) != 1 || launcher.commands[0].Name != "codex" {
		t.Errorf("loop run exited %d, stderr %q, commands %v, want one codex run", code, stderr, launcher.commands)
	}
}

func TestLoopRunOnABoxRequiresAnAgentBeforeStartingASession(t *testing.T) {
	tmux := &tmuxBox{}
	w, _ := sessionLoop(t, readySpec(), tmux)

	_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith")

	if code == 0 || !strings.Contains(stderr, "roles.work") || len(tmux.calls) != 0 {
		t.Errorf("loop run --repo exited %d, stderr %q, tmux %q, want agent guidance before session setup", code, stderr, tmux.calls)
	}
}

// sessionWithWorkLabel sets up the derived work branch with a different agent label from main.
func sessionWithWorkLabel(t *testing.T, gh *fakeTracker, tmux *tmuxBox) loopWiring {
	t.Helper()
	gh.labels = []string{"ready-for-agent", "go"}
	w, workspace := sessionLoop(t, gh, tmux)
	clone := filepath.Join(workspace, "smith", "repo.git")
	upstream := gitStdout(t, clone, "remote", "get-url", "origin")
	runGit(t, upstream, "switch", "-c", "smith/42-the-loop")
	writeRepoFile(t, upstream, "repo.yaml", "labels:\n  agent: go\n")
	runGit(t, upstream, "add", ".smith")
	runGit(t, upstream, "commit", "-m", "change agent label")
	runGit(t, upstream, "switch", "main")
	runGit(t, clone, "fetch", "origin", "smith/42-the-loop:refs/heads/smith/42-the-loop")
	return withLoopFile(t, w, "presets:\n  deep: {agent: codex}\n")
}

func TestLoopRunOnABoxRequiresAnAgentForTheWorkBranchsAgentLabel(t *testing.T) {
	tmux := &tmuxBox{}
	gh := &fakeTracker{issues: map[string]string{
		"42": specJSON(43),
		"43": taskJSON(43, "OPEN", "go"),
	}}
	w := sessionWithWorkLabel(t, gh, tmux)

	_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith")

	want := "#43 needs a work agent: set roles.work to a preset in ~/.smith/loop.yaml or pass --agent <name> or --preset <name>"
	if code == 0 || !strings.Contains(stderr, want) || len(tmux.calls) != 0 {
		t.Errorf("loop run --repo exited %d, stderr %q, tmux %q; want non-zero with %q before session setup", code, stderr, tmux.calls, want)
	}
}

func TestLoopRunOnABoxStartsWithALabelledTaskWhenTheBaseAgentTaskIsPending(t *testing.T) {
	tmux := &tmuxBox{}
	gh := &fakeTracker{issues: map[string]string{
		"42": specJSON(43, 44),
		"43": taskJSON(43, "OPEN", "ready-for-agent"),
		"44": strings.Replace(presetTask(44, "OPEN", "deep"), "ready-for-agent", "go", 1),
	}}
	w := sessionWithWorkLabel(t, gh, tmux)

	_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith")

	if code != 0 || len(started(tmux)) != 1 {
		t.Errorf("loop run --repo exited %d, stderr %q, sessions %q; want one session for #44", code, stderr, started(tmux))
	}
}

func TestLoopRunOnABoxChecksInstallationForTheWorkBranchsAgentLabel(t *testing.T) {
	tmux := &tmuxBox{}
	gh := &fakeTracker{issues: map[string]string{
		"42": specJSON(43),
		"43": strings.Replace(presetTask(43, "OPEN", "deep"), "ready-for-agent", "go", 1),
	}}
	w := sessionWithWorkLabel(t, gh, tmux)
	w.mise = &boxMise{installed: []string{"claude"}}

	_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith")

	if code == 0 || !strings.Contains(stderr, "agent codex is not installed") || len(tmux.calls) != 0 {
		t.Errorf("loop run --repo exited %d, stderr %q, tmux %q; want missing codex reported before session setup", code, stderr, tmux.calls)
	}
}

func TestLoopRunRefusesATasksPresetLabelsBeforeSettingUpTheWorkBranch(t *testing.T) {
	for name, tc := range map[string]struct {
		presets []string
		flags   []string
		want    string
	}{
		"undefined preset":              {[]string{"missing"}, nil, `#45's label preset:missing names preset "missing"`},
		"two presets":                   {[]string{"opus", "codex"}, nil, "#45 carries the labels preset:opus and preset:codex"},
		"undefined preset, interactive": {[]string{"missing"}, []string{"--interactive"}, `#45's label preset:missing names preset "missing"`},
	} {
		t.Run(name, func(t *testing.T) {
			gh := &fakeTracker{issues: map[string]string{
				"42": specJSON(43, 44, 45),
				"43": taskJSON(43, "OPEN", "ready-for-agent"),
				"44": taskJSON(44, "OPEN", "ready-for-agent"),
				"45": presetTask(45, "OPEN", tc.presets...),
			}}
			idle := &idleAgent{}
			w := loopWith(t, gh, idle, opusLoopFile)
			w, benches := countingBench(w)

			_, stderr, code := runLoopRun(t, w, "42", tc.flags...)

			if code == 0 || !strings.Contains(stderr, tc.want) || *benches != 0 || idle.runs != 0 {
				t.Errorf("exit %d, stderr %q, %d work branches, %d agent runs; want non-zero naming %q, no work branch and no agent", code, stderr, *benches, idle.runs, tc.want)
			}
		})
	}
}

func TestLoopRunPinnedByAFlagDoesNotCheckTaskPresetLabels(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": presetTask(43, "OPEN", "missing")}}
	codex := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, codex, opusLoopFile)

	_, stderr, code := runLoopRun(t, w, "42", "--preset", "codex")

	if code != 0 || len(codex.commands) != 1 || codex.commands[0].Name != "codex" {
		t.Errorf("exit %d, stderr %q, ran %v; want 0 and #43 handed to codex", code, stderr, codex.commands)
	}
}

func TestLoopRunDoesNotCheckAClosedTasksPresetLabel(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43, 44), "43": presetTask(43, "CLOSED", "missing"), "44": taskJSON(44, "OPEN", "ready-for-agent")}}
	claude := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, claude, opusLoopFile)

	_, stderr, code := runLoopRun(t, w, "42")

	if code != 0 || len(claude.commands) != 1 || claude.commands[0].Name != "claude" {
		t.Errorf("exit %d, stderr %q, ran %v; want 0 and #44 handed to claude", code, stderr, claude.commands)
	}
}

func TestLoopRunOnABoxRefusesATasksPresetLabelsBeforeStartingASession(t *testing.T) {
	tmux := &tmuxBox{}
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": presetTask(43, "OPEN", "missing")}}
	w, workspace := sessionLoop(t, gh, tmux)

	_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith")

	want := `#43's label preset:missing names preset "missing", which the loop file does not define`
	_, statErr := os.Stat(filepath.Join(workspace, "smith", "worktrees"))
	if code == 0 || !strings.Contains(stderr, want) || len(tmux.calls) != 0 || !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("exit %d, stderr %q, tmux %q, worktrees %v; want non-zero naming %q, no session and no worktree", code, stderr, tmux.calls, statErr, want)
	}
}

func TestLoopRunOnABoxUsesThePersonalPresetForALabelOnANewBranch(t *testing.T) {
	tmux := &tmuxBox{}
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": presetTask(43, "OPEN", "hard")}}
	w, _ := sessionLoop(t, gh, tmux)
	w = withLoopFile(t, w, "presets:\n  hard: {agent: codex, effort: high}\n")
	w.mise = &boxMise{installed: []string{"codex"}}

	_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith")

	if code != 0 || len(started(tmux)) != 1 {
		t.Errorf("exit %d, stderr %q, sessions %q; want 0 and a session started", code, stderr, started(tmux))
	}
}

// installedOnly is a lookPath that finds only the programs named.
func installedOnly(names ...string) func(string) (string, error) {
	return func(name string) (string, error) {
		if !slices.Contains(names, name) {
			return "", fmt.Errorf("%s: executable file not found in $PATH", name)
		}
		return "/usr/local/bin/" + name, nil
	}
}

func TestLoopRunChecksOnlyTheAgentsItsTasksPresetsUse(t *testing.T) {
	for name, tc := range map[string]struct {
		flags     []string
		installed []string
		want      []string
	}{
		"a labelled task without the unused work agent": {nil, []string{"codex"}, []string{"codex"}},
		"interactive, the selected task's agent alone":  {[]string{"--interactive"}, []string{"codex"}, []string{"codex"}},
		"pinned, the pinned agent alone":                {[]string{"--agent", "claude"}, []string{"claude"}, []string{"claude"}},
	} {
		t.Run(name, func(t *testing.T) {
			gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": presetTask(43, "OPEN", "codex")}}
			launched := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
			w := loopWith(t, gh, launched, opusLoopFile)
			w.lookPath = installedOnly(tc.installed...)

			_, stderr, code := runLoopRun(t, w, "42", tc.flags...)

			var got []string
			for _, cmd := range launched.commands {
				got = append(got, cmd.Name)
			}
			if code != 0 || !slices.Equal(got, tc.want) {
				t.Errorf("exit %d, stderr %q, launched %v; want 0 and %v", code, stderr, got, tc.want)
			}
		})
	}
}

func TestLoopRunRefusesATasksMissingAgentBeforeSettingUpTheWorkBranch(t *testing.T) {
	for name, tc := range map[string]struct {
		task      string
		flags     []string
		installed string
		want      string
	}{
		"a labelled task's agent":           {presetTask(44, "OPEN", "codex"), nil, "claude", "agent codex is not installed"},
		"the selected task's agent":         {presetTask(44, "OPEN", "codex"), []string{"--interactive"}, "codex", "agent claude is not installed"},
		"the pinned agent over every label": {presetTask(44, "OPEN", "opus"), []string{"--preset", "codex"}, "claude", "agent codex is not installed"},
	} {
		t.Run(name, func(t *testing.T) {
			gh := &fakeTracker{issues: map[string]string{"42": specJSON(43, 44), "43": taskJSON(43, "OPEN", "ready-for-agent"), "44": tc.task}}
			idle := &idleAgent{}
			w := loopWith(t, gh, idle, opusLoopFile)
			w.lookPath = installedOnly(tc.installed)
			w, benches := countingBench(w)

			_, stderr, code := runLoopRun(t, w, "42", tc.flags...)

			if code == 0 || !strings.Contains(stderr, tc.want) || *benches != 0 || idle.runs != 0 {
				t.Errorf("exit %d, stderr %q, %d work branches, %d agent runs; want non-zero naming %q, no work branch and no agent", code, stderr, *benches, idle.runs, tc.want)
			}
		})
	}
}

func TestLoopRunOnABoxChecksTheAgentsItsTasksPresetsUse(t *testing.T) {
	for name, tc := range map[string]struct {
		installed []string
		want      string
	}{
		"a labelled task without the unused work agent starts": {[]string{"codex"}, ""},
		"a labelled task's missing agent is refused":           {[]string{"claude"}, "agent codex is not installed"},
	} {
		t.Run(name, func(t *testing.T) {
			tmux := &tmuxBox{}
			gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": presetTask(43, "OPEN", "codex")}}
			w, _ := sessionLoop(t, gh, tmux)
			w = withLoopFile(t, w, opusLoopFile)
			w.mise = &boxMise{installed: tc.installed}

			_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith")

			if tc.want == "" && (code != 0 || len(started(tmux)) != 1) {
				t.Errorf("exit %d, stderr %q, started %q; want 0 and one session", code, stderr, started(tmux))
			}
			if tc.want != "" && (code == 0 || !strings.Contains(stderr, tc.want) || len(started(tmux)) != 0) {
				t.Errorf("exit %d, stderr %q, started %q; want non-zero naming %q and no session", code, stderr, started(tmux), tc.want)
			}
		})
	}
}

func TestLoopRunRefusesAMissingReviewAgentBeforeSettingUpTheWorkBranch(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	idle := &idleAgent{}
	w := loopWith(t, gh, idle, opusLoopFile+"  review: codex\n")
	w.lookPath = installedOnly("claude")
	w, benches := countingBench(w)

	_, stderr, code := runLoopRun(t, w, "42")

	if want := "agent codex is not installed"; code == 0 || !strings.Contains(stderr, want) || *benches != 0 || idle.runs != 0 {
		t.Errorf("exit %d, stderr %q, %d work branches, %d agent runs; want non-zero naming %q, no work branch and no agent", code, stderr, *benches, idle.runs, want)
	}
}

func TestLoopRunNoReviewSkipsTheReviewAndSaysSo(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	claude := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, claude, opusLoopFile+"  review: codex\n")
	w.lookPath = installedOnly("claude")

	stdout, stderr, code := runLoopRun(t, w, "42", "--no-review")

	if code != 0 || !strings.Contains(stdout, "review: off (--no-review)\n") || !strings.Contains(stdout, "not reviewed: `--no-review`") || len(claude.commands) != 1 {
		t.Errorf("exit %d, stdout %q, stderr %q, %d agent runs, want review off from --no-review and only the task worked", code, stdout, stderr, len(claude.commands))
	}
}

func TestLoopRunNoReviewIsRefusedWithInteractiveBeforeAnythingIsRead(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	w, _ := repoWith(t, gh, &idleAgent{}, "push: false\n")

	_, stderr, code := runLoopRun(t, w, "42", "--no-review", "--interactive")

	if want := "--no-review cannot be combined with --interactive"; code == 0 || !strings.Contains(stderr, want) || len(gh.ran) != 0 {
		t.Errorf("exit %d, stderr %q, gh %v; want non-zero naming %q and nothing read", code, stderr, gh.ran, want)
	}
}

const piPreset = "presets:\n  pirev: {agent: pi, model: m, effort: low}\n"

func ejectReviewPrompt(t *testing.T, w loopWiring, content string) {
	t.Helper()
	path := filepath.Join(rootOf(t, w), ".smith", "review.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoopRunRefusesAReviewOnPiWithoutAnEjectedPromptBeforeAnyAgentRuns(t *testing.T) {
	tests := []struct {
		name  string
		file  string
		flags []string
	}{
		{"through roles.review", strings.Replace(opusLoopFile, "presets:\n", piPreset, 1) + "  review: pirev\n", nil},
		{"through --agent pi", opusLoopFile + "  review: opus\n", []string{"--agent", "pi"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
			idle := &idleAgent{}
			w := loopWith(t, gh, idle, tt.file)

			_, stderr, code := runLoopRun(t, w, "42", tt.flags...)

			if code == 0 || !strings.Contains(stderr, ".smith/review.md") || !strings.Contains(stderr, "--no-review") || idle.runs != 0 {
				t.Errorf("exit %d, stderr %q, %d agent runs; want non-zero naming .smith/review.md and --no-review, no agent", code, stderr, idle.runs)
			}
		})
	}
}

func TestLoopRunSendsPiTheEjectedReviewPrompt(t *testing.T) {
	t.Parallel()

	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "CLOSED", "ready-for-agent")}}
	launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	file := strings.Replace(opusLoopFile, "presets:\n", piPreset, 1) + "  review: pirev\n"
	w := loopWith(t, gh, launcher, file+"limits:\n  task_attempts: 1\n")
	findings := filepath.Join(t.TempDir(), "review-42.json")
	w.source = fakeSource(func(_ context.Context, _ string, req workbench.Request) (loop.Bench, workbench.Lag, error) {
		return reviewingBench{benchAt: benchAt{branch: workbench.Branch(req.Number, req.Title)}, file: findings}, workbench.Lag{}, nil
	})
	ejectReviewPrompt(t, w, "Run our review skill; write {{FINDINGS_FILE}}.")

	_, stderr, _ := runLoopRun(t, w, "42")

	want := "Run our review skill; write " + findings + "."
	if len(launcher.commands) != 1 || launcher.commands[0].Name != "pi" || !slices.Contains(launcher.commands[0].Args, want) {
		t.Errorf("loop run launched %+v, stderr %q, want pi with prompt %q", launcher.commands, stderr, want)
	}
}

func TestLoopRunInteractiveIgnoresPiReviewCompatibility(t *testing.T) {
	t.Parallel()

	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, launcher, opusLoopFile+"  review: opus\n")

	stdout, stderr, code := runLoopRun(t, w, "42", "--interactive", "--agent", "pi")

	if code != 0 || !strings.Contains(stdout, "review: off (--interactive)\n") || len(launcher.commands) != 1 || launcher.commands[0].Name != "pi" || !launcher.commands[0].Attached {
		t.Errorf("loop run --interactive --agent pi exited %d, stdout %q, stderr %q, commands %+v, want review off and one attached pi run", code, stdout, stderr, launcher.commands)
	}
}

func TestLoopRunSkipsPiReviewWithNoReview(t *testing.T) {
	t.Parallel()

	file := strings.Replace(opusLoopFile, "presets:\n", piPreset, 1) + "  review: pirev\n"
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, launcher, file)

	_, stderr, code := runLoopRun(t, w, "42", "--no-review")

	if code != 0 || len(launcher.commands) != 1 || launcher.commands[0].Name != "claude" {
		t.Errorf("loop run --no-review exited %d, stderr %q, commands %+v, want one claude run", code, stderr, launcher.commands)
	}
}

func TestLoopRunRefusesAnUnknownPlaceholderInAnEjectedReviewPromptBeforeAnyAgentRuns(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	idle := &idleAgent{}
	w := loopWith(t, gh, idle, opusLoopFile)
	ejectReviewPrompt(t, w, "Review {{TASK_NUMBER}}.\n")

	_, stderr, code := runLoopRun(t, w, "42")

	if code == 0 || !strings.Contains(stderr, "{{TASK_NUMBER}}") || !strings.Contains(stderr, "{{FINDINGS_FILE}}") || idle.runs != 0 {
		t.Errorf("exit %d, stderr %q, %d agent runs; want non-zero naming the placeholder and the known ones, no agent", code, stderr, idle.runs)
	}
}

func runLoopPromptRole(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	w, _ := repoWith(t, &fakeTracker{}, &idleAgent{}, "")
	cmd := newLoopCmd(inRepo(t, w))
	cmd.SetArgs(append([]string{"prompt"}, args...))
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	code = codeFromError(cmd.Execute())
	return out.String(), errBuf.String(), code
}

func TestLoopPromptReviewPrintsTheBuiltInReviewPrompt(t *testing.T) {
	stdout, _, code := runLoopPromptRole(t, "review")

	if code != 0 || stdout != string(loop.BuiltinReviewPrompt()) || !strings.Contains(stdout, "{{FINDINGS_FILE}}") {
		t.Errorf("exit %d, stdout %.60q; want 0 and the built-in review prompt unfilled", code, stdout)
	}
}

func TestLoopPromptWorkPrintsTheLoopPrompt(t *testing.T) {
	stdout, _, code := runLoopPromptRole(t, "work")

	if code != 0 || stdout != string(loop.BuiltinPrompt()) {
		t.Errorf("exit %d, stdout %.60q; want 0 and the built-in loop prompt", code, stdout)
	}
}

func TestLoopPromptRefusesAnUnknownRoleNamingTheKnownOnes(t *testing.T) {
	stdout, stderr, code := runLoopPromptRole(t, "audit")

	if code == 0 || stdout != "" || !strings.Contains(stderr, "audit") || !strings.Contains(stderr, "work") || !strings.Contains(stderr, "review") {
		t.Errorf("exit %d, stdout %q, stderr %q; want non-zero, nothing printed, naming audit, work and review", code, stdout, stderr)
	}
}

func TestLoopRunDoesNotRefusePiWhenNoFreshReviewAgentWouldRun(t *testing.T) {
	file := strings.Replace(opusLoopFile, "presets:\n", piPreset, 1) + "  review: pirev\n"
	reviewed := strings.Replace(specJSON(43), `"labels":[`, `"labels":[{"name":"smith:reviewed"},`, 1)
	tests := []struct {
		name   string
		target string
		issues map[string]string
	}{
		{"an already reviewed execution", "42", map[string]string{"42": reviewed, "43": taskJSON(43, "OPEN", "ready-for-agent")}},
		{"a child task run alone", "43", map[string]string{"43": strings.Replace(taskJSON(43, "OPEN", "ready-for-agent"), `"labels":`, `"parent":{"number":42,"title":"Spec"},"labels":`, 1)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gh := &fakeTracker{issues: tt.issues}
			w := loopWith(t, gh, &idleAgent{}, file)

			_, stderr, _ := runLoopRun(t, w, tt.target)

			if strings.Contains(stderr, "review.md") {
				t.Errorf("stderr %q; want the run not refused for a missing pi review prompt", stderr)
			}
		})
	}
}

func TestLoopRunOnABoxHandsTheLabelledTaskToItsPersonalAgentInteractively(t *testing.T) {
	t.Parallel()
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": presetTask(43, "OPEN", "hard")}}
	launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w, _ := repoWith(t, gh, launcher, "")
	w.box = onABox(t)
	w = withLoopFile(t, w, "presets: {hard: {agent: claude, model: opus, effort: low}}\n")
	w.lookPath = installedOnly("claude")

	_, stderr, code := runLoopRun(t, w, "42", "--interactive", "--effort", "high")

	cmds := launcher.commands
	if code != 0 || len(cmds) != 1 || !cmds[0].Attached || cmds[0].Name != "claude" || !containsRun(cmds[0].Args, []string{"--model", "opus", "--effort", "high"}) {
		t.Errorf("loop run --interactive --effort high exited %d, stderr %q, commands %+v, want attached claude on opus with high effort", code, stderr, cmds)
	}
}

func TestLoopRunOnABoxWithNoReviewNeedsOnlyTheWorker(t *testing.T) {
	tmux := &tmuxBox{}
	w, _ := sessionLoop(t, readySpec(), tmux)
	w = withLoopFile(t, w, opusLoopFile+"  review: codex\n")
	w.mise = &boxMise{installed: []string{"claude"}}

	_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith", "--no-review")

	if code != 0 || len(started(tmux)) != 1 || !slices.Contains(started(tmux)[0], "--no-review=true") {
		t.Errorf("loop run --repo smith --no-review exited %d, stderr %q, sessions %q, want a session skipping the unavailable reviewer", code, stderr, started(tmux))
	}
}

func TestLoopRunOnABoxChecksThePinnedReviewerBeforeStartingASession(t *testing.T) {
	tmux := &tmuxBox{}
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": presetTask(43, "OPEN", "missing")}}
	w, _ := sessionLoop(t, gh, tmux)
	w = withLoopFile(t, w, piPreset+"  audit: {agent: claude}\nroles: {review: audit}\n")
	w.mise = &boxMise{installed: []string{"pi"}}

	_, stderr, code := runLoopRun(t, w, "42", "--repo", "smith", "--preset", "pirev")

	if code == 0 || !strings.Contains(stderr, "review would run on pi") || len(tmux.calls) != 0 {
		t.Errorf("loop run --preset pirev exited %d, stderr %q, tmux %q, want refusal of pi with the built-in review prompt before session setup", code, stderr, tmux.calls)
	}
}

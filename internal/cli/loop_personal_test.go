package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/workbench"
)

func TestDirectRunOnABoxWithoutABlueprintRequiresSyncedSettings(t *testing.T) {
	t.Parallel()
	gh := readySpec()
	launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w, _ := repoWith(t, gh, launcher, "")
	w.box, w.root = offABox, t.TempDir()
	w = withLoopFile(t, w, opusLoopFile)
	if err := os.WriteFile(filepath.Join(w.root, "bootstrap.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(w.root, "loop.yaml")); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := runLoopRun(t, w, "42")
	if code == 0 || !strings.Contains(stderr, "smith machine setup") || len(launcher.commands) != 0 {
		t.Errorf("direct loop run exited %d, stderr %q, launches %d, want sync guidance on a bare box", code, stderr, len(launcher.commands))
	}
}

func TestDirectBoxRunRequiresSyncedSettingsEvenWithAnAgentFlag(t *testing.T) {
	t.Parallel()
	gh := readySpec()
	launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, launcher, opusLoopFile)
	w.box, w.root = onABox(t), t.TempDir()

	_, stderr, code := runLoopRun(t, w, "42", "--agent", "codex")
	if code == 0 || !strings.Contains(stderr, "loop.yaml") || !strings.Contains(stderr, "smith machine setup") || !strings.Contains(stderr, "operator's machine") || len(launcher.commands) != 0 {
		t.Errorf("direct loop run exited %d, stderr %q, launches %d, want sync guidance before launch", code, stderr, len(launcher.commands))
	}
}

func TestLoopRunRequiresALoopFileEvenWithAnAgentFlag(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	gh := readySpec()
	launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWiring{
		gh: gh, launcher: launcher, lookPath: onPath,
		home: func() (config.Home, error) { return config.NewHome(home), nil },
	}

	_, stderr, code := runLoopRun(t, w, "42", "--agent", "codex")

	if code == 0 || !strings.Contains(stderr, filepath.Join(home, "loop.yaml")) || !strings.Contains(stderr, "smith init") || len(launcher.commands) != 0 {
		t.Errorf("loop run --agent codex exited %d, stderr %q, launches %d, want missing loop.yaml with smith init guidance before launch", code, stderr, len(launcher.commands))
	}
}

// withLoopFile supplies the loop file on the machine running the loop.
func withLoopFile(t *testing.T, w loopWiring, content string) loopWiring {
	t.Helper()
	home := config.NewHome(t.TempDir())
	if err := os.WriteFile(loopfile.Path(home), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if w.box != nil {
		if w.root == "" {
			w.root = t.TempDir()
		}
		if err := os.WriteFile(filepath.Join(w.root, "loop.yaml"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w.home = func() (config.Home, error) { return home, nil }
	return w
}

func TestLoopRunUsesEachOperatorsWorkPresetOnTheSameCommit(t *testing.T) {
	t.Parallel()
	clone := clonedRepo(t)
	head := gitIn(t, clone, "rev-parse", "HEAD")
	for _, tt := range []struct {
		agent, file, model string
	}{
		{"claude", "presets: {main: {agent: claude, model: opus, effort: medium}}\nroles: {work: main}\n", "opus"},
		{"codex", "presets: {main: {agent: codex, model: example, effort: high}}\nroles: {work: main}\n", "example"},
	} {
		t.Run(tt.agent, func(t *testing.T) {
			gh := readySpec()
			launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
			w := withLoopFile(t, loopWiring{
				gh: gh, launcher: launcher, lookPath: onPath,
				git: connection.System(), workdir: func() (string, error) { return clone, nil },
				source: systemSource(stateIn(t.TempDir())),
			}, tt.file)

			_, stderr, code := runLoopRun(t, w, "42", "--no-push")

			if code != 0 || len(launcher.commands) != 1 || launcher.commands[0].Name != tt.agent || !containsRun(launcher.commands[0].Args, []string{"--model", tt.model}) {
				t.Errorf("loop run exited %d, stderr %q, launches %d, want one %s launch with model %s", code, stderr, len(launcher.commands), tt.agent, tt.model)
			}
			if got := gitIn(t, clone, "rev-parse", "HEAD"); got != head || gitIn(t, clone, "status", "--porcelain") != "" {
				t.Errorf("loop run left checkout at %s, want clean checkout at %s", got, head)
			}
		})
	}
}

// reviewingAgent closes tasks and returns an empty review when asked for findings.
type reviewingAgent struct {
	recordingAgent
	findings string
}

func (a *reviewingAgent) Launch(ctx context.Context, cmd agent.Command) error {
	if err := a.recordingAgent.Launch(ctx, cmd); err != nil {
		return err
	}
	if strings.Contains(cmd.Args[len(cmd.Args)-1], a.findings) {
		return os.WriteFile(a.findings, []byte(`{"findings": [], "not_filed": []}`), 0o600)
	}
	return nil
}

func TestLoopRunSelectsWorkAndReviewFromPersonalPresets(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, file, label string
		flags             []string
		worker, reviewer  string
		model             string
	}{
		{"work role", opusLoopFile + "  review: codex\n", "", nil, "claude", "codex", "gpt-6.1-sol"},
		{"label without a work role", "presets: {hard: {agent: codex}, audit: {agent: claude, model: opus}}\nroles: {review: audit}\n", "hard", nil, "codex", "claude", "opus"},
		{"pin over a missing label", opusLoopFile + "  review: opus\n", "missing", []string{"--preset", "codex"}, "codex", "codex", "gpt-6.1-sol"},
		{"model pins work alone", opusLoopFile + "  review: codex\n", "missing", []string{"--model", "example"}, "claude", "codex", "example"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gh := readySpec()
			if tt.label != "" {
				gh.issues["43"] = presetTask(43, "OPEN", tt.label)
			}
			launcher := &reviewingAgent{
				recordingAgent: recordingAgent{fakeAgent: fakeAgent{gh: gh}},
				findings:       filepath.Join(t.TempDir(), "review-42.json"),
			}
			w := loopWith(t, gh, launcher, tt.file)
			w.source = fakeSource(func(_ context.Context, _ string, req workbench.Request) (loop.Bench, workbench.Lag, error) {
				return reviewingBench{benchAt: benchAt{branch: workbench.Branch(req.Number, req.Title)}, file: launcher.findings}, workbench.Lag{}, nil
			})

			_, stderr, code := runLoopRun(t, w, "42", tt.flags...)

			cmds := launcher.commands
			if code != 0 || len(cmds) != 2 || cmds[0].Name != tt.worker || cmds[1].Name != tt.reviewer || cmds[1].Dir != "/bench/review" || !containsRun(cmds[1].Args, []string{"--model", tt.model}) {
				t.Errorf("loop run %v exited %d, stderr %q, launches %+v, want %s followed by %s reviewing the branch with %s", tt.flags, code, stderr, cmds, tt.worker, tt.reviewer, tt.model)
			}
		})
	}
}

func TestLoopRunWithBlankStarterRequiresAWorkChoiceForTheTask(t *testing.T) {
	t.Parallel()
	gh := readySpec()
	launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w, _ := repoWith(t, gh, launcher, "push: false\n")
	starter, err := loopfile.Starter(loopfile.Preset{})
	if err != nil {
		t.Fatal(err)
	}
	w = withLoopFile(t, w, string(starter))

	_, stderr, code := runLoopRun(t, w, "42")

	if code == 0 || !strings.Contains(stderr, "#43") || !strings.Contains(stderr, "~/.smith/loop.yaml") || !strings.Contains(stderr, "roles.work") || !strings.Contains(stderr, "--agent") || !strings.Contains(stderr, "--preset") || len(launcher.commands) != 0 {
		t.Errorf("loop run exited %d, stderr %q, launches %d, want guidance for #43 before launch", code, stderr, len(launcher.commands))
	}
}

func TestLoopRunWithBlankStarterUsesTheExplicitAgentWithoutReview(t *testing.T) {
	t.Parallel()
	gh := readySpec()
	launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	starter, err := loopfile.Starter(loopfile.Preset{})
	if err != nil {
		t.Fatal(err)
	}
	w := withLoopFile(t, loopWiring{gh: gh, launcher: launcher, lookPath: onPath}, string(starter))

	_, stderr, code := runLoopRun(t, w, "42", "--agent", "codex")

	if code != 0 || len(launcher.commands) != 1 || launcher.commands[0].Name != "codex" {
		t.Errorf("loop run --agent codex exited %d, stderr %q, launches %d, want one codex launch", code, stderr, len(launcher.commands))
	}
}

func TestLoopRunWithWorkAloneFinishesWithoutReview(t *testing.T) {
	t.Parallel()
	gh := readySpec()
	launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w, _ := repoWith(t, gh, launcher, "push: false\n")
	w = withLoopFile(t, w, opusLoopFile)

	_, stderr, code := runLoopRun(t, w, "42")

	if code != 0 || len(launcher.commands) != 1 || launcher.commands[0].Name != "claude" {
		t.Errorf("loop run exited %d, stderr %q, launches %d, want only the claude task", code, stderr, len(launcher.commands))
	}
}

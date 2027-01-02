package cli

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/loopfile"
)

func TestLoopRunHelpExplainsAgentPermissions(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(loopHelp(t, "run")), " ")
	for _, want := range []string{
		"Interactive work, unattended work and review request maximum permissions even locally",
		"Claude uses --permission-mode bypassPermissions",
		"Upgrading smith can remove individual command approvals in interactive runs.",
		"Mandatory CLI and environment restrictions still apply",
		"On your personal machine, the agent can reach your files, credentials and other repos.",
		"On a box it can use passwordless sudo and reach other repos and provisioned secrets.",
		"Use a dedicated environment with scoped credentials for isolation.",
		"--interactive lets you steer the work at the terminal.",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("loop run --help = %q, want it to include %q", help, want)
		}
	}
}

func TestLoopListHelpExplainsTheDefaultWorkBranch(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(loopHelp(t, "list")), " ")
	want := "--branch string the exact work branch name (default: the unique local or origin match by issue number, else smith/<n>-<slug>)"
	if !strings.Contains(help, want) {
		t.Errorf("loop list --help = %q, want it to include %q", help, want)
	}
}

func loopHelp(t *testing.T, command string) string {
	t.Helper()
	root := newRootCmd()
	root.SetArgs([]string{"loop", command, "--help"})
	var out bytes.Buffer
	root.SetOut(&out)
	if err := root.Execute(); err != nil {
		t.Fatalf("loop %s --help: %v", command, err)
	}
	return out.String()
}

func TestLoopRunHelpExplainsWhichAgentGetsTheModelOverride(t *testing.T) {
	t.Parallel()
	description, flags, _ := strings.Cut(loopHelp(t, "run"), "Flags:")
	for _, entry := range []struct {
		name string
		got  string
		want string
	}{
		{"description", description, "--model alone pins every task to roles.work and sets the model for both roles.\nReview keeps its agent"},
		{"flag", flags, "sets the model for work and review. With --agent, both use that agent. Without --agent, pins tasks to roles.work and keeps the review agent"},
	} {
		if !strings.Contains(entry.got, entry.want) {
			t.Errorf("loop run --help %s = %q, want it to include %q", entry.name, entry.got, entry.want)
		}
	}
}

func TestLoopListReportsTheLoopFilePresetWithItsOwnDefaults(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "CLOSED", "ready-for-agent")}}
	w := loopWith(t, gh, &idleAgent{}, "presets: {claude: {agent: claude}}\nroles: {work: claude}\n")

	stdout, stderr, code := runLoopListIn(t, w, "42")

	want := "preset: claude (loop file)\n" +
		"agent:  claude (loop file)\n" +
		"model:  the agent's own default (loop file)\n" +
		"effort: the agent's own default (loop file)\n" +
		"review: off (built-in default)\n" +
		"push:   on (built-in default)\n" +
		"cap:    none (built-in default)\n" +
		"attempts: 2 (built-in default)\n"
	if code != 0 || !strings.HasPrefix(stdout, want) {
		t.Errorf("exit %d, stdout %q, stderr %q; want 0 and the settings\n%s", code, stdout, stderr, want)
	}
}

func TestLoopRunReportsTheReviewPresetWithFlagOverrides(t *testing.T) {
	t.Parallel()
	gh := readySpec()
	launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, launcher, opusLoopFile+"  review: codex\n")

	stdout, stderr, code := runLoopRun(t, w, "42", "--effort", "low", "--max-iterations", "1")

	want := "review: codex (loop file), agent codex (loop file), model gpt-6.1-sol (loop file), effort low (flag)\n"
	if code != 1 || !strings.Contains(stdout, "reached the cap of 1 agent runs") || !strings.Contains(stdout, want) {
		t.Errorf("loop run exited %d, stdout %q, stderr %q, want %q before stopping at the cap", code, stdout, stderr, want)
	}
}

func TestLoopRunReportsEachSettingWithItsOrigin(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	claude := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, claude, opusLoopFile)

	stdout, stderr, code := runLoopRun(t, w, "42", "--effort", "low")

	wantReport := "preset: opus (loop file)\n" +
		"agent:  claude (loop file)\n" +
		"model:  opus (loop file)\n" +
		"effort: low (flag)\n"
	wantArgs := []string{"--model", "opus", "--effort", "low"}
	if code != 0 || !strings.HasPrefix(stdout, wantReport) || len(claude.commands) != 1 || !containsRun(claude.commands[0].Args, wantArgs) {
		t.Errorf("exit %d, stdout %q, stderr %q, ran %v; want 0, the report\n%s\nand claude given %q", code, stdout, stderr, claude.commands, wantReport, wantArgs)
	}
}

func TestLoopRunFlagOverridesTheLoopFileForOneRunAndLeavesItUnchanged(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	claude := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	content := opusLoopFile
	w := loopWith(t, gh, claude, content)
	home, err := w.home()
	if err != nil {
		t.Fatal(err)
	}
	path := loopfile.Path(home)

	stdout, _, code := runLoopRun(t, w, "42", "--model", "sonnet")

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || !strings.Contains(stdout, "model:  sonnet (flag)\n") || len(claude.commands) != 1 || !containsRun(claude.commands[0].Args, []string{"--model", "sonnet"}) || string(after) != content {
		t.Errorf("exit %d, stdout %q, ran %v, loop file %q; want sonnet from a flag and the loop file unchanged", code, stdout, claude.commands, after)
	}
}

const opusLoopFile = "presets:\n" +
	"  opus:  {agent: claude, model: opus, effort: medium}\n" +
	"  codex: {agent: codex, model: gpt-6.1-sol, effort: high}\n" +
	"roles:\n" +
	"  work: opus\n"

func TestLoopRunHandsEachTaskToTheWorkPreset(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43, 44), "43": taskJSON(43, "OPEN", "ready-for-agent"), "44": taskJSON(44, "OPEN", "ready-for-agent")}}
	claude := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, claude, opusLoopFile)

	_, stderr, code := runLoopRun(t, w, "42")

	want := []string{"--model", "opus", "--effort", "medium"}
	if code != 0 || len(claude.commands) != 2 || claude.commands[0].Name != "claude" || !containsRun(claude.commands[0].Args, want) ||
		claude.commands[1].Name != "claude" || !containsRun(claude.commands[1].Args, want) {
		t.Errorf("exit %d, stderr %q, ran %v; want both tasks handed to claude given %q", code, stderr, claude.commands, want)
	}
}

func TestLoopRunWithAnAgentFlagRunsAOneOffPresetWithoutTheLoopFilesModel(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	codex := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, codex, opusLoopFile)

	stdout, stderr, code := runLoopRun(t, w, "42", "--agent", "codex")

	wantReport := "preset: one-off (flag)\n" +
		"agent:  codex (flag)\n" +
		"model:  the agent's own default (flag)\n" +
		"effort: the agent's own default (flag)\n"
	if code != 0 || !strings.HasPrefix(stdout, wantReport) || len(codex.commands) != 1 || codex.commands[0].Name != "codex" ||
		slices.Contains(codex.commands[0].Args, "--model") || slices.Contains(codex.commands[0].Args, "opus") {
		t.Errorf("exit %d, stdout %q, stderr %q, ran %v; want 0, the report\n%s\nand codex given no model", code, stdout, stderr, codex.commands, wantReport)
	}
}

func TestLoopRunWithAgentAndModelFlagsRunsAOneOffPresetOfBoth(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	pi := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, pi, opusLoopFile)

	_, stderr, code := runLoopRun(t, w, "42", "--agent", "pi", "--model", "sonnet")

	if code != 0 || len(pi.commands) != 1 || pi.commands[0].Name != "pi" || !containsRun(pi.commands[0].Args, []string{"--model", "sonnet"}) {
		t.Errorf("exit %d, stderr %q, ran %v; want pi given model sonnet", code, stderr, pi.commands)
	}
}

func TestLoopRunWithAModelFlagAloneKeepsTheWorkPresetsAgentAndEffort(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	claude := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, claude, opusLoopFile)

	_, stderr, code := runLoopRun(t, w, "42", "--model", "sonnet")

	want := []string{"--model", "sonnet", "--effort", "medium"}
	if code != 0 || len(claude.commands) != 1 || claude.commands[0].Name != "claude" || !containsRun(claude.commands[0].Args, want) {
		t.Errorf("exit %d, stderr %q, ran %v; want claude given %q", code, stderr, claude.commands, want)
	}
}

func TestLoopRunWithNoModelGivesTheAgentNone(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	claude := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, claude, "")

	_, _, code := runLoopRun(t, w, "42", "--agent", "claude")

	if code != 0 || len(claude.commands) != 1 || slices.Contains(claude.commands[0].Args, "--model") || slices.Contains(claude.commands[0].Args, "--effort") {
		t.Errorf("exit %d, ran %v; want claude given no model and no effort", code, claude.commands)
	}
}

func TestLoopRunWithAPresetFlagHandsEveryTaskToThatPreset(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43, 44), "43": taskJSON(43, "OPEN", "ready-for-agent"), "44": taskJSON(44, "OPEN", "ready-for-agent")}}
	codex := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	w := loopWith(t, gh, codex, opusLoopFile)

	stdout, stderr, code := runLoopRun(t, w, "42", "--preset", "codex")

	wantReport := "preset: codex (flag)\n" +
		"agent:  codex (flag)\n" +
		"model:  gpt-6.1-sol (flag)\n" +
		"effort: high (flag)\n"
	want := []string{"--model", "gpt-6.1-sol"}
	if code != 0 || !strings.HasPrefix(stdout, wantReport) || len(codex.commands) != 2 || codex.commands[0].Name != "codex" || !containsRun(codex.commands[0].Args, want) ||
		codex.commands[1].Name != "codex" || !containsRun(codex.commands[1].Args, want) {
		t.Errorf("exit %d, stdout %q, stderr %q, ran %v; want 0, the report\n%s\nand both tasks handed to codex given %q", code, stdout, stderr, codex.commands, wantReport, want)
	}
}

func TestLoopRunWithPresetAndEffortFlagsRunsThePresetAtThatEffort(t *testing.T) {
	gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
	claude := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
	file := "presets:\n" +
		"  opus: {agent: claude, model: opus, effort: medium}\n" +
		"  deep: {agent: claude, model: sonnet, effort: high}\n" +
		"roles:\n" +
		"  work: opus\n"
	w := loopWith(t, gh, claude, file)

	stdout, stderr, code := runLoopRun(t, w, "42", "--preset", "deep", "--effort", "low")

	want := []string{"--model", "sonnet", "--effort", "low"}
	if code != 0 || !strings.Contains(stdout, "effort: low (flag)\n") || len(claude.commands) != 1 || claude.commands[0].Name != "claude" || !containsRun(claude.commands[0].Args, want) {
		t.Errorf("exit %d, stdout %q, stderr %q, ran %v; want claude given %q", code, stdout, stderr, claude.commands, want)
	}
}

func TestLoopRunRefusesRetiredFlatAgentKeyInTheRepoFile(t *testing.T) {
	t.Parallel()

	gh := readySpec()
	idle := &idleAgent{}
	w, _ := repoWith(t, gh, idle, "push: true\nagent: codex\n")

	_, stderr, code := runLoopRun(t, w, "42")

	if code == 0 || !strings.Contains(stderr, "line 2") || !strings.Contains(stderr, "agent is set in a preset now") || !strings.Contains(stderr, "Model and effort are optional") || !strings.Contains(stderr, "presets: {main: {agent: codex}}") || !strings.Contains(stderr, "roles: {work: main}") || idle.runs != 0 || !gh.onlyDiscovered("42") {
		t.Errorf("loop run exited %d, stderr %q, launches %d, gh ran %v, want the flat agent key rejected with preset guidance after discovery alone", code, stderr, idle.runs, gh.ran)
	}
}

func TestLoopRunRefusesInvalidSettingsBeforeAnyAgentRuns(t *testing.T) {
	for name, tc := range map[string]struct {
		loopFile string
		flags    []string
		want     []string
	}{
		"unknown key":             {"# starter\n\nmodle: opus\n", []string{"--agent", "codex"}, []string{"loop.yaml", "modle", "line 3"}},
		"unknown agent":           {"presets:\n  g: {agent: gemini}\n", []string{"--agent", "codex"}, []string{"loop.yaml", "line 2", `"gemini"`, "known agents are agy, claude, codex, pi"}},
		"malformed name":          {"presets:\n  Fast: {agent: claude}\n", nil, []string{"line 2", `preset name "Fast"`}},
		"unknown role":            {"presets:\n  opus: {agent: claude}\nroles:\n  audit: opus\n", nil, []string{"line 4", `smith has no role "audit"`, "work, review"}},
		"undefined review preset": {"roles:\n  review: missing\n", nil, []string{"line 2", `role review names preset "missing"`}},
		"undefined preset":        {"roles:\n  work: missing\n", []string{"--agent", "codex"}, []string{"loop.yaml", "line 2", `role work names preset "missing"`}},
		"unknown agent flag":      {"", []string{"--agent", "gemini"}, []string{"--agent", `"gemini"`}},
		"effort off scale":        {"", []string{"--effort", "extreme"}, []string{`"extreme"`, "low, medium, high"}},
		"undefined preset flag":   {opusLoopFile, []string{"--preset", "missing"}, []string{`--preset names preset "missing"`}},
		"preset and agent flags":  {opusLoopFile, []string{"--preset", "codex", "--agent", "claude"}, []string{"--preset", "--agent", "a preset already names its agent and model"}},
		"preset and model flags":  {opusLoopFile, []string{"--preset", "codex", "--model", "sonnet"}, []string{"--preset", "--model", "a preset already names its agent and model"}},
	} {
		t.Run(name, func(t *testing.T) {
			gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
			idle := &idleAgent{}
			w := loopWith(t, gh, idle, tc.loopFile)

			_, stderr, code := runLoopRun(t, w, "42", tc.flags...)

			named := true
			for _, want := range tc.want {
				named = named && strings.Contains(stderr, want)
			}
			if code == 0 || !named || idle.runs != 0 || len(gh.ran) != 0 {
				t.Errorf("exit %d, stderr %q, %d agent runs, gh ran %v; want non-zero naming %q, no agent and no gh", code, stderr, idle.runs, gh.ran, tc.want)
			}
		})
	}
}

func TestLoopRunHelpExplainsWhenCommittedInstructionsTakeEffect(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(loopHelp(t, "run")), " ")
	if want := "Changes a task commits to these files take effect on the next run."; !strings.Contains(help, want) {
		t.Errorf("loop run --help omits %q", want)
	}
}

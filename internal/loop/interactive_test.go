package loop_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/preset"
	"github.com/byranZA/smith/internal/stack"
	"github.com/byranZA/smith/internal/tracker"
)

type agentBench struct {
	trees
	dir string
}

func (b agentBench) Open(context.Context, int) (string, error) { return b.dir, nil }

func installAgent(t *testing.T, name, script string) {
	t.Helper()
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if script != "" {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInteractivePassesPresetWithMaximumPermissionsAtTheTerminal(t *testing.T) {
	for _, tt := range []struct {
		name      string
		flags     preset.Flags
		args      []string
		withStack bool
	}{
		{"agy", preset.Flags{}, []string{"--no-server", "--dangerously-skip-permissions", "--model", "example-model", "--effort", "medium", "--prompt-interactive"}, false},
		{"claude", preset.Flags{Agent: "claude", Model: "opus", Effort: "high"}, []string{"--permission-mode", "bypassPermissions", "--model", "opus", "--effort", "high"}, true},
		{"codex", preset.Flags{Agent: "codex", Model: "o3", Effort: "high"}, []string{"--yolo", "--model", "o3", "--config", `model_reasoning_effort="high"`}, false},
		{"pi", preset.Flags{Agent: "pi", Model: "example-model", Effort: "medium"}, []string{"--model", "example-model", "--thinking", "medium"}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			installAgent(t, tt.name, `
printf '%s\n' "$PWD" "$#"
printf '<%s>\n' "$@"
echo 'Continue?' >&2
read -r answer || exit 1
echo "$answer"
`)
			task := humanTask(43)
			task.Presets = []string{"agy"}
			b := &board{tasks: []tracker.Task{task}, single: true}
			l := loopWith(t, b, tt.flags)
			dir := realTempDir(t)
			if tt.withStack {
				repoFileIn(t, dir)
				l.Stack = &stack.Stack{Command: stackCommands{events: &b.events}}
			}
			l.Bench = agentBench{dir: dir}
			l.Prompt = "Work on #{{TASK_NUMBER}} — {{TASK_TITLE}}\nKeep 'quotes' and $HOME"
			var stdout, stderr bytes.Buffer
			l.Launcher = loop.Process{Stdin: strings.NewReader("yes\n"), Stdout: &stdout, Stderr: &stderr}

			outcome, err := l.RunInteractive(t.Context(), 43)

			if err != nil || !outcome.Handed || stderr.String() != "Continue?\n" {
				t.Fatalf("RunInteractive(43) = %+v, %v, stderr %q, want task handed off with stderr %q", outcome, err, stderr.String(), "Continue?\n")
			}
			events := []string{"start 43", "stop 43"}
			if tt.withStack {
				events = []string{"up " + dir, "start 43", "stop 43", "down " + dir}
			}
			if !slices.Equal(b.events, events) {
				t.Errorf("RunInteractive(43) events = %q, want %q", b.events, events)
			}
			got := stdout.String()
			want := fmt.Sprintf("%s\n%d\n<%s>\n", dir, len(tt.args)+1, strings.Join(tt.args, ">\n<")) +
				"<Work on #43 — task\nKeep 'quotes' and $HOME\n\n## Interactive run\n"
			if !strings.HasPrefix(got, want) {
				t.Errorf("RunInteractive(43) stdout = %q, want prefix %q", got, want)
			}
			for _, instruction := range []string{
				"Before you start changing code, say briefly how you plan to do the task and check the plan with them.",
				"When the task is unclear, or you have to choose between approaches the task does not settle, ask instead of guessing.",
				"Before you commit and close #43, show them what you did and the result of the checks, and ask whether to go ahead.",
				"Before you close #43, show them your attempt report as well",
			} {
				if !strings.Contains(got, instruction) {
					t.Errorf("RunInteractive(43) stdout = %q, want instruction %q", got, instruction)
				}
			}
			if !strings.HasSuffix(got, ">\nyes\n") {
				t.Errorf("RunInteractive(43) stdout = %q, want suffix %q", got, ">\nyes\n")
			}
		})
	}
}

func TestInteractivePermissionRejectionLeavesTaskOpenAfterOneLaunch(t *testing.T) {
	l, b := agyLoop(t, `
printf '%s\n' "$1" "$2"
echo 'permission mode rejected' >&2
exit 2
`)
	var stdout, stderr bytes.Buffer
	l.Launcher = loop.Process{Stdout: &stdout, Stderr: &stderr}
	outcome, err := l.RunInteractive(t.Context(), 42)
	want := []string{"start 43", "stop 43"}
	if err != nil || !outcome.Handed || outcome.Succeeded() || !b.tasks[0].Open || !slices.Equal(b.events, want) ||
		stdout.String() != "--no-server\n--dangerously-skip-permissions\n" || stderr.String() != "permission mode rejected\n" {
		t.Errorf("RunInteractive(42) = %+v, %v, tasks %+v, events %q, stdout %q, stderr %q, want one rejected launch leaving #43 open", outcome, err, b.tasks, b.events, stdout.String(), stderr.String())
	}
}

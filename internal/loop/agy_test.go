package loop_test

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
	"github.com/byranZA/smith/internal/preset"
	"github.com/byranZA/smith/internal/stack"
	"github.com/byranZA/smith/internal/tracker"
	"github.com/byranZA/smith/internal/workbench"
)

type agyBench struct {
	trees
	dir string
}

func (b agyBench) Open(context.Context, int) (string, error) { return b.dir, nil }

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

func agyLoop(t *testing.T, script string) (loop.Loop, *board) {
	t.Helper()
	installAgent(t, "agy", script)
	b := &board{tasks: []tracker.Task{labelled(43, "codex")}}
	l := loopWith(t, b, preset.Flags{Agent: "agy"})
	l.Bench = agyBench{dir: realTempDir(t)}
	l.ToolsDir = toolsDir(t)
	return l, b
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
			l.Bench = agyBench{dir: dir}
			l.Prompt = "Work on #{{TASK_NUMBER}} — {{TASK_TITLE}}\nKeep 'quotes' and $HOME"
			var stdout, stderr bytes.Buffer
			l.Launcher = loop.Process{Stdin: strings.NewReader("yes\n"), Stdout: &stdout, Stderr: &stderr}

			outcome, err := l.RunInteractive(t.Context(), 43)

			if err != nil || !outcome.Handed || stderr.String() != "Continue?\n" {
				t.Fatalf("RunInteractive(43) = %+v, %v, stderr %q, want task handed off with stderr %q", outcome, err, stderr.String(), "Continue?\n")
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

func withReview(t *testing.T, l loop.Loop, flags preset.Flags) loop.Loop {
	t.Helper()
	file := presetFile
	file.Roles = map[string]string{"work": "opus", "review": "opus"}
	choice, err := preset.Choose(file, flags)
	if err != nil {
		t.Fatal(err)
	}
	resolved, ok := choice.Review()
	if !ok {
		t.Fatal("Review() = unset, want enabled")
	}
	l.Presets = choice
	l.Review = &loop.Review{Preset: resolved, Prompt: loop.BuiltinReviewPrompt()}
	return l
}

func TestAgySelectionAcrossWorkAndReview(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name         string
		flags        preset.Flags
		label        string
		work, review []string
	}{
		{
			"run pinned to agy over a codex task", preset.Flags{Agent: "agy"}, "codex",
			[]string{"agy", "--no-server", "--dangerously-skip-permissions", "--print"},
			[]string{"agy", "--no-server", "--dangerously-skip-permissions", "--print"},
		},
		{
			"task alone uses agy", preset.Flags{}, "agy",
			[]string{"agy", "--no-server", "--dangerously-skip-permissions", "--model", "example-model", "--effort", "medium", "--print"},
			[]string{"claude", "--permission-mode", "bypassPermissions", "--model", "opus", "--print"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			b := &board{tasks: []tracker.Task{labelled(43, tt.label)}}
			l, _ := reviewingLoop(t, b, noFindings)
			l = withReview(t, l, tt.flags)
			outcome, err := l.Run(t.Context(), 42)
			got := launches(b)
			if err != nil || !outcome.Complete() || len(got) != 2 {
				t.Fatalf("Run() = %+v, %v, %d launches, want a complete run with two launches", outcome, err, len(got))
			}
			if !slices.Equal(got[0], append(tt.work, "43")) {
				t.Errorf("Run() work command = %q, want %q for #43", got[0], tt.work)
			}
			args, prompt := got[1][:len(got[1])-1], got[1][len(got[1])-1]
			if !slices.Equal(args, tt.review) || !strings.Contains(prompt, "review step") {
				t.Errorf("Run() review command = %q %.60q, want %q with the review prompt", args, prompt, tt.review)
			}
		})
	}
}

func agyReview(t *testing.T, script, findings string) (loop.Loop, *board) {
	t.Helper()
	clone, _ := cloned(t)
	bench, err := workbench.Setup(t.Context(), connection.System(), clone, t.TempDir(), workbench.Request{Number: 42, Title: "spec"})
	if err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	installAgent(t, "agy", script)
	t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+path)
	t.Setenv("FINDINGS_FILE", bench.FindingsFile(42))
	t.Setenv("FINDINGS", findings)
	b := &board{tasks: []tracker.Task{closed(agentTask(43))}}
	l := loopOn(t, b, loop.Process{Stderr: &bytes.Buffer{}})
	l.Bench = bench
	l = withReview(t, l, preset.Flags{Agent: "agy"})
	return l, b
}

func TestAgyBuiltinReviewFilesFindingsFromAllThreeAxes(t *testing.T) {
	l, b := agyReview(t, `
set -eu
[ "$#" = 4 ] && [ "$1" = --no-server ] && [ "$2" = --dangerously-skip-permissions ] && [ "$3" = --print ] || exit 1
case "$4" in
  *"Start three subagents"*"each with a fresh context"*"### Spec brief"*"### Standards brief"*"### Quality brief"*) ;;
  *) exit 1 ;;
esac
case "$4" in
  *"$FINDINGS_FILE"*) printf '%s\n' "$FINDINGS" > "$FINDINGS_FILE" ;;
  *) exit 1 ;;
esac
`, findingsFile("",
		finding("quality", "minor", "human", "Simplify parsing"),
		finding("spec", "blocker", "human", "Restore output"),
		finding("standards", "major", "human", "Fix error handling"),
	))
	var progress bytes.Buffer
	l.Progress = &progress

	outcome, err := l.Run(t.Context(), 42)

	want := []loop.Filed{{Number: 101, ID: "S1"}, {Number: 102, ID: "St1"}, {Number: 103, ID: "Q1"}}
	if err != nil || outcome.Ending() != loop.WaitingOnHuman || !slices.Equal(outcome.Filed, want) ||
		!slices.Contains(b.events, "mark reviewed 42") || len(b.filed) != 3 {
		t.Fatalf("Run() = %+v, %v, events %q, progress %q, want %v filed and #42 marked reviewed", outcome, err, b.events, progress.String(), want)
	}
	for i, title := range []string{"Restore output", "Fix error handling", "Simplify parsing"} {
		if got := b.filed[i].Title; got != title {
			t.Errorf("Run() filed #%d as %q, want %q", want[i].Number, got, title)
		}
	}
}

func TestAgyReviewRejectsFindingsWhenTheAgentChangesTheWorktree(t *testing.T) {
	l, b := agyReview(t, `
echo changed > stray.txt
printf '%s\n' "$FINDINGS" > "$FINDINGS_FILE"
`, findingsFile("", finding("spec", "major", "human", "Restore output")))

	outcome, err := l.Run(t.Context(), 42)

	if err != nil || outcome.Ending() != loop.ReviewFailed || !strings.Contains(outcome.Report("spec #42", l.Limits), "stray.txt") ||
		len(b.filed) != 0 || slices.Contains(b.events, "mark reviewed 42") {
		t.Errorf("Run() = %+v, %v, events %q, want review failed naming stray.txt with no findings filed", outcome, err, b.events)
	}
}

func TestAgyRunsInThePreparedWorktreeWithFreshToolsOnEachAttempt(t *testing.T) {
	for _, location := range []string{"local", "box"} {
		t.Run(location, func(t *testing.T) {
			l, b := agyLoop(t, `
[ -S "$SMITH_TOOLS" ] || exit 1
printf '%s\n' "$SMITH_TOOLS" "$PWD" "$SMITH_PINNED" "$#" "$@"
echo progress >&2
`)
			l.Preparer = preparing{board: b}
			l.Prompt = "Work on #{{TASK_NUMBER}}\nKeep 'quotes' and $HOME"
			t.Setenv("SMITH_TOOLS", "stale")
			t.Setenv("SMITH_PINNED", "local")
			var stdout, stderr bytes.Buffer
			p := loop.Process{Stdout: &stdout, Stderr: &stderr}
			pinned := "local"
			if location == "box" {
				t.Setenv("PATH", os.Getenv("PATH")+":/bin")
				p.Mise = standInMise(t)
				pinned = "from-mise"
			}
			l.Launcher = p

			outcome, err := l.Run(t.Context(), 42)
			if err != nil || outcome.Ending() != loop.AttemptsExhausted {
				t.Fatalf("Run() = %+v, %v, want attempts exhausted", outcome, err)
			}
			dir := outcome.Left[43]
			want := dir + "\n" + pinned + "\n4\n--no-server\n--dangerously-skip-permissions\n--print\nWork on #43\nKeep 'quotes' and $HOME\n"
			first, rest, _ := strings.Cut(stdout.String(), "\n")
			second, _, _ := strings.Cut(strings.TrimPrefix(rest, want), "\n")
			if first == second || !strings.HasPrefix(first, l.ToolsDir) || !strings.HasPrefix(second, l.ToolsDir) {
				t.Errorf("Run() sockets = %q, %q, want distinct paths under %q", first, second, l.ToolsDir)
			}
			if got := stdout.String(); got != first+"\n"+want+second+"\n"+want || stderr.Len() != 0 {
				t.Errorf("Run() stdout = %q, stderr = %q, want each socket followed by %q and no diagnostics", got, stderr.String(), want)
			}
			events := []string{"prepare " + dir, "start 43", "stop 43", "prepare " + dir, "start 43", "fail 43"}
			if !slices.Equal(b.events, events) {
				t.Errorf("Run() events = %q, want %q", b.events, events)
			}
		})
	}
}

func TestAgyMissingStopsBeforeRetryingOrFailingTheTask(t *testing.T) {
	l, b := agyLoop(t, "")
	l.Launcher = loop.Process{}

	outcome, err := l.Run(t.Context(), 42)
	if err != nil || outcome.Ending() != loop.AgentBroken || !errors.Is(outcome.Broken.Failure, loop.ErrNotStarted) || !slices.Equal(b.events, []string{"start 43", "stop 43"}) {
		t.Errorf("Run() = %+v, %v, events %q, want agent broken after one launch", outcome, err, b.events)
	}
	if got, want := outcome.Report("spec #42", loop.Limits{MaxAttempts: 2}), "if this is a sign-in problem, `smith machine auth <box> agy` fixes it"; !strings.Contains(got, want) {
		t.Errorf("Report() = %q, want it to contain %q", got, want)
	}
}

func TestAgyFailureShowsOnlyTheLast64KiBOfDiagnosticsPerAttempt(t *testing.T) {
	l, b := agyLoop(t, `
echo response
echo discarded >&2
i=0
while [ "$i" -lt 1024 ]; do
  printf '%063d\n' 0 >&2
  i=$((i+1))
done
exit 3
`)
	var stdout, stderr bytes.Buffer
	l.Launcher = loop.Process{Stdout: &stdout, Stderr: &stderr}

	outcome, err := l.Run(t.Context(), 42)
	events := []string{"start 43", "stop 43", "start 43", "stop 43"}
	if err != nil || outcome.Ending() != loop.AgentBroken || !slices.Equal(b.events, events) {
		t.Errorf("Run() = %+v, %v, events %q, want agent broken after two failures", outcome, err, b.events)
	}
	want := "smith: earlier agent output was cut; showing the last 64 KiB\n" + strings.Repeat(strings.Repeat("0", 63)+"\n", 1023)
	if stdout.String() != "response\nresponse\n" || stderr.String() != want+want {
		t.Errorf("Run() stdout = %q, stderr = %d bytes starting with %q, want two responses and two warned 64 KiB tails", stdout.String(), stderr.Len(), stderr.String()[:min(80, stderr.Len())])
	}
}

type interruptOnOutput struct {
	output bytes.Buffer
	cancel context.CancelFunc
}

func (w *interruptOnOutput) Write(p []byte) (int, error) {
	w.cancel()
	return w.output.Write(p)
}

func TestAgyStreamsOutputBeforeExitAndStopsOnCancellation(t *testing.T) {
	l, b := agyLoop(t, "echo running\nexec /bin/sleep 10\n")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stdout := &interruptOnOutput{cancel: cancel}
	l.Launcher = loop.Process{Stdout: stdout, Stderr: &bytes.Buffer{}}
	r := &recorder{}
	l.Recorder = r

	_, err := l.Run(ctx, 42)
	if !errors.Is(err, context.Canceled) || stdout.output.String() != "running\n" || !slices.Equal(r.endings, []loop.Ending{loop.Stopped}) || !slices.Equal(b.events, []string{"start 43", "stop 43"}) {
		t.Errorf("Run() error = %v, stdout = %q, endings = %q, events = %q, want cancellation after streamed output with task unmarked", err, stdout.output.String(), r.endings, b.events)
	}
}

package loop_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/preset"
	"github.com/byranZA/smith/internal/tracker"
)

type agyBench struct {
	trees
	dir string
}

func (b agyBench) Open(context.Context, int) (string, error) { return b.dir, nil }

func agyLoop(t *testing.T, script string) (loop.Loop, *board) {
	t.Helper()
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if script != "" {
		if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	b := &board{tasks: []tracker.Task{labelled(43, "codex")}}
	l := loopWith(t, b, preset.Flags{Agent: "agy"})
	l.Bench = agyBench{dir: realTempDir(t)}
	l.ToolsDir = toolsDir(t)
	return l, b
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

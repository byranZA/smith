package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/prepare"
	"github.com/byranZA/smith/internal/repofile"
	"github.com/byranZA/smith/internal/stack"
)

const reviewLoopFile = opusLoopFile + "  review: codex\nlimits: {agent_runs: 3}\n"

// editingAgent commits new instructions on the first task and records the history each agent sees.
type editingAgent struct {
	reviewingAgent
	t       *testing.T
	next    string
	history []string
}

func (a *editingAgent) Launch(ctx context.Context, cmd agent.Command) error {
	a.t.Helper()
	a.history = append(a.history, gitIn(a.t, cmd.Dir, "log", "-1", "--format=%s"))
	prompt := cmd.Args[len(cmd.Args)-1]
	if _, path, ok := strings.Cut(prompt, " "); ok && filepath.IsAbs(path) {
		a.findings = path
		return a.reviewingAgent.Launch(ctx, cmd)
	}
	if len(a.history) == 1 {
		writeRepoFile(a.t, cmd.Dir, "repo.yaml", a.next)
		writeRepoFile(a.t, cmd.Dir, "prompt.md", "updated issue **#{{TASK_NUMBER}} now")
		writeRepoFile(a.t, cmd.Dir, "review.md", "audit {{FINDINGS_FILE}}")
		gitIn(a.t, cmd.Dir, "add", ".smith")
		gitIn(a.t, cmd.Dir, "commit", "-m", "change instructions")
	}
	return a.recordingAgent.Launch(ctx, cmd)
}

// instructionFixture runs the same two tasks from a local checkout or a box session.
type instructionFixture struct {
	w      loopWiring
	agent  *editingAgent
	pushes fakeOrigin
	tmux   *tmuxBox
	log    string
}

// instructionsFor seeds the work branch with the original settings and prompts.
func instructionsFor(t *testing.T, box bool) *instructionFixture {
	t.Helper()
	gh := readySpec()
	gh.issues["42"] = specJSON(43, 44)
	gh.issues["44"] = taskJSON(44, "OPEN", "ready-for-agent")
	f := &instructionFixture{log: filepath.Join(t.TempDir(), "steps")}
	f.agent = &editingAgent{t: t, next: "push: true\nprepare: echo updated >> '" + f.log + "'\n"}
	f.agent.gh = gh
	var dir string
	if box {
		f.tmux = &tmuxBox{}
		w, workspace := sessionLoop(t, gh, f.tmux)
		f.w = w
		bare := filepath.Join(workspace, "smith", "repo.git")
		dir = gitIn(t, bare, "remote", "get-url", "origin")
	} else {
		dir = clonedRepo(t)
		f.w = localRun(t, dir, gh, f.agent)
	}
	gitIn(t, dir, "switch", "-c", "smith/42-the-loop")
	initial := "push: false\n" +
		"prepare: echo original >> '" + f.log + "'\n" +
		"stack:\n  up: echo up >> '" + f.log + "'\n  down: echo down >> '" + f.log + "'\n"
	writeRepoFile(t, dir, "repo.yaml", initial)
	writeRepoFile(t, dir, "prompt.md", "original issue **#{{TASK_NUMBER}} now")
	writeRepoFile(t, dir, "review.md", "review {{FINDINGS_FILE}}")
	gitIn(t, dir, "add", ".smith")
	gitIn(t, dir, "commit", "-m", "initial instructions")
	gitIn(t, dir, "switch", "main")
	f.w.launcher = f.agent
	f.w.pusher = f.pushes.at
	f.w.newPreparer = func(source repofile.Source) loop.Preparer {
		return prepare.Preparer{Command: connection.System(), Source: source}
	}
	f.w.newStack = func(state, key, branch string, source repofile.Source) runStack {
		return &stack.Stack{Command: prepare.Preparer{Command: connection.System()}, State: state, Key: key, Branch: branch, Source: source}
	}
	return f
}

// run starts Smith and, on a box, runs the command tmux received under mise.
func (f *instructionFixture) run(t *testing.T, personal string, flags ...string) string {
	t.Helper()
	w := withLoopFile(t, f.w, personal)
	issue := "42"
	if f.tmux != nil {
		if _, stderr, code := runLoopRun(t, w, "42", append([]string{"--repo", "smith"}, flags...)...); code != 0 {
			t.Fatalf("box startup exited %d, stderr %q", code, stderr)
		}
		calls := started(f.tmux)
		call := calls[len(calls)-1]
		w.workdir = func() (string, error) { return call[6], nil }
		w.lookPath = onPath
		w.git = connection.System()
		args := call[slices.Index(call, "run")+1:]
		issue, flags = args[0], args[1:]
		defer delete(f.tmux.live, tmuxTarget(call))
	} else {
		flags = append(flags, "--stack")
	}
	stdout, stderr, code := runLoopRun(t, w, issue, flags...)
	if code != 0 {
		t.Fatalf("loop run exited %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	return stdout
}

// checkSteps compares the commands that ran outside the agent.
func (f *instructionFixture) checkSteps(t *testing.T, want string) {
	t.Helper()
	data, err := os.ReadFile(f.log)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); got != want {
		t.Errorf("prepare and stack commands = %q, want %q", got, want)
	}
}

func TestLoopRunKeepsTheInitialInstructionsThroughReview(t *testing.T) {
	for _, location := range []string{"local", "box"} {
		t.Run(location, func(t *testing.T) {
			f := instructionsFor(t, location == "box")
			f.run(t, reviewLoopFile)
			a := f.agent
			if !slices.Equal(a.history, []string{"initial instructions", "change instructions", "change instructions"}) || len(f.pushes.pushed) != 0 {
				t.Fatalf("agent history %q, pushes %q, want both tasks and review on the advancing branch with push off", a.history, f.pushes.pushed)
			}
			if !slices.Contains(a.commands[1].Args, "original issue **#44 now") || !slices.Contains(a.commands[2].Args, "review "+a.findings) {
				t.Errorf("launches = %+v, want the original task and review prompts", a.commands)
			}
			f.checkSteps(t, "original\nup\noriginal\nup\noriginal\nup\ndown\n")
		})
	}
}

func TestLoopRunReadsLandedInstructionsWithTheCurrentLoopFile(t *testing.T) {
	for _, location := range []string{"local", "box"} {
		t.Run(location, func(t *testing.T) {
			f := instructionsFor(t, location == "box")
			f.run(t, reviewLoopFile, "--no-review")
			a := f.agent
			a.gh.issues["42"] = specJSON(43, 44, 45)
			a.gh.issues["45"] = taskJSON(45, "OPEN", "ready-for-agent")
			a.commands = nil
			stdout := f.run(t, "presets: {work: {agent: codex}, audit: {agent: claude}}\nroles: {work: work, review: audit}\nlimits: {agent_runs: 2}\n")
			if len(a.commands) != 2 || a.commands[0].Name != "codex" || a.commands[1].Name != "claude" ||
				!slices.Contains(a.commands[0].Args, "updated issue **#45 now") || !slices.Contains(a.commands[1].Args, "audit "+a.findings) {
				t.Errorf("next run launches = %+v, want updated task and review prompts with the new work and review presets", a.commands)
			}
			if len(f.pushes.pushed) != 1 || !strings.Contains(stdout, "cap:    2 agent runs (loop file)") {
				t.Errorf("next run pushes %q, stdout %q, want one push and the operator's cap of two", f.pushes.pushed, stdout)
			}
			f.checkSteps(t, "original\nup\noriginal\nup\ndown\nupdated\nupdated\n")
		})
	}
}

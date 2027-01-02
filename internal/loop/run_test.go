package loop_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/preset"
	"github.com/byranZA/smith/internal/tracker"
)

// board fakes spec #42's tracker and an agent that closes each task not in leaveOpen.
// A Fail that succeeds hands the task to a human, as the tracker does.
type board struct {
	tasks     []tracker.Task
	leaveOpen []int
	reads     int
	launched  []agent.Command
	// events logs each label write and agent launch, in order.
	events []string
	// refuse, when set, is what every label write fails with.
	refuse error
	// deadlines holds how long each logged label write had left to run, zero for no limit.
	deadlines []time.Duration
	// comments holds each comment posted, in order.
	comments []posted
	// refuseComment, when set, is what every comment write fails with.
	refuseComment error
	// single, when set, makes the board a task named on its own.
	single bool
	// parent, when set with single, is the spec the single task is a child of;
	// siblings are its other tasks.
	parent   int
	siblings []tracker.Task
	// standalone makes the board a task with no parent until the review files
	// a sub-issue under it, when it reads as a spec of the same number.
	standalone bool
	// reviewed and reviewing are the review marks the issue carries.
	reviewed, reviewing bool
	// refuseStartReview, when set, is what adding the reviewing mark fails with.
	refuseStartReview error
	// filed holds each task filed under the spec, in order, and refuseFile
	// makes the filing of the task with that many already filed fail.
	filed      []tracker.NewTask
	refuseFile *int
	// existing holds the comments the issue already carries, which an
	// execution reads, and refuseEdit and refuseMark make the edit of a
	// comment and the mark of the issue as reviewed fail.
	existing               []tracker.Comment
	refuseEdit, refuseMark error
}

// posted is a comment posted on issue number.
type posted struct {
	number int
	body   string
}

func (b *board) Comment(ctx context.Context, number int, body string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.refuseComment != nil {
		return b.refuseComment
	}
	b.comments = append(b.comments, posted{number: number, body: body})
	return nil
}

func (b *board) Post(ctx context.Context, number int, body string) (int64, error) {
	if err := b.Comment(ctx, number, body); err != nil {
		return 0, err
	}
	b.events = append(b.events, "post review")
	return int64(len(b.comments) - 1), nil
}

func (b *board) EditComment(_ context.Context, id int64, body string) error {
	b.events = append(b.events, "edit review")
	if b.refuseEdit != nil {
		return b.refuseEdit
	}
	b.comments[id].body = body
	return nil
}

// File adds the task to the spec as the next issue after those it has, open
// and meant for who the task says.
func (b *board) File(_ context.Context, _ int, task tracker.NewTask) (int, error) {
	if b.refuseFile != nil && len(b.filed) == *b.refuseFile {
		return 0, errors.New("HTTP 502")
	}
	b.events = append(b.events, "file "+task.Title)
	b.filed = append(b.filed, task)
	number := 100 + len(b.filed)
	b.tasks = append(b.tasks, tracker.Task{Number: number, Title: task.Title, Open: true, For: task.For, Body: task.Body})
	return number, nil
}

func (b *board) Start(ctx context.Context, number int) error {
	return b.write(ctx, "start", number)
}

func (b *board) StartReview(ctx context.Context, number int) error {
	if err := b.write(ctx, "start review", number); err != nil {
		return err
	}
	return b.refuseStartReview
}

func (b *board) StopReview(ctx context.Context, number int) error {
	return b.write(ctx, "stop review", number)
}

func (b *board) MarkReviewed(ctx context.Context, number int) error {
	if b.refuseMark != nil {
		return b.refuseMark
	}
	return b.write(ctx, "mark reviewed", number)
}

func (b *board) Stop(ctx context.Context, number int) error {
	return b.write(ctx, "stop", number)
}

func (b *board) Fail(ctx context.Context, number int) error {
	if err := b.write(ctx, "fail", number); err != nil {
		return err
	}
	for i := range b.tasks {
		if b.tasks[i].Number == number {
			b.tasks[i].For = tracker.Human
		}
	}
	return nil
}

// write logs a label write of verb on task number, which like gh never reaches the tracker once ctx is done.
func (b *board) write(ctx context.Context, verb string, number int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.events = append(b.events, verb+" "+strconv.Itoa(number))
	b.deadlines = append(b.deadlines, deadlineOf(ctx))
	return b.refuse
}

// deadlineOf is how long ctx has left before its deadline, or zero when it has none.
func deadlineOf(ctx context.Context) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0
	}
	return time.Until(deadline)
}

func (b *board) Execution(_ context.Context, number int) (tracker.Execution, error) {
	b.reads++
	if b.parent != 0 && number == b.parent {
		return tracker.Execution{Number: number, Title: "spec", Tasks: append(slices.Clone(b.siblings), b.tasks...), Reviewed: b.reviewed}, nil
	}
	if b.parent != 0 {
		return tracker.Execution{Number: b.parent, Title: "spec", Single: true, Tasks: slices.Clone(b.tasks)}, nil
	}
	if b.standalone && len(b.filed) == 0 {
		return tracker.Execution{Number: number, Title: "task", Single: true, Tasks: slices.Clone(b.tasks[:1]), Reviewed: b.reviewed}, nil
	}
	return tracker.Execution{Number: number, Title: "spec", Single: b.single, Tasks: slices.Clone(b.tasks), Reviewed: b.reviewed, Reviewing: b.reviewing, Comments: slices.Clone(b.existing)}, nil
}

func (b *board) Task(_ context.Context, number int) (tracker.Task, error) {
	for _, task := range b.tasks {
		if task.Number == number {
			return task, nil
		}
	}
	return tracker.Task{}, &tracker.NotFoundError{Number: number}
}

func (b *board) Launch(_ context.Context, cmd agent.Command) error {
	b.launched = append(b.launched, cmd)
	b.events = append(b.events, "launch "+taskOf(cmd))
	n, err := strconv.Atoi(taskOf(cmd))
	if err != nil {
		return err
	}
	if slices.Contains(b.leaveOpen, n) {
		return nil
	}
	for i := range b.tasks {
		if b.tasks[i].Number == n {
			b.tasks[i].Open = false
		}
	}
	return nil
}

func (b *board) handed() []string {
	var prompts []string
	for _, cmd := range b.launched {
		prompts = append(prompts, taskOf(cmd))
	}
	return prompts
}

// taskOf is the task number a prompt of "{{TASK_NUMBER}}", with any note after it, hands the agent.
func taskOf(cmd agent.Command) string {
	return strings.Fields(cmd.Args[len(cmd.Args)-1])[0]
}

func run(t *testing.T, b *board) loop.Outcome {
	t.Helper()
	outcome, err := loopOn(t, b, b).Run(t.Context(), 42)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	return outcome
}

func TestRunHandsEachTaskToItsOwnAgentRunInOrder(t *testing.T) {
	b := &board{tasks: []tracker.Task{agentTask(43), agentTask(44)}}

	outcome := run(t, b)

	if got, want := b.handed(), []string{"43", "44"}; !slices.Equal(got, want) || !outcome.Complete() {
		t.Errorf("handed %v, complete %v; want %v and the spec complete", got, outcome.Complete(), want)
	}
}

func TestRunStopsWithoutAnAgentWhenOnlyBlockedOrHumanTasksRemain(t *testing.T) {
	b := &board{tasks: []tracker.Task{humanTask(43), agentTask(44, tracker.Blocker{Number: 43, Open: true})}}

	outcome := run(t, b)

	if len(b.launched) != 0 || outcome.Complete() || !slices.Equal(numbers(outcome.Remaining.Human), []int{43}) || !slices.Equal(numbers(outcome.Remaining.Blocked), []int{44}) {
		t.Errorf("launched %d, outcome %+v; want no agent run, #43 waiting on a human and #44 blocked", len(b.launched), outcome)
	}
}

func TestRunOnACompleteSpecRunsNoAgent(t *testing.T) {
	b := &board{tasks: []tracker.Task{closed(agentTask(43)), closed(agentTask(44))}}

	outcome := run(t, b)

	if len(b.launched) != 0 || !outcome.Complete() {
		t.Errorf("launched %d, complete %v; want no agent run and the spec complete", len(b.launched), outcome.Complete())
	}
}

func TestRunRetriesATaskLeftOpenThenSkipsItAndWorksTheRest(t *testing.T) {
	b := &board{tasks: []tracker.Task{agentTask(43), agentTask(44)}, leaveOpen: []int{43}}

	outcome := run(t, b)

	if got := b.handed(); !slices.Equal(got, []string{"43", "43", "44"}) || !slices.Equal(numbers(outcome.Remaining.Skipped), []int{43}) || outcome.Complete() {
		t.Errorf("handed %v, outcome %+v; want #43 twice then #44, and #43 named as skipped", got, outcome)
	}
}

func TestRunStopsAtTheIterationCap(t *testing.T) {
	b := &board{tasks: []tracker.Task{agentTask(43), agentTask(44), agentTask(45)}, leaveOpen: []int{43, 44, 45}}
	l := loopOn(t, b, b)
	l.Limits.MaxIterations = 3

	outcome, err := l.Run(t.Context(), 42)

	if err != nil || len(b.launched) != 3 || !outcome.Capped || outcome.Complete() {
		t.Errorf("Run() = %+v, %v after %d agent runs; want 3 runs and the cap reported", outcome, err, len(b.launched))
	}
}

func TestRunThatCompletesTheSpecOnItsLastAllowedRunIsNotCapped(t *testing.T) {
	b := &board{tasks: []tracker.Task{agentTask(43), agentTask(44)}}
	l := loopOn(t, b, b)
	l.Limits.MaxIterations = 2

	outcome, err := l.Run(t.Context(), 42)

	if err != nil || outcome.Capped || !outcome.Complete() {
		t.Errorf("Run() = %+v, %v; want the spec complete and not capped", outcome, err)
	}
}

func TestRunLeavesAFailedAttemptsWorkForTheNextAttempt(t *testing.T) {
	b := &board{tasks: []tracker.Task{agentTask(43)}}
	tree := &wip{board: b}

	if _, err := loopOn(t, b, tree).Run(t.Context(), 42); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if !slices.Equal(tree.found, []string{"", "half done"}) {
		t.Errorf("working tree seen by each attempt = %q, want empty then the first attempt's changes", tree.found)
	}
}

// wip is a launcher whose agent leaves uncommitted changes in a working tree on its first attempt and finishes on its second.
type wip struct {
	board *board
	tree  string
	found []string
}

func (w *wip) Launch(ctx context.Context, cmd agent.Command) error {
	w.found = append(w.found, w.tree)
	if w.tree == "" {
		w.tree = "half done"
		return nil
	}
	return w.board.Launch(ctx, cmd)
}

func TestRunPicksUpATaskFiledMidRun(t *testing.T) {
	b := &board{tasks: []tracker.Task{agentTask(43)}}
	filing := &filer{board: b, file: agentTask(50)}

	if _, err := loopOn(t, b, filing).Run(t.Context(), 42); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if got, want := b.handed(), []string{"43", "50"}; !slices.Equal(got, want) {
		t.Errorf("handed %v, want %v", got, want)
	}
}

// filer is a launcher whose agent also files a new task against the spec on its first run.
type filer struct {
	board *board
	file  tracker.Task
	filed bool
}

func (f *filer) Launch(ctx context.Context, cmd agent.Command) error {
	if !f.filed {
		f.board.tasks = append(f.board.tasks, f.file)
		f.filed = true
	}
	return f.board.Launch(ctx, cmd)
}

func TestRunStartsNoFurtherTaskOnceInterrupted(t *testing.T) {
	b := &board{tasks: []tracker.Task{agentTask(43), agentTask(44)}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	_, err := loopOn(t, b, failing{board: b, cancel: cancel}).Run(ctx, 42)

	if !errors.Is(err, context.Canceled) || !slices.Equal(b.handed(), []string{"43"}) {
		t.Errorf("Run() error = %v, handed %v; want context.Canceled after #43 alone", err, b.handed())
	}
}

func TestAnInterruptedRunUnmarksTheTaskItWasWorking(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		run  func(loop.Loop, context.Context) error
	}{
		{"unattended", func(l loop.Loop, ctx context.Context) error { _, err := l.Run(ctx, 42); return err }},
		{"interactive", func(l loop.Loop, ctx context.Context) error { _, err := l.RunInteractive(ctx, 42); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b := &board{tasks: []tracker.Task{agentTask(43), agentTask(44)}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			err := tt.run(loopOn(t, b, failing{board: b, cancel: cancel}), ctx)

			if want := []string{"start 43", "launch 43", "stop 43"}; !errors.Is(err, context.Canceled) || !slices.Equal(b.events, want) {
				t.Errorf("run made %q with error %v; want %q and context.Canceled", b.events, err, want)
			}
		})
	}
}

func TestAnInterruptedRunBoundsTheUnmarkingByAShortTimeout(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	if _, err := loopOn(t, b, failing{board: b, cancel: cancel}).Run(ctx, 42); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}

	if last := b.deadlines[len(b.deadlines)-1]; last <= 0 || last > 30*time.Second {
		t.Errorf("Run() unmarked #43 with %v left to run, want a limit of at most 30s", last)
	}
}

func TestAnInterruptedRunWarnsOfAFailedUnmarking(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}, refuse: errors.New("HTTP 403")}
	var progress strings.Builder
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	l := loopOn(t, b, failing{board: b, cancel: cancel})
	l.Progress = &progress

	_, err := l.Run(ctx, 42)

	want := []string{"smith: warning: could not remove the worked mark from #43: HTTP 403"}
	if !errors.Is(err, context.Canceled) || !containsLines(progress.String(), want) {
		t.Errorf("Run() error = %v with progress\n%s\nwant context.Canceled and the lines %q", err, progress.String(), want)
	}
}

func TestRunGoesByTheTrackerWhenAnAgentExitsWithAFailure(t *testing.T) {
	b := &board{tasks: []tracker.Task{agentTask(43), agentTask(44)}}

	outcome, err := loopOn(t, b, failing{board: b}).Run(t.Context(), 42)

	if err != nil || !outcome.Complete() || !slices.Equal(b.handed(), []string{"43", "44"}) {
		t.Errorf("Run() = %+v, %v, handed %v; want both tasks worked and the spec complete", outcome, err, b.handed())
	}
}

func loopOn(t *testing.T, b *board, launcher loop.Launcher) loop.Loop {
	t.Helper()
	choice, err := preset.Choose(loopfile.File{Presets: map[string]loopfile.Preset{"default": {Agent: "claude"}}, Roles: map[string]string{"work": "default"}}, preset.Flags{})
	if err != nil {
		t.Fatalf("Choose(claude work preset, no flags) error = %v", err)
	}
	return loop.Loop{Tracker: b, Launcher: launcher, Bench: trees{}, Presets: choice, Prompt: "{{TASK_NUMBER}}", Progress: io.Discard, Limits: loop.DefaultLimits()}
}

// trees is a bench whose every task worktree opens and lands without fault, each task branch ahead of the work branch by ahead commits, or unreadable with aheadErr.
type trees struct {
	noReview
	ahead    int
	aheadErr error
}

func (trees) WorkBranch() string { return "smith/42-spec" }

func (trees) TaskBranch(task int) string { return "smith/tasks/smith/42-spec/" + strconv.Itoa(task) }

func (t trees) Ahead(context.Context, int) (int, error) { return t.ahead, t.aheadErr }

func (trees) Open(_ context.Context, task int) (string, error) { return worktreeOf(task), nil }

func (trees) Land(context.Context, int) error { return nil }

func (trees) Finish(context.Context) error { return nil }

// worktreeOf is where a fake bench puts task's worktree.
func worktreeOf(task int) string { return "/bench/" + strconv.Itoa(task) }

// failing is a launcher whose agent does its work and then exits with a failure, cancelling the run first when cancel is set.
type failing struct {
	board  *board
	cancel context.CancelFunc
}

func (f failing) Launch(ctx context.Context, cmd agent.Command) error {
	if err := f.board.Launch(ctx, cmd); err != nil {
		return err
	}
	if f.cancel != nil {
		f.cancel()
	}
	return errors.New("exit status 1")
}

func TestRunAsksEveryAgentRunForTheModelAndEffort(t *testing.T) {
	b := &board{tasks: []tracker.Task{agentTask(43)}}
	l := loopOn(t, b, b)
	file := loopfile.File{Presets: map[string]loopfile.Preset{"opus": {Agent: "claude", Model: "opus", Effort: "high"}}, Roles: map[string]string{"work": "opus"}}
	choice, err := preset.Choose(file, preset.Flags{})
	if err != nil {
		t.Fatalf("Choose(%+v, no flags) error = %v", file, err)
	}
	l.Presets = choice

	if _, err := l.Run(t.Context(), 42); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	want := []string{"--permission-mode", "bypassPermissions", "--model", "opus", "--effort", "high", "--print", "43"}
	if len(b.launched) != 1 || !slices.Equal(b.launched[0].Args, want) {
		t.Errorf("launched %v, want one run with args %q", b.launched, want)
	}
}

func TestRunInteractiveAttachesTheAgentForExactlyTheNextTask(t *testing.T) {
	b := &board{tasks: []tracker.Task{agentTask(43), agentTask(44)}}

	outcome, err := loopOn(t, b, b).RunInteractive(t.Context(), 42)

	if err != nil || !slices.Equal(b.handed(), []string{"43"}) || !b.launched[0].Attached || outcome.Task.Number != 43 || !outcome.Closed() {
		t.Errorf("RunInteractive() = %+v, %v, launched %+v; want #43 alone handed to an attached agent and closed", outcome, err, b.launched)
	}
}

func TestRunInteractiveHandsTheAgentThePromptWithTheInteractiveNote(t *testing.T) {
	b := &board{tasks: []tracker.Task{agentTask(43)}}

	if _, err := loopOn(t, b, b).RunInteractive(t.Context(), 42); err != nil {
		t.Fatalf("RunInteractive() error = %v", err)
	}

	if want := loop.Prompt("{{TASK_NUMBER}}").Interactive().Render(agentTask(43), ""); len(b.launched) != 1 || b.launched[0].Args[len(b.launched[0].Args)-1] != want {
		t.Errorf("launched %+v, want one run on the prompt with the interactive note", b.launched)
	}
}

func TestRunInteractiveSucceedsOnlyWhenTheTaskWasClosed(t *testing.T) {
	tests := []struct {
		name      string
		leaveOpen []int
		want      bool
	}{
		{"closed", nil, true},
		{"left open", []int{43}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &board{tasks: []tracker.Task{agentTask(43)}, leaveOpen: tt.leaveOpen}

			outcome, err := loopOn(t, b, b).RunInteractive(t.Context(), 42)

			if err != nil || outcome.Succeeded() != tt.want {
				t.Errorf("RunInteractive() = %+v, %v; want succeeded %v", outcome, err, tt.want)
			}
		})
	}
}

func TestRunInteractiveWithNothingAvailableRunsNoAgent(t *testing.T) {
	tests := []struct {
		name  string
		tasks []tracker.Task
		want  bool
	}{
		{"spec complete", []tracker.Task{closed(agentTask(43))}, true},
		{"only a human task", []tracker.Task{humanTask(43)}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &board{tasks: tt.tasks}

			outcome, err := loopOn(t, b, b).RunInteractive(t.Context(), 42)

			if err != nil || len(b.launched) != 0 || outcome.Handed || outcome.Succeeded() != tt.want {
				t.Errorf("RunInteractive() = %+v, %v after %d agent runs; want no agent run and succeeded %v", outcome, err, len(b.launched), tt.want)
			}
		})
	}
}

func TestRunMarksATaskOnlyWhileItsAgentRuns(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43), agentTask(44)}}

	run(t, b)

	want := []string{"start 43", "launch 43", "stop 43", "start 44", "launch 44", "stop 44"}
	if !slices.Equal(b.events, want) {
		t.Errorf("Run() made %q, want %q", b.events, want)
	}
}

func TestRunHandsATaskToAHumanOnlyAfterItsLastAttempt(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43), agentTask(44)}, leaveOpen: []int{43}}

	run(t, b)

	want := []string{"start 43", "launch 43", "stop 43", "start 43", "launch 43", "fail 43", "start 44", "launch 44", "stop 44"}
	if !slices.Equal(b.events, want) {
		t.Errorf("Run() made %q, want %q", b.events, want)
	}
}

func TestRunNeverFailsATaskClosedOnItsLastAttempt(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}}
	tree := &wip{board: b}

	if _, err := loopOn(t, b, tree).Run(t.Context(), 42); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if want := []string{"start 43", "stop 43", "start 43", "launch 43", "stop 43"}; !slices.Equal(b.events, want) {
		t.Errorf("Run() made %q, want %q", b.events, want)
	}
}

func TestRunUnmarksTheTaskWhenTheIterationCapStopsIt(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}, leaveOpen: []int{43}}
	l := loopOn(t, b, b)
	l.Limits.MaxIterations = 1

	outcome, err := l.Run(t.Context(), 42)

	if want := []string{"start 43", "launch 43", "stop 43"}; err != nil || !outcome.Capped || !slices.Equal(b.events, want) {
		t.Errorf("Run() = %+v, %v after %q; want capped after %q", outcome, err, b.events, want)
	}
}

func TestRunInteractiveMarksTheTaskWhileTheAttachedAgentRuns(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}}

	if _, err := loopOn(t, b, b).RunInteractive(t.Context(), 42); err != nil {
		t.Fatalf("RunInteractive() error = %v", err)
	}

	if want := []string{"start 43", "launch 43", "stop 43"}; !slices.Equal(b.events, want) {
		t.Errorf("RunInteractive() made %q, want %q", b.events, want)
	}
}

func TestRunInteractiveNeverFailsATaskLeftOpen(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}, leaveOpen: []int{43}}
	l := loopOn(t, b, b)
	l.Limits.MaxAttempts = 1

	if _, err := l.RunInteractive(t.Context(), 42); err != nil {
		t.Fatalf("RunInteractive() error = %v", err)
	}

	if want := []string{"start 43", "launch 43", "stop 43"}; !slices.Equal(b.events, want) {
		t.Errorf("RunInteractive() made %q, want %q", b.events, want)
	}
}

func TestRunWarnsOfAFailedHandOffAndEndsWithTheTaskSkipped(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}, leaveOpen: []int{43}, refuse: errors.New("HTTP 403")}
	var progress strings.Builder
	l := loopOn(t, b, b)
	l.Progress = &progress
	l.Limits.MaxAttempts = 1

	outcome, err := l.Run(t.Context(), 42)

	want := []string{"smith: warning: could not hand #43 to a human: HTTP 403"}
	if err != nil || !slices.Equal(numbers(outcome.Remaining.Skipped), []int{43}) || !containsLines(progress.String(), want) {
		t.Errorf("Run() = %+v, %v with progress\n%s\nwant #43 skipped and the lines %q", outcome, err, progress.String(), want)
	}
}

func TestRunWarnsOfAFailedMarkAndCarriesOn(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}, refuse: errors.New("HTTP 403")}
	var progress strings.Builder
	l := loopOn(t, b, b)
	l.Progress = &progress

	outcome, err := l.Run(t.Context(), 42)

	want := []string{
		"smith: warning: could not mark #43 as worked: HTTP 403",
		"smith: warning: could not remove the worked mark from #43: HTTP 403",
	}
	if err != nil || !outcome.Complete() || !containsLines(progress.String(), want) {
		t.Errorf("Run() = %+v, %v with progress\n%s\nwant the spec complete and the lines %q", outcome, err, progress.String(), want)
	}
}

// containsLines reports whether text holds each of lines as a whole line.
func containsLines(text string, lines []string) bool {
	got := strings.Split(text, "\n")
	for _, line := range lines {
		if !slices.Contains(got, line) {
			return false
		}
	}
	return true
}

func TestRunClearsItsSpecsStaleMarksBeforeAnyAgentStarts(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{worked(closed(agentTask(43))), agentTask(44), worked(agentTask(45))}}

	run(t, b)

	want := []string{"stop 43", "stop 45", "start 44", "launch 44", "stop 44", "start 45", "launch 45", "stop 45"}
	if !slices.Equal(b.events, want) {
		t.Errorf("Run() made %q, want %q", b.events, want)
	}
}

func TestRunWarnsOfAFailedSweepAndCarriesOn(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{worked(closed(agentTask(43)))}, refuse: errors.New("HTTP 403")}
	var progress strings.Builder
	l := loopOn(t, b, b)
	l.Progress = &progress

	outcome, err := l.Run(t.Context(), 42)

	want := []string{"smith: warning: could not remove the worked mark from #43: HTTP 403"}
	if err != nil || !outcome.Complete() || !containsLines(progress.String(), want) {
		t.Errorf("Run() = %+v, %v with progress\n%s\nwant the spec complete and the lines %q", outcome, err, progress.String(), want)
	}
}

// worked is task labelled as worked, as a run that died would leave it.
func worked(task tracker.Task) tracker.Task {
	task.Working = true
	return task
}

// unreadable is a tracker whose every spec read after the first fails, cancelling the run first when cancel is set.
type unreadable struct {
	*board
	cancel context.CancelFunc
}

// errUnreadable is what an unreadable tracker's failed spec reads fail with.
var errUnreadable = errors.New("HTTP 502")

func (u unreadable) Execution(ctx context.Context, number int) (tracker.Execution, error) {
	if u.reads == 0 {
		return u.board.Execution(ctx, number)
	}
	if u.cancel != nil {
		u.cancel()
	}
	return tracker.Execution{}, errUnreadable
}

func TestRunUnmarksTheTaskWhenTheReadAfterItsAgentFails(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}}
	l := loopOn(t, b, b)
	l.Tracker = unreadable{board: b}

	_, err := l.Run(t.Context(), 42)

	if want := []string{"start 43", "launch 43", "stop 43"}; !errors.Is(err, errUnreadable) || !slices.Equal(b.events, want) {
		t.Errorf("Run() made %q with error %v; want %q and the read's error", b.events, err, want)
	}
}

func TestRunInterruptedDuringTheReadAfterItsAgentUnmarksTheTaskWithinAShortTimeout(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	l := loopOn(t, b, b)
	l.Tracker = unreadable{board: b, cancel: cancel}

	_, err := l.Run(ctx, 42)

	if want := []string{"start 43", "launch 43", "stop 43"}; !errors.Is(err, errUnreadable) || !slices.Equal(b.events, want) {
		t.Fatalf("Run() made %q with error %v; want %q and the read's error", b.events, err, want)
	}
	if last := b.deadlines[len(b.deadlines)-1]; last <= 0 || last > 30*time.Second {
		t.Errorf("Run() unmarked #43 with %v left to run, want a limit of at most 30s", last)
	}
}

func TestRunWarnsOfAFailedUnmarkingAndKeepsTheReadsError(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}, refuse: errors.New("HTTP 403")}
	var progress strings.Builder
	l := loopOn(t, b, b)
	l.Tracker = unreadable{board: b}
	l.Progress = &progress

	_, err := l.Run(t.Context(), 42)

	want := []string{"smith: warning: could not remove the worked mark from #43: HTTP 403"}
	if !errors.Is(err, errUnreadable) || !containsLines(progress.String(), want) {
		t.Errorf("Run() error = %v with progress\n%s\nwant the read's error and the lines %q", err, progress.String(), want)
	}
}

// brittle is progress output that takes its first line and then fails every write, as a closed pipe does.
type brittle struct {
	lines int
}

func (b *brittle) Write(p []byte) (int, error) {
	b.lines++
	if b.lines > 1 {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

func TestRunUnmarksTheTaskWhenReportingItsAgentsFailureFails(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}}
	l := loopOn(t, b, failing{board: b})
	l.Progress = &brittle{}

	_, err := l.Run(t.Context(), 42)

	if want := []string{"start 43", "launch 43", "stop 43"}; !errors.Is(err, io.ErrClosedPipe) || !slices.Equal(b.events, want) {
		t.Errorf("Run() made %q with error %v; want %q and the progress error", b.events, err, want)
	}
}

func TestRunInteractiveUnmarksTheTaskWhenReportingItsAgentsFailureFails(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}}
	l := loopOn(t, b, failing{board: b})
	l.Progress = &brittle{}

	_, err := l.RunInteractive(t.Context(), 42)

	if want := []string{"start 43", "launch 43", "stop 43"}; !errors.Is(err, io.ErrClosedPipe) || !slices.Equal(b.events, want) {
		t.Errorf("RunInteractive() made %q with error %v; want %q and the progress error", b.events, err, want)
	}
}

// killing is a launcher whose agent does its work and then is killed by SIGKILL.
type killing struct{ board *board }

func (k killing) Launch(ctx context.Context, cmd agent.Command) error {
	if err := k.board.Launch(ctx, cmd); err != nil {
		return err
	}
	return fmt.Errorf("run claude: %w: signal: killed", loop.ErrKilled)
}

func TestRunReportsAnAgentKilledBySIGKILLWithItsLikelyCause(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}, leaveOpen: []int{43}}
	var progress strings.Builder
	l := loopOn(t, b, killing{board: b})
	l.Progress = &progress
	l.Limits.MaxAttempts = 1

	if _, err := l.Run(t.Context(), 42); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if want := []string{"smith: the agent on #43 was killed (likely out of memory)"}; !containsLines(progress.String(), want) {
		t.Errorf("Run() progress\n%s\nwant the lines %q", progress.String(), want)
	}
}

func TestRunReportsAnyOtherAgentFailureWithItsError(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}}
	var progress strings.Builder
	l := loopOn(t, b, failing{board: b})
	l.Progress = &progress

	if _, err := l.Run(t.Context(), 42); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if want := []string{"smith: the agent on #43 ended with a failure: exit status 1"}; !containsLines(progress.String(), want) {
		t.Errorf("Run() progress\n%s\nwant the lines %q", progress.String(), want)
	}
}

func TestRunCountsAKilledAgentAsAnAttempt(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43), agentTask(44)}, leaveOpen: []int{43, 44}}

	outcome, err := loopOn(t, b, killing{board: b}).Run(t.Context(), 42)

	want := map[int]bool{43: true, 44: true}
	if err != nil || !slices.Equal(b.handed(), []string{"43", "43", "44", "44"}) || !reflect.DeepEqual(outcome.Killed, want) {
		t.Errorf("Run() = %+v, %v, handed %v; want each task handed twice, then skipped as killed %v", outcome, err, b.handed(), want)
	}
}

func TestRunMarksNoTaskKilledWhoseLastAttemptWasNot(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}, leaveOpen: []int{43}}

	outcome, err := loopOn(t, b, &scripted{board: b, exits: []error{errKilled, errExit}}).Run(t.Context(), 42)

	if err != nil || len(outcome.Remaining.Skipped) != 1 || len(outcome.Killed) != 0 {
		t.Errorf("Run() = %+v, %v; want #43 skipped and no task killed", outcome, err)
	}
}

// refusedGH is a gh whose token GitHub refuses, logging each command it is asked to run.
type refusedGH struct {
	ran []string
}

func (r *refusedGH) Run(_ context.Context, _ string, args []string, _ io.Reader, _, stderr io.Writer) error {
	r.ran = append(r.ran, strings.Join(args, " "))
	if _, err := io.WriteString(stderr, "HTTP 401: Bad credentials (https://api.github.com/graphql)\n"); err != nil {
		return err
	}
	return errors.New("exit status 1")
}

func TestRunOnATrackerThatCannotAuthenticateStopsBeforeMarkingAnyTask(t *testing.T) {
	t.Parallel()
	b := &board{tasks: []tracker.Task{agentTask(43)}}
	gh := &refusedGH{}
	l := loopOn(t, b, b)
	l.Tracker = tracker.NewGitHub(gh, tracker.DefaultLabels())

	_, err := l.Run(t.Context(), 42)

	want := "read #42: the tracker can't authenticate with gh: HTTP 401: Bad credentials (https://api.github.com/graphql)"
	marked := slices.ContainsFunc(gh.ran, func(args string) bool { return strings.HasPrefix(args, "issue edit") })
	if err == nil || err.Error() != want || marked || len(b.launched) != 0 {
		t.Errorf("Run() error = %v after gh %q and %d launches, want %q with no label write and no launch", err, gh.ran, len(b.launched), want)
	}
}

// noReview is the part of a bench for a test that never reviews: its review methods fail.
type noReview struct{}

func (noReview) OpenReview(context.Context, int) (string, error) {
	return "", errors.New("unexpected review")
}

func (noReview) ReviewBase(context.Context) (string, string, error) {
	return "", "", errors.New("unexpected review")
}

func (noReview) ReviewStrays(context.Context, string, string) (loop.Strays, error) {
	return loop.Strays{}, errors.New("unexpected review")
}

func (noReview) FindingsFile(int) string { return "" }

// ReportFile is a path no attempt writes, so a test of another behaviour posts no report.
func (noReview) ReportFile(task int) string {
	return filepath.Join(os.TempDir(), "smith-fake", "report-"+strconv.Itoa(task)+".md")
}

func (noReview) TaskTip(context.Context, int) (string, error) { return "abc1234", nil }

package loop

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/hint"
	"github.com/byranZA/smith/internal/tailbuf"
	"github.com/byranZA/smith/internal/tracker"
)

// Ending is the one outcome a run stops with, as recorded and posted.
type Ending string

// The ways an unattended run can stop.
const (
	// Complete is a run that closed every task.
	Complete Ending = "complete"
	// WaitingOnHuman is a run with no task left for an agent, only ones that
	// are blocked, meant for a human, or not ready.
	WaitingOnHuman Ending = "waiting on human"
	// CapReached is a run stopped by its cap of agent runs.
	CapReached Ending = "cap reached"
	// AttemptsExhausted is a run that skipped tasks until none was available.
	AttemptsExhausted Ending = "attempts exhausted"
	// AgentBroken is a run stopped on a task the agent failed on every
	// attempt at, or could not be started on, so likely broken itself.
	AgentBroken Ending = "agent broken"
	// ReviewFailed is a run whose review ran out of attempts without a valid
	// findings file, or changed the work branch it was to leave alone.
	ReviewFailed Ending = "review failed"
	// ReviewIncomplete is a run whose review posted its ledger but could not
	// finish filing it, for a tracker failure.
	ReviewIncomplete Ending = "review incomplete"
	// Stopped is a run interrupted by a signal.
	Stopped Ending = "stopped"
	// Failed is a run stopped on an error.
	Failed Ending = "failed"
)

// Recorder is where a run records how it ended.
type Recorder interface {
	// Record keeps ending and the stop report that says it.
	Record(ending Ending, report string) error
}

// Ending returns the outcome a run that ended as o stopped with.
func (o Outcome) Ending() Ending {
	switch {
	case o.Complete():
		return Complete
	case o.Broken != nil:
		return AgentBroken
	case o.ReviewFailure != nil:
		return ReviewFailed
	case o.ReviewIncomplete != nil:
		return ReviewIncomplete
	case o.Capped:
		return CapReached
	case len(o.Remaining.Skipped) > 0:
		return AttemptsExhausted
	default:
		return WaitingOnHuman
	}
}

// Report renders how the run of the execution called name ended: complete,
// or why it stopped and what remains open, naming the tasks it skipped, the
// attempts limits allowed each, the task worktree each was left in, and
// whether its agent was killed on its last attempt. A run stopped as agent
// broken names the task, the agent's last failure and the machine to check, and for an agent that can log in the sign-in fix.
func (o Outcome) Report(name string, limits Limits) string {
	if o.Complete() {
		return name + " complete\n" + o.noteLine() + o.filedLine() + o.hintLine()
	}
	var b strings.Builder
	switch {
	case o.Broken != nil:
		fmt.Fprintf(&b, "%s stopped: %s; check that the agent runs on %s\n", name, o.Broken.cause(), o.Broken.Machine)
		b.WriteString(o.Broken.signInLine())
	case o.ReviewFailure != nil:
		fmt.Fprintf(&b, "%s stopped: the review failed (%v); its worktree is %s\n", name, o.ReviewFailure, o.ReviewDir)
	case o.ReviewIncomplete != nil:
		fmt.Fprintf(&b, "%s stopped: the review is incomplete (%v); its ledger is posted and %d of %d findings are filed; a later run files the rest\n", name, o.ReviewIncomplete.Err, o.ReviewIncomplete.Filed, o.ReviewIncomplete.Total)
	case o.Capped:
		fmt.Fprintf(&b, "%s stopped: reached the cap of %d agent runs\n", name, limits.MaxIterations)
	case len(o.Remaining.Skipped) > 0:
		fmt.Fprintf(&b, "%s stopped: the agent left a task open on every attempt\n", name)
	default:
		fmt.Fprintf(&b, "%s stopped: no task is available for an agent\n", name)
	}
	b.WriteString(Kinds(o.Remaining, limits, false))
	for _, task := range o.Remaining.Skipped {
		fmt.Fprintf(&b, "  #%d left in %s", task.Number, o.Left[task.Number])
		if o.Killed[task.Number] {
			b.WriteString(": the agent was " + KilledCause)
		}
		b.WriteString("\n")
	}
	b.WriteString(o.noteLine())
	b.WriteString(o.filedLine())
	b.WriteString(o.hintLine())
	return b.String()
}

// stackLine says the stack did not stop and why, or nothing when it did.
func (o Outcome) stackLine() string {
	if o.StackFailure == nil {
		return ""
	}
	return "  the stack did not stop: " + o.StackFailure.Error() + "\n"
}

// noteLine says what the run noted about its review, or nothing.
func (o Outcome) noteLine() string {
	if o.Note == "" {
		return ""
	}
	return "  note: " + o.Note + "\n"
}

// hintLine says what to run next, or nothing.
func (o Outcome) hintLine() string {
	if o.Hint == "" {
		return ""
	}
	return "  hint: " + o.Hint + "\n"
}

// filedLine names the tasks the run's review filed, or nothing when it filed
// none.
func (o Outcome) filedLine() string {
	if len(o.Filed) == 0 {
		return ""
	}
	named := make([]string, 0, len(o.Filed))
	for _, f := range o.Filed {
		named = append(named, fmt.Sprintf("#%d (%s)", f.Number, f.ID))
	}
	return "  review filed: " + strings.Join(named, ", ") + "\n"
}

// signInLine names the fix for a sign-in problem when the agent can log in,
// or nothing. smith does not tell whether the failure is one.
func (b Broken) signInLine() string {
	adapter, err := agent.Lookup(b.Agent)
	if err != nil {
		return ""
	}
	if _, ok := adapter.(agent.Login); !ok {
		return ""
	}
	command := fmt.Sprintf("smith machine auth <box> %s", b.Agent)
	if b.Box != "" {
		command = hint.Invocation{Box: b.Box}.Command("machine auth", b.Agent)
	}
	return fmt.Sprintf("  if this is a sign-in problem, `%s` fixes it\n", command)
}

// cause says how the agent failed on the task the run stopped on, with its
// last error.
func (b Broken) cause() string {
	what := fmt.Sprintf("#%d", b.Task.Number)
	if b.Review {
		what = fmt.Sprintf("the review of #%d", b.Task.Number)
	}
	if errors.Is(b.Failure, ErrNotStarted) {
		return fmt.Sprintf("the agent could not be started on %s (%v)", what, b.Failure)
	}
	return fmt.Sprintf("the agent failed on every attempt at %s (%v)", what, b.Failure)
}

// WorkBranchReport renders the line naming the work branch a run's closed
// tasks land on.
func WorkBranchReport(branch string) string {
	return fmt.Sprintf("work branch: %s\n", branch)
}

// Name names execution in a report as what it is: "task #80" for a task
// named on its own, "spec #42" otherwise.
func Name(execution tracker.Execution) string {
	number, _ := execution.Issue()
	if execution.Single {
		return fmt.Sprintf("task #%d", number)
	}
	return fmt.Sprintf("spec #%d", number)
}

// Kinds renders one line for each kind of task that remains, leaving out the
// kinds it has none of, and the closed tasks unless withClosed is set.
// Skipped tasks are named with the attempts limits allowed them.
func Kinds(remaining Remaining, limits Limits, withClosed bool) string {
	var closed []tracker.Task
	if withClosed {
		closed = remaining.Closed
	}
	var b strings.Builder
	for _, kind := range []struct {
		name  string
		tasks []tracker.Task
	}{
		{"available", remaining.Available},
		{fmt.Sprintf("skipped after %d attempts", limits.MaxAttempts), remaining.Skipped},
		{"blocked", remaining.Blocked},
		{"waiting on a human", remaining.Human},
		{"not ready for an agent or a human", remaining.Unready},
		{"closed", closed},
	} {
		if len(kind.tasks) > 0 {
			fmt.Fprintf(&b, "  %s: %s\n", kind.name, taskList(kind.tasks))
		}
	}
	return b.String()
}

// taskList renders tasks as "#43, #44", naming after each task its open
// blockers and the presets its preset: labels choose, as in
// "#44 (by #43; preset codex)".
func taskList(tasks []tracker.Task) string {
	refs := make([]string, 0, len(tasks))
	for _, task := range tasks {
		ref := fmt.Sprintf("#%d", task.Number)
		var notes []string
		var open []string
		for _, b := range task.Blockers {
			if b.Open {
				open = append(open, tracker.Ref{Repo: b.Repo, Number: b.Number}.String())
			}
		}
		if len(open) > 0 {
			notes = append(notes, "by "+strings.Join(open, ", "))
		}
		switch len(task.Presets) {
		case 0:
		case 1:
			notes = append(notes, "preset "+task.Presets[0])
		default:
			notes = append(notes, "presets "+strings.Join(task.Presets, ", "))
		}
		if len(notes) > 0 {
			ref += " (" + strings.Join(notes, "; ") + ")"
		}
		refs = append(refs, ref)
	}
	return strings.Join(refs, ", ")
}

// conclude hands how the run of execution ended, with outcome or the error
// failed, to the Recorder when there is one and posts its stop report on the
// execution's issue, on a context detached from ctx so an interrupted run
// still reports, warning when either fails.
func (l Loop) conclude(ctx context.Context, execution tracker.Execution, outcome Outcome, failed error) error {
	ending, report := l.stopReport(ctx, Name(execution), outcome, failed)
	report += outcome.stackLine()
	report += WorkBranchReport(l.Bench.WorkBranch())
	if l.Recorder != nil {
		if err := l.warnIf(l.Recorder.Record(ending, report), "could not record how the run ended"); err != nil {
			return err
		}
	}
	number, _ := execution.Issue()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), detachedStopTimeout)
	defer cancel()
	return l.warnIf(l.Tracker.Comment(ctx, number, stopComment(execution, ending, report)), "could not post the stop report on #%d", number)
}

// Abort concludes a run of issue that failed with failed before it could
// start working: it records the run as Failed with the Recorder when there is
// one and, when there is a Tracker, posts the stop report on issue, on a
// context detached from ctx, warning when either fails.
func (l Loop) Abort(ctx context.Context, issue int, failed error) error {
	name := fmt.Sprintf("#%d", issue)
	report := fmt.Sprintf("%s failed: %v\n", name, failed)
	if l.Recorder != nil {
		if err := l.warnIf(l.Recorder.Record(Failed, report), "could not record how the run ended"); err != nil {
			return err
		}
	}
	if l.Tracker == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), detachedStopTimeout)
	defer cancel()
	body := fmt.Sprintf("smith stopped its run of %s: **%s**.\n\n%s", name, Failed, fenced(report))
	return l.warnIf(l.Tracker.Comment(ctx, issue, body), "could not post the stop report on #%d", issue)
}

// stopReport returns the outcome and the report of the run of the execution
// called name that ended with outcome, or with the error failed: stopped
// when ctx, the run's, was cancelled, and failed otherwise.
func (l Loop) stopReport(ctx context.Context, name string, outcome Outcome, failed error) (Ending, string) {
	switch {
	case failed == nil:
		return outcome.Ending(), outcome.Report(name, l.Limits)
	case ctx.Err() != nil:
		return Stopped, name + " stopped: interrupted\n"
	default:
		report := fmt.Sprintf("%s failed: %v\n", name, failed)
		var up upError
		if errors.As(failed, &up) {
			report += up.output
		}
		return Failed, report
	}
}

// stopComment renders the comment that posts report, of a run of execution
// that stopped with ending, on its issue.
func stopComment(execution tracker.Execution, ending Ending, report string) string {
	kind := "spec"
	if execution.Single {
		kind = "task"
	}
	return fmt.Sprintf("smith stopped its run of this %s: **%s**.\n\n%s", kind, ending, fenced(report))
}

// fenced wraps report, which ends in a newline, in a text code fence longer
// than any run of backticks in it, so its own lines cannot close the fence.
func fenced(report string) string {
	longest, run := 0, 0
	for _, r := range report {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + "text\n" + report + fence + "\n"
}

// reportOutput renders b, a buffer limited to ReportTailLimit, from a full
// line (or from its partial one when no full line fits: a partial line beats
// no output), with a line saying so when earlier output was cut, or "" when b
// is empty.
func reportOutput(b *tailbuf.Buffer) string {
	out := b.Lines()
	if len(out) == 0 {
		out = b.Bytes()
	}
	text := string(out)
	if text == "" {
		return ""
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if b.Dropped() {
		text = fmt.Sprintf("(earlier output was cut; showing the last %d KiB)\n", ReportTailLimit>>10) + text
	}
	return text
}

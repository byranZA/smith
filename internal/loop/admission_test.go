package loop_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/preset"
	"github.com/byranZA/smith/internal/repofile"
	"github.com/byranZA/smith/internal/tracker"
)

func TestResolvePersonalResolvesOnlyOperatorSettings(t *testing.T) {
	t.Parallel()
	personal := loopfile.File{
		Presets: map[string]loopfile.Preset{"workhorse": {Agent: "claude"}},
		Roles:   map[string]string{"work": "workhorse"},
		Limits:  loopfile.Limits{AgentRuns: 7, TaskAttempts: 4},
	}
	cap := 0
	flags := loop.Flags{MaxIterations: &cap, NoReview: true, Stack: true}
	got, choice, err := loop.ResolvePersonal(flags, personal)
	work := preset.Resolved{
		Name: "workhorse", Origin: config.FromLoopFile, Agent: config.Value{Value: "claude", Origin: config.FromLoopFile},
		Model:  config.Value{Origin: config.FromLoopFile},
		Effort: config.Value{Origin: config.FromLoopFile},
	}
	want := loop.Settings{
		Preset: work, NoReview: true,
		Cap:         config.Value{Value: "none", Origin: "--max-iterations"},
		MaxAttempts: 4, Attempts: config.Value{Value: "4", Origin: config.FromLoopFile},
	}
	if err != nil || got != want || choice.Work() != work {
		t.Errorf("ResolvePersonal(%+v, %+v) = %+v, work %+v, %v, want %+v, work %+v, nil", flags, personal, got, choice.Work(), err, want, work)
	}
}

func TestResolvePersonalRefusesAnInvalidPresetOverride(t *testing.T) {
	t.Parallel()
	flags := loop.Flags{Preset: preset.Flags{Preset: "work", Agent: "claude"}}
	_, _, err := loop.ResolvePersonal(flags, loopfile.File{})
	if !errors.Is(err, preset.ErrPresetWithAgent) {
		t.Errorf("ResolvePersonal(%+v, empty) error = %v, want %v", flags, err, preset.ErrPresetWithAgent)
	}
}

func TestWithRepoCompletesPersonalSettingsWithTheSelectedRepo(t *testing.T) {
	t.Parallel()
	personal := loop.Settings{NoReview: true, MaxAttempts: 4, Attempts: config.Value{Value: "4", Origin: config.FromLoopFile}}
	on, off := true, false
	flags := loop.Flags{Push: &on, Stack: true}
	file := repofile.File{Push: &off, Labels: repofile.Labels{Agent: "queued", Spec: "plan"}, Stack: repofile.Stack{Up: "start", Down: "stop"}}
	got, err := personal.WithRepo(flags, file)
	want := loop.Settings{
		NoReview: true, MaxAttempts: 4, Attempts: config.Value{Value: "4", Origin: config.FromLoopFile},
		Push:          config.Value{Value: "on", Origin: config.FromFlag},
		AgentLabel:    config.Value{Value: "queued", Origin: config.FromRepoFile},
		HumanLabel:    config.Value{Value: "ready-for-human", Origin: config.FromDefault},
		SpecLabel:     config.Value{Value: "plan", Origin: config.FromRepoFile},
		StackDeclared: true, StackRuns: true,
		Stack: config.Value{Value: "on", Origin: config.FromRepoFile},
	}
	if err != nil || got != want {
		t.Errorf("WithRepo(%+v, %+v) = %+v, %v, want %+v, nil", flags, file, got, err, want)
	}
}

func TestWithRepoRefusesASelectedLabelCollidingWithADefault(t *testing.T) {
	t.Parallel()
	file := repofile.File{Labels: repofile.Labels{Agent: "ready-for-human"}}
	_, err := (loop.Settings{}).WithRepo(loop.Flags{}, file)
	want := `labels.agent (repo file) is "ready-for-human", the name labels.human (built-in default) has: each label needs a name of its own`
	if err == nil || err.Error() != want {
		t.Errorf("WithRepo(%+v) error = %v, want %q", file, err, want)
	}
}

func TestWithRepoDistinguishesAStackDeclarationFromPermissionToRunIt(t *testing.T) {
	t.Parallel()
	declared := repofile.File{Stack: repofile.Stack{Up: "start", Down: "stop"}}
	tests := []struct {
		name           string
		flags          loop.Flags
		file           repofile.File
		declared, runs bool
	}{
		{"declared but disabled", loop.Flags{}, declared, true, false},
		{"enabled but absent", loop.Flags{Stack: true}, repofile.File{}, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := (loop.Settings{}).WithRepo(tt.flags, tt.file)
			if err != nil || got.StackDeclared != tt.declared || got.StackRuns != tt.runs || got.Stack != (config.Value{}) {
				t.Errorf("WithRepo(%+v, %+v) = %+v, %v, want declared %t, runs %t, empty Stack, nil", tt.flags, tt.file, got, err, tt.declared, tt.runs)
			}
		})
	}
}

func TestRunAdmittedStartsWithPreflightThenRefreshesTheSpec(t *testing.T) {
	t.Parallel()
	admitted := tracker.Execution{Number: 42, Title: "spec", Tasks: []tracker.Task{agentTask(43)}}
	b := &board{tasks: []tracker.Task{humanTask(43), agentTask(44)}}
	got, err := loopOn(t, b, b).RunAdmitted(t.Context(), admitted)
	want := []string{"43", "44"}
	if err != nil || !got.Complete() || !slices.Equal(b.handed(), want) {
		t.Errorf("RunAdmitted(#42) = %+v, %v, handed %v, want complete run handing %v", got, err, b.handed(), want)
	}
}

func TestRunAdmittedInteractivePairsOnlyOnTheAdmittedChild(t *testing.T) {
	t.Parallel()
	admitted := tracker.Execution{Number: 42, Title: "spec", Single: true, Tasks: []tracker.Task{agentTask(43)}}
	b := &board{parent: 42, tasks: []tracker.Task{agentTask(43)}, siblings: []tracker.Task{agentTask(44)}}
	got, err := loopOn(t, b, b).RunAdmittedInteractive(t.Context(), admitted)
	if err != nil || !got.Closed() || !slices.Equal(b.handed(), []string{"43"}) || !b.launched[0].Attached {
		t.Errorf("RunAdmittedInteractive(child #43) = %+v, %v, launched %+v, want #43 alone attached and closed", got, err, b.launched)
	}
}

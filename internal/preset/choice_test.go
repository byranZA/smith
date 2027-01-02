package preset_test

import (
	"errors"
	"testing"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/preset"
	"github.com/byranZA/smith/internal/tracker"
)

var loopFile = loopfile.File{
	Presets: map[string]loopfile.Preset{
		"opus":  {Agent: "claude", Model: "opus", Effort: "medium"},
		"codex": {Agent: "codex", Model: "gpt-6.1-sol", Effort: "high"},
	},
	Roles: map[string]string{"work": "opus"},
}

func fromFile(value string) config.Value {
	return config.Value{Value: value, Origin: config.FromLoopFile}
}

func fromFlag(value string) config.Value {
	return config.Value{Value: value, Origin: config.FromFlag}
}

func fromLabel(value string) config.Value {
	return config.Value{Value: value, Origin: config.FromTaskLabel}
}

func TestChooseResolvesTheWorkPreset(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		file  loopfile.File
		flags preset.Flags
		want  preset.Resolved
	}{
		{
			name: "the work role's preset in the loop file",
			file: loopFile,
			want: preset.Resolved{Name: "opus", Origin: config.FromLoopFile, Agent: fromFile("claude"), Model: fromFile("opus"), Effort: fromFile("medium")},
		},
		{
			name: "no loop file leaves work unset",
			want: preset.Resolved{},
		},
		{
			name: "presets without a work role leave work unset",
			file: loopfile.File{Presets: loopFile.Presets},
			want: preset.Resolved{},
		},
		{
			name: "a preset need not set a model or effort",
			file: loopfile.File{Presets: map[string]loopfile.Preset{"plain": {Agent: "codex"}}, Roles: map[string]string{"work": "plain"}},
			want: preset.Resolved{Name: "plain", Origin: config.FromLoopFile, Agent: fromFile("codex"), Model: fromFile(""), Effort: fromFile("")},
		},
		{
			name:  "the agent flag builds a one-off preset without the loop file's model",
			file:  loopFile,
			flags: preset.Flags{Agent: "codex"},
			want:  preset.Resolved{Origin: config.FromFlag, Agent: fromFlag("codex"), Model: fromFlag(""), Effort: fromFlag("")},
		},
		{
			name:  "the agent and model flags build a one-off preset together",
			file:  loopFile,
			flags: preset.Flags{Agent: "pi", Model: "sonnet"},
			want:  preset.Resolved{Origin: config.FromFlag, Agent: fromFlag("pi"), Model: fromFlag("sonnet"), Effort: fromFlag("")},
		},
		{
			name:  "the model flag alone keeps the work preset's agent",
			file:  loopFile,
			flags: preset.Flags{Model: "sonnet"},
			want:  preset.Resolved{Name: "opus", Origin: config.FromLoopFile, Agent: fromFile("claude"), Model: fromFlag("sonnet"), Effort: fromFile("medium")},
		},
		{
			name:  "the model flag alone leaves the agent unset",
			flags: preset.Flags{Model: "sonnet"},
			want:  preset.Resolved{Model: fromFlag("sonnet")},
		},
		{
			name:  "the effort flag changes only the work preset's effort",
			file:  loopFile,
			flags: preset.Flags{Effort: "low"},
			want:  preset.Resolved{Name: "opus", Origin: config.FromLoopFile, Agent: fromFile("claude"), Model: fromFile("opus"), Effort: fromFlag("low")},
		},
		{
			name:  "the preset flag picks one of the loop file's presets",
			file:  loopFile,
			flags: preset.Flags{Preset: "codex"},
			want:  preset.Resolved{Name: "codex", Origin: config.FromFlag, Agent: fromFlag("codex"), Model: fromFlag("gpt-6.1-sol"), Effort: fromFlag("high")},
		},
		{
			name:  "the effort flag applies over a pinned preset",
			file:  loopFile,
			flags: preset.Flags{Preset: "codex", Effort: "low"},
			want:  preset.Resolved{Name: "codex", Origin: config.FromFlag, Agent: fromFlag("codex"), Model: fromFlag("gpt-6.1-sol"), Effort: fromFlag("low")},
		},
		{
			name:  "the effort flag applies over a one-off preset",
			file:  loopFile,
			flags: preset.Flags{Agent: "codex", Effort: "low"},
			want:  preset.Resolved{Origin: config.FromFlag, Agent: fromFlag("codex"), Model: fromFlag(""), Effort: fromFlag("low")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			choice, err := preset.Choose(tt.file, tt.flags)
			if err != nil {
				t.Fatalf("Choose(%+v, %+v) error = %v", tt.file, tt.flags, err)
			}

			if got := choice.Work(); got != tt.want {
				t.Errorf("Choose(%+v, %+v).Work() = %+v, want %+v", tt.file, tt.flags, got, tt.want)
			}
		})
	}
}

func TestResolvedOptionsAreItsModelAndEffort(t *testing.T) {
	t.Parallel()
	r := preset.Resolved{Agent: fromFile("claude"), Model: fromFile("opus"), Effort: fromFlag("low")}

	want := agent.Options{Model: "opus", Effort: agent.Low}
	if got := r.Options(); got != want {
		t.Errorf("%+v.Options() = %+v, want %+v", r, got, want)
	}
}

func TestChooseRefusesAnUnknownAgentFlag(t *testing.T) {
	t.Parallel()
	flags := preset.Flags{Agent: "cursor"}

	_, err := preset.Choose(loopFile, flags)

	var unknown *agent.UnknownError
	if !errors.As(err, &unknown) {
		t.Errorf("Choose(loop file, %+v) error = %v, want an *agent.UnknownError", flags, err)
	}
}

func TestChooseRefusesAnEffortFlagOffTheScale(t *testing.T) {
	t.Parallel()
	flags := preset.Flags{Effort: "maximum"}

	_, err := preset.Choose(loopFile, flags)

	var effort *agent.EffortError
	if !errors.As(err, &effort) {
		t.Errorf("Choose(loop file, %+v) error = %v, want an *agent.EffortError", flags, err)
	}
}

func TestUndefinedErrorNamesTheLoopFile(t *testing.T) {
	t.Parallel()
	err := &preset.UndefinedError{Name: "missing", By: "--preset"}
	const want = `--preset names preset "missing", which the loop file does not define`
	if got := err.Error(); got != want {
		t.Errorf("UndefinedError(%+v).Error() = %q, want %q", *err, got, want)
	}
}

func TestChooseRefusesAWorkRoleNamingAnUndefinedPreset(t *testing.T) {
	t.Parallel()
	file := loopfile.File{Presets: loopFile.Presets, Roles: map[string]string{"work": "missing"}}

	_, err := preset.Choose(file, preset.Flags{})

	var undefined *preset.UndefinedError
	if !errors.As(err, &undefined) || *undefined != (preset.UndefinedError{Name: "missing", By: "role work"}) {
		t.Errorf("Choose(%+v, no flags) error = %v, want the role work naming undefined preset missing", file, err)
	}
}

func TestChooseRefusesAPresetFlagNamingAnUndefinedPreset(t *testing.T) {
	t.Parallel()
	flags := preset.Flags{Preset: "missing"}

	_, err := preset.Choose(loopFile, flags)

	var undefined *preset.UndefinedError
	if !errors.As(err, &undefined) || *undefined != (preset.UndefinedError{Name: "missing", By: "--preset"}) {
		t.Errorf("Choose(loop file, %+v) error = %v, want --preset naming undefined preset missing", flags, err)
	}
}

func TestChooseRefusesThePresetFlagWithTheAgentOrModelFlag(t *testing.T) {
	t.Parallel()
	for _, flags := range []preset.Flags{
		{Preset: "codex", Agent: "claude"},
		{Preset: "codex", Model: "sonnet"},
	} {
		_, err := preset.Choose(loopFile, flags)

		if !errors.Is(err, preset.ErrPresetWithAgent) {
			t.Errorf("Choose(loop file, %+v) error = %v, want %v", flags, err, preset.ErrPresetWithAgent)
		}
	}
}

func TestChoiceTaskResolvesATasksPreset(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		flags   preset.Flags
		presets []string
		want    preset.Resolved
	}{
		{
			name: "an unlabelled task runs on the work preset",
			want: preset.Resolved{Name: "opus", Origin: config.FromLoopFile, Agent: fromFile("claude"), Model: fromFile("opus"), Effort: fromFile("medium")},
		},
		{
			name:    "a labelled task runs on its own preset",
			presets: []string{"codex"},
			want:    preset.Resolved{Name: "codex", Origin: config.FromTaskLabel, Agent: fromLabel("codex"), Model: fromLabel("gpt-6.1-sol"), Effort: fromLabel("high")},
		},
		{
			name:    "the effort flag alone keeps the task's preset",
			flags:   preset.Flags{Effort: "low"},
			presets: []string{"codex"},
			want:    preset.Resolved{Name: "codex", Origin: config.FromTaskLabel, Agent: fromLabel("codex"), Model: fromLabel("gpt-6.1-sol"), Effort: fromFlag("low")},
		},
		{
			name:    "the preset flag pins the task over its label",
			flags:   preset.Flags{Preset: "opus"},
			presets: []string{"codex"},
			want:    preset.Resolved{Name: "opus", Origin: config.FromFlag, Agent: fromFlag("claude"), Model: fromFlag("opus"), Effort: fromFlag("medium")},
		},
		{
			name:    "the agent flag pins the task over its label",
			flags:   preset.Flags{Agent: "pi"},
			presets: []string{"codex"},
			want:    preset.Resolved{Origin: config.FromFlag, Agent: fromFlag("pi"), Model: fromFlag(""), Effort: fromFlag("")},
		},
		{
			name:    "the model flag pins the task to the work preset over its label",
			flags:   preset.Flags{Model: "sonnet"},
			presets: []string{"codex"},
			want:    preset.Resolved{Name: "opus", Origin: config.FromLoopFile, Agent: fromFile("claude"), Model: fromFlag("sonnet"), Effort: fromFile("medium")},
		},
		{
			name:    "a pinned run ignores a label the loop file does not define",
			flags:   preset.Flags{Preset: "codex"},
			presets: []string{"missing", "opus"},
			want:    preset.Resolved{Name: "codex", Origin: config.FromFlag, Agent: fromFlag("codex"), Model: fromFlag("gpt-6.1-sol"), Effort: fromFlag("high")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			choice, err := preset.Choose(loopFile, tt.flags)
			if err != nil {
				t.Fatalf("Choose(loop file, %+v) error = %v", tt.flags, err)
			}
			task := tracker.Task{Number: 2, Open: true, Presets: tt.presets}

			got, err := choice.Task(task)
			if err != nil {
				t.Fatalf("Choose(loop file, %+v).Task(%+v) error = %v", tt.flags, task, err)
			}
			if got != tt.want {
				t.Errorf("Choose(loop file, %+v).Task(%+v) = %+v, want %+v", tt.flags, task, got, tt.want)
			}
		})
	}
}

func TestChoiceTaskRefusesALabelNamingAnUndefinedPreset(t *testing.T) {
	t.Parallel()
	choice, err := preset.Choose(loopFile, preset.Flags{})
	if err != nil {
		t.Fatalf("Choose(loop file, no flags) error = %v", err)
	}
	task := tracker.Task{Number: 3, Open: true, Presets: []string{"missing"}}

	_, err = choice.Task(task)

	var undefined *preset.UndefinedError
	if !errors.As(err, &undefined) || *undefined != (preset.UndefinedError{Name: "missing", By: "#3's label preset:missing"}) {
		t.Errorf("Task(%+v) error = %v, want #3's label naming undefined preset missing", task, err)
	}
}

func TestChoiceTaskRefusesTwoPresetLabels(t *testing.T) {
	t.Parallel()
	choice, err := preset.Choose(loopFile, preset.Flags{})
	if err != nil {
		t.Fatalf("Choose(loop file, no flags) error = %v", err)
	}
	task := tracker.Task{Number: 3, Open: true, Presets: []string{"opus", "codex"}}

	_, err = choice.Task(task)

	const want = "#3 carries the labels preset:opus and preset:codex: a task runs on one preset"
	if err == nil || err.Error() != want {
		t.Errorf("Task(%+v) error = %v, want %q", task, err, want)
	}
}

func TestChoiceCheckRefusesAnOpenTaskWhosePresetDoesNotResolve(t *testing.T) {
	t.Parallel()
	choice, err := preset.Choose(loopFile, preset.Flags{})
	if err != nil {
		t.Fatalf("Choose(loop file, no flags) error = %v", err)
	}
	execution := tracker.Execution{Number: 1, Tasks: []tracker.Task{
		{Number: 2, Open: true},
		{Number: 3, Open: true, Presets: []string{"missing"}},
	}}

	err = choice.Check(execution)

	var undefined *preset.UndefinedError
	if !errors.As(err, &undefined) || *undefined != (preset.UndefinedError{Name: "missing", By: "#3's label preset:missing"}) {
		t.Errorf("Check(%+v) error = %v, want #3's label naming undefined preset missing", execution, err)
	}
}

func TestChoiceCheckAllowsPendingTasksWithoutAnAgent(t *testing.T) {
	t.Parallel()
	choice, err := preset.Choose(loopfile.File{}, preset.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	execution := tracker.Execution{Number: 1, Tasks: []tracker.Task{
		{Number: 2, Open: true, For: tracker.Human},
		{Number: 3, Open: true, For: tracker.Nobody},
	}}
	if err := choice.Check(execution); err != nil {
		t.Errorf("Check(%+v) error = %v, want none", execution, err)
	}
}

func TestChoiceCheckIgnoresPinnedLabelsOnPendingTasksWithoutAWorkRole(t *testing.T) {
	t.Parallel()
	file := loopfile.File{Presets: loopFile.Presets}
	flags := preset.Flags{Model: "sonnet"}
	choice, err := preset.Choose(file, flags)
	if err != nil {
		t.Fatalf("Choose(%+v, %+v) error = %v", file, flags, err)
	}
	tests := []struct {
		name   string
		forWho tracker.Audience
	}{
		{"human", tracker.Human},
		{"unassigned", tracker.Nobody},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			execution := tracker.Execution{Number: 1, Tasks: []tracker.Task{
				{Number: 2, Open: true, For: tt.forWho, Presets: []string{"opus"}},
			}}
			if err := choice.Check(execution); err != nil {
				t.Errorf("Check(%+v) with --model and no work role error = %v, want none", execution, err)
			}
		})
	}
}

func TestChoiceCheckPassesOverAClosedTasksLabel(t *testing.T) {
	t.Parallel()
	choice, err := preset.Choose(loopFile, preset.Flags{})
	if err != nil {
		t.Fatalf("Choose(loop file, no flags) error = %v", err)
	}
	execution := tracker.Execution{Number: 1, Tasks: []tracker.Task{
		{Number: 2, Presets: []string{"missing"}},
		{Number: 3, Open: true, Presets: []string{"codex"}},
	}}

	if err := choice.Check(execution); err != nil {
		t.Errorf("Check(%+v) error = %v, want none", execution, err)
	}
}

func TestChoiceCheckOfAPinnedRunPassesOverEveryLabel(t *testing.T) {
	t.Parallel()
	flags := preset.Flags{Agent: "codex"}
	choice, err := preset.Choose(loopFile, flags)
	if err != nil {
		t.Fatalf("Choose(loop file, %+v) error = %v", flags, err)
	}
	execution := tracker.Execution{Number: 1, Tasks: []tracker.Task{
		{Number: 2, Open: true, Presets: []string{"missing"}},
		{Number: 3, Open: true, Presets: []string{"opus", "codex"}},
	}}

	if err := choice.Check(execution); err != nil {
		t.Errorf("Check(%+v) error = %v, want none", execution, err)
	}
}

func TestReviewIsTheReviewRolesPresetAndUnsetWithoutOne(t *testing.T) {
	t.Parallel()
	file := loopFile
	file.Roles = map[string]string{"work": "opus", "review": "codex"}

	with, err := preset.Choose(file, preset.Flags{})
	if err != nil {
		t.Fatalf("Choose() error = %v", err)
	}
	without, err := preset.Choose(loopFile, preset.Flags{})
	if err != nil {
		t.Fatalf("Choose() error = %v", err)
	}

	got, ok := with.Review()
	if !ok || got.Name != "codex" || got.Agent != fromFile("codex") {
		t.Errorf("Review() with roles.review codex = %+v, %v; want preset codex from the loop file", got, ok)
	}
	if _, ok := without.Review(); ok {
		t.Error("Review() with no review role = set, want unset")
	}
}

func TestReviewFollowsThePinningFlagsAndTakesOnlyTheEffortFlagOverItsOwnPreset(t *testing.T) {
	t.Parallel()
	file := loopFile
	file.Roles = map[string]string{"work": "opus", "review": "codex"}
	tests := []struct {
		name  string
		flags preset.Flags
		want  preset.Resolved
	}{
		{"no flags: the review role's preset", preset.Flags{}, preset.Resolved{Name: "codex", Origin: config.FromLoopFile, Agent: fromFile("codex"), Model: fromFile("gpt-6.1-sol"), Effort: fromFile("high")}},
		{"--preset pins the review", preset.Flags{Preset: "opus"}, preset.Resolved{Name: "opus", Origin: config.FromFlag, Agent: fromFlag("claude"), Model: fromFlag("opus"), Effort: fromFlag("medium")}},
		{"--agent pins the review", preset.Flags{Agent: "claude", Model: "sonnet"}, preset.Resolved{Origin: config.FromFlag, Agent: fromFlag("claude"), Model: fromFlag("sonnet"), Effort: fromFlag("")}},
		{"--agent agy uses its own defaults for review", preset.Flags{Agent: "agy"}, preset.Resolved{Origin: config.FromFlag, Agent: fromFlag("agy"), Model: fromFlag(""), Effort: fromFlag("")}},
		{"--model alone keeps the review's agent and effort under that model", preset.Flags{Model: "sonnet"}, preset.Resolved{Name: "codex", Origin: config.FromLoopFile, Agent: fromFile("codex"), Model: fromFlag("sonnet"), Effort: fromFile("high")}},
		{"--model with --effort overrides the review's effort", preset.Flags{Model: "sonnet", Effort: "low"}, preset.Resolved{Name: "codex", Origin: config.FromLoopFile, Agent: fromFile("codex"), Model: fromFlag("sonnet"), Effort: fromFlag("low")}},
		{"--effort alone keeps the review preset", preset.Flags{Effort: "low"}, preset.Resolved{Name: "codex", Origin: config.FromLoopFile, Agent: fromFile("codex"), Model: fromFile("gpt-6.1-sol"), Effort: fromFlag("low")}},
		{"--preset with --effort pins and sets the effort", preset.Flags{Preset: "opus", Effort: "low"}, preset.Resolved{Name: "opus", Origin: config.FromFlag, Agent: fromFlag("claude"), Model: fromFlag("opus"), Effort: fromFlag("low")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			choice, err := preset.Choose(file, tt.flags)
			if err != nil {
				t.Fatalf("Choose(%+v) error = %v", tt.flags, err)
			}
			got, ok := choice.Review()
			if !ok || got != tt.want {
				t.Errorf("Review() = %+v, %v; want %+v", got, ok, tt.want)
			}
		})
	}
}

func TestReviewStaysOffWhenFlagsPinTheRunButTheLoopFileSetsNoReviewRole(t *testing.T) {
	t.Parallel()
	choice, err := preset.Choose(loopFile, preset.Flags{Preset: "codex"})
	if err != nil {
		t.Fatalf("Choose() error = %v", err)
	}
	if _, ok := choice.Review(); ok {
		t.Error("Review() = set, want unset: flags do not turn the review on")
	}
}

func TestATaskLabelNeverChoosesTheReviewPreset(t *testing.T) {
	t.Parallel()
	file := loopFile
	file.Roles = map[string]string{"work": "opus", "review": "opus"}
	choice, err := preset.Choose(file, preset.Flags{})
	if err != nil {
		t.Fatalf("Choose() error = %v", err)
	}
	if _, err := choice.Task(tracker.Task{Number: 2, Presets: []string{"codex"}}); err != nil {
		t.Fatalf("Task() error = %v", err)
	}
	if got, _ := choice.Review(); got.Name != "opus" {
		t.Errorf("Review() preset = %q, want opus whatever the task's label", got.Name)
	}
}

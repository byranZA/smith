package loopfile_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/loopfile"
)

func TestParseReadsPersonalSettings(t *testing.T) {
	t.Parallel()
	data := []byte("presets: {hard: {agent: codex, model: example, effort: high}}\nroles: {work: hard}\nlimits: {agent_runs: 5, task_attempts: 1}\n")
	want := loopfile.File{
		Presets: map[string]loopfile.Preset{"hard": {Agent: "codex", Model: "example", Effort: "high"}},
		Roles:   map[string]string{"work": "hard"},
		Limits:  loopfile.Limits{AgentRuns: 5, TaskAttempts: 1},
	}
	got, err := loopfile.Parse(data)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse(%q) = %+v, %v, want %+v, nil", data, got, err, want)
	}
}

func TestLoadReadsLoopFileFromConfigHome(t *testing.T) {
	t.Parallel()
	home := config.NewHome(t.TempDir())
	path := filepath.Join(home.Path(), "loop.yaml")
	if err := os.WriteFile(path, []byte("limits: {agent_runs: 3}"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loopfile.Load(home)
	want := loopfile.File{Limits: loopfile.Limits{AgentRuns: 3}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Load(%q) = %+v, %v, want %+v, nil", home.Path(), got, err, want)
	}
}

func TestStarterLeavesWorkAndReviewUnset(t *testing.T) {
	t.Parallel()
	data, err := loopfile.Starter(loopfile.Preset{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := loopfile.Parse(data)
	if err != nil || !reflect.DeepEqual(got, loopfile.File{}) {
		t.Errorf("Parse(%q) = %+v, %v, want empty loop file", data, got, err)
	}
	for _, line := range []string{"# presets:", "# roles:", "#   work:", "#   review:", "# limits:"} {
		if !strings.Contains(string(data), line) {
			t.Errorf("Starter() = %q, want %q", data, line)
		}
	}
}

func TestStarterAssignsOnlyWork(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, model, effort string }{
		{"defaults", "", ""},
		{"explicit", "example", "high"},
		{"yaml text", "one: # two\nroles: {review: codex}", "low"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			data, err := loopfile.Starter(loopfile.Preset{Agent: "codex", Model: tt.model, Effort: tt.effort})
			if err != nil {
				t.Fatal(err)
			}
			want := loopfile.File{
				Presets: map[string]loopfile.Preset{"codex": {Agent: "codex", Model: tt.model, Effort: tt.effort}},
				Roles:   map[string]string{"work": "codex"},
			}
			got, err := loopfile.Parse(data)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("Parse(%q) = %+v, %v, want %+v, nil", data, got, err, want)
			}
		})
	}
}

func TestStarterRequiresAgentForModelOrEffort(t *testing.T) {
	t.Parallel()
	for _, worker := range []loopfile.Preset{{Model: "example"}, {Effort: "high"}} {
		if _, err := loopfile.Starter(worker); err == nil || !strings.Contains(err.Error(), "--agent") {
			t.Errorf("Starter(%+v) error = %v, want --agent guidance", worker, err)
		}
	}
}

func TestParseReportsInvalidLoopSettings(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, data, want string }{
		{"repo key", "push: false", "push"},
		{"preset key", "presets: {main: {agent: codex, typo: x}}", "typo"},
		{"name", "presets: {Bad: {agent: codex}}", "presets.Bad"},
		{"missing agent", "presets: {main: {model: example}}", "needs an agent"},
		{"unknown agent", "presets: {main: {agent: unknown}}", "unknown"},
		{"effort", "presets: {main: {agent: codex, effort: max}}", "unknown effort"},
		{"dangling role", "roles: {work: missing}", "missing"},
		{"unknown role", "roles: {audit: missing}", "audit"},
		{"limit", "limits: {agent_runs: -1}", "agent_runs"},
		{"fractional limit", "limits: {task_attempts: 1.5}", "task_attempts"},
		{"unknown limit", "limits: {days: 1}", "days"},
		{"duplicate", "roles: {}\nroles: {}", "roles"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := loopfile.Parse([]byte(tt.data))
			var invalid *blueprint.ValidationError
			if !errors.As(err, &invalid) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Parse(%q) error = %v, want validation error mentioning %q", tt.data, err, tt.want)
			}
		})
	}
}

func TestParseRefusesAnInvalidPresetMergedIntoThePresets(t *testing.T) {
	t.Parallel()
	data := "presets:\n  <<: {fast: {agent: cursor}}\n  opus: {agent: claude}\nroles:\n  work: opus\n"

	_, err := loopfile.Parse([]byte(data))

	var verr *blueprint.ValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("Parse(%q) error = %v, want a *blueprint.ValidationError", data, err)
	}
	want := []blueprint.Finding{{Line: 2, Path: "presets.fast.agent", Message: `unknown agent "cursor": known agents are agy, claude, codex, pi`}}
	if !reflect.DeepEqual(verr.Findings, want) {
		t.Errorf("Parse(%q) findings = %+v, want %+v", data, verr.Findings, want)
	}
}

func TestParseLoadsPresetsAndRolesSetThroughMerges(t *testing.T) {
	t.Parallel()
	data := "<<:\n  - presets: &shared\n      opus: {agent: claude, model: opus}\n      plain: {agent: cursor}\n    roles: {work: plain}\n" +
		"  - roles: {work: missing}\n" +
		"presets:\n  <<: *shared\n  plain: {agent: codex}\n" +
		"roles:\n  <<: [{work: opus}, {work: missing}]\n"

	got, err := loopfile.Parse([]byte(data))
	if err != nil {
		t.Fatalf("Parse(%q) error = %v", data, err)
	}

	wantPresets := map[string]loopfile.Preset{
		"opus":  {Agent: "claude", Model: "opus"},
		"plain": {Agent: "codex"},
	}
	if !reflect.DeepEqual(got.Presets, wantPresets) {
		t.Errorf("Parse(%q) presets = %+v, want %+v", data, got.Presets, wantPresets)
	}
	if want := map[string]string{"work": "opus"}; !reflect.DeepEqual(got.Roles, want) {
		t.Errorf("Parse(%q) roles = %+v, want %+v", data, got.Roles, want)
	}
}

func TestParseRefusesAnInvalidLimitsBlockNamingItsKey(t *testing.T) {
	t.Parallel()
	const whole = "agent_runs must be a whole number of at least 1"
	cases := map[string]struct {
		data string
		want blueprint.Finding
	}{
		"zero":          {"roles: {}\nlimits:\n  agent_runs: 0\n", blueprint.Finding{Line: 3, Path: "limits.agent_runs", Message: whole}},
		"negative":      {"roles: {}\nlimits:\n  agent_runs: -3\n", blueprint.Finding{Line: 3, Path: "limits.agent_runs", Message: whole}},
		"fraction":      {"roles: {}\nlimits:\n  agent_runs: 2.5\n", blueprint.Finding{Line: 3, Path: "limits.agent_runs", Message: whole}},
		"text":          {"roles: {}\nlimits:\n  agent_runs: many\n", blueprint.Finding{Line: 3, Path: "limits.agent_runs", Message: whole}},
		"empty":         {"roles: {}\nlimits:\n  agent_runs:\n", blueprint.Finding{Line: 3, Path: "limits.agent_runs", Message: whole}},
		"unknown key":   {"roles: {}\nlimits:\n  agent_run: 3\n", blueprint.Finding{Line: 3, Path: "limits", Message: `unknown field "agent_run"`}},
		"not a mapping": {"roles: {}\nlimits: 3\n", blueprint.Finding{Line: 2, Path: "limits", Message: "limits is a mapping, such as agent_runs: 20"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := loopfile.Parse([]byte(tc.data))

			var verr *blueprint.ValidationError
			if !errors.As(err, &verr) {
				t.Fatalf("Parse(%q) error = %v, want a *blueprint.ValidationError", tc.data, err)
			}
			if want := []blueprint.Finding{tc.want}; !reflect.DeepEqual(verr.Findings, want) {
				t.Errorf("Parse(%q) findings = %+v, want %+v", tc.data, verr.Findings, want)
			}
		})
	}
}

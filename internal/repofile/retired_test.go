package repofile_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/repofile"
)

func TestParseDirectsRetiredSettingsToTheLoopFile(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"direct": "presets: {main: {agent: codex}}\nroles: {work: main}\nlimits: {task_attempts: 1}\n",
		"merged": "<<: {presets: invalid}\nroles: null\nlimits: []\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := repofile.Parse([]byte(data))
			var verr *blueprint.ValidationError
			if !errors.As(err, &verr) {
				t.Fatalf("Parse(%q) error = %v, want migration guidance", data, err)
			}
			want := []blueprint.Finding{
				{Line: 1, Path: "presets", Message: "move presets to your loop file ~/.smith/loop.yaml"},
				{Line: 2, Path: "roles", Message: "move roles to your loop file ~/.smith/loop.yaml"},
				{Line: 3, Path: "limits", Message: "move limits to your loop file ~/.smith/loop.yaml"},
			}
			if !reflect.DeepEqual(verr.Findings, want) {
				t.Errorf("Parse(%q) findings = %+v, want %+v", data, verr.Findings, want)
			}
		})
	}
}

func TestParseRefusesAFlatAgentKeyNamingItsLineAndThePresetsShape(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"agent", "model", "effort"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			data := "push: false\n" + key + ": high\n"

			_, err := repofile.Parse([]byte(data))

			var verr *blueprint.ValidationError
			if !errors.As(err, &verr) {
				t.Fatalf("Parse(%q) error = %v, want a *blueprint.ValidationError", data, err)
			}
			want := []blueprint.Finding{{
				Line:    2,
				Path:    key,
				Message: key + " is set in a preset now, not at the top level: in ~/.smith/loop.yaml choose an agent for a named preset and select it with roles.work. Model and effort are optional. For example, use presets: {main: {agent: codex}} and roles: {work: main}",
			}}
			if !reflect.DeepEqual(verr.Findings, want) {
				t.Errorf("Parse(%q) findings = %+v, want %+v", data, verr.Findings, want)
			}
		})
	}
}

package loopfile

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/yamlmap"
)

// The loop file keys presets and roles are set under.
const (
	presetsKey = "presets"
	rolesKey   = "roles"
)

// WorkRole is the role that works a spec's tasks, attached or not.
const WorkRole = "work"

// ReviewRole is the role that reviews a spec's work branch once every task is
// closed. A loop file that does not set it is never reviewed.
const ReviewRole = "review"

// roles is every role smith defines.
var roles = []string{WorkRole, ReviewRole}

// presetName is the shape of a preset's name, which a task label carries.
var presetName = regexp.MustCompile(`^[a-z0-9-]+$`)

// presetFindings checks every preset the document defines, used or not: its
// name is lowercase letters, digits and hyphens, its agent is one smith has an
// adapter for, and its effort is on smith's scale. Each one that is not is
// reported with its line.
func presetFindings(top *yaml.Node) []blueprint.Finding {
	_, presets := yamlmap.Lookup(top, presetsKey)
	if presets == nil {
		return nil
	}
	var report []blueprint.Finding
	for _, e := range yamlmap.Entries(presets) {
		name, preset := e.Key, e.Value
		path := presetsKey + "." + name.Value
		if !presetName.MatchString(name.Value) {
			report = append(report, blueprint.Finding{Line: name.Line, Path: path, Message: fmt.Sprintf("preset name %q may hold only lowercase letters, digits and hyphens", name.Value)})
		}
		switch key, value := yamlmap.Lookup(preset, "agent"); {
		case key == nil || yamlmap.Empty(value):
			report = append(report, blueprint.Finding{Line: name.Line, Path: path, Message: "a preset needs an agent: one of " + strings.Join(agent.Known(), ", ")})
		default:
			if _, err := agent.Lookup(value.Value); err != nil {
				report = append(report, blueprint.Finding{Line: key.Line, Path: path + ".agent", Message: err.Error()})
			}
		}
		if key, value := yamlmap.Lookup(preset, "effort"); key != nil {
			if _, err := agent.ParseEffort(value.Value); err != nil {
				report = append(report, blueprint.Finding{Line: key.Line, Path: path + ".effort", Message: err.Error()})
			}
		}
	}
	return report
}

// roleFindings checks each role the document sets is one smith defines and
// names a preset in presets, reporting each one that is not with its line.
func roleFindings(top *yaml.Node, presets map[string]Preset) []blueprint.Finding {
	_, set := yamlmap.Lookup(top, rolesKey)
	if set == nil {
		return nil
	}
	var report []blueprint.Finding
	for _, e := range yamlmap.Entries(set) {
		role, value := e.Key, e.Value
		path := rolesKey + "." + role.Value
		if !slices.Contains(roles, role.Value) {
			report = append(report, blueprint.Finding{Line: role.Line, Path: path, Message: fmt.Sprintf("smith has no role %q: the roles are %s", role.Value, strings.Join(roles, ", "))})
			continue
		}
		if _, ok := presets[value.Value]; !ok {
			report = append(report, blueprint.Finding{Line: role.Line, Path: path, Message: fmt.Sprintf("role %s names preset %q, which %s does not define", role.Value, value.Value, presetsKey)})
		}
	}
	return report
}

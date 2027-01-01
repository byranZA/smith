package repofile

import (
	"go.yaml.in/yaml/v3"

	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/yamlmap"
)

// retiredFindings reports the migration path for each retired key.
func retiredFindings(top *yaml.Node) []blueprint.Finding {
	if top == nil {
		return nil
	}
	var report []blueprint.Finding
	for _, name := range []string{"presets", "roles", "limits"} {
		if key, _ := yamlmap.Lookup(top, name); key != nil {
			report = append(report, blueprint.Finding{
				Line:    key.Line,
				Path:    name,
				Message: "move " + name + " to your loop file ~/.smith/loop.yaml",
			})
		}
	}
	for _, name := range []string{"agent", "model", "effort"} {
		key, _ := yamlmap.Lookup(top, name)
		if key == nil {
			continue
		}
		report = append(report, blueprint.Finding{
			Line: key.Line,
			Path: name,
			Message: name + " is set in a preset now, not at the top level: in ~/.smith/loop.yaml choose an agent for a named preset and select it with roles.work." +
				" Model and effort are optional. For example, use presets: {main: {agent: codex}} and roles: {work: main}",
		})
	}
	return report
}

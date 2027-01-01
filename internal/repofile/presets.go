package repofile

import (
	"go.yaml.in/yaml/v3"

	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/yamlmap"
)

// flatKeys are the retired top-level keys a preset now holds.
var flatKeys = []string{"agent", "model", "effort"}

// flatFindings reports each retired flat agent, model and effort key the
// document sets, with its line and the presets shape that replaces it.
func flatFindings(top *yaml.Node) []blueprint.Finding {
	if top == nil {
		return nil
	}
	var report []blueprint.Finding
	for _, name := range flatKeys {
		key, _ := yamlmap.Lookup(top, name)
		if key == nil {
			continue
		}
		report = append(report, blueprint.Finding{
			Line: key.Line,
			Path: name,
			Message: name + " is set in a preset now, not at the top level: choose an agent for a named preset and select it with roles.work." +
				" Model and effort are optional. For example, use presets: {main: {agent: codex}} and roles: {work: main}",
		})
	}
	return report
}

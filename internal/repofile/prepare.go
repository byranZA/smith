package repofile

import (
	"go.yaml.in/yaml/v3"

	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/yamlmap"
)

// prepareKey is the repo file key the prepare command is set under.
const prepareKey = "prepare"

// prepareFindings checks that the prepare command the document sets, if any,
// is one non-empty string, reporting it with its key's line when it is not.
func prepareFindings(top *yaml.Node) []blueprint.Finding {
	if top == nil {
		return nil
	}
	key, value := yamlmap.Lookup(top, prepareKey)
	if key == nil || isCommand(value) {
		return nil
	}
	return []blueprint.Finding{{Line: key.Line, Path: prepareKey, Message: `a prepare command is one non-empty string, such as "uv sync": set one, or leave the key out to run none`}}
}

// isCommand reports whether value is a command: a string with text in it.
func isCommand(value *yaml.Node) bool {
	return value.Kind == yaml.ScalarNode && value.Tag == "!!str" && value.Value != ""
}

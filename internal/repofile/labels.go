package repofile

import (
	"cmp"
	"fmt"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/yamlmap"
)

// labelsKey is the repo file key the triage labels are set under.
const labelsKey = "labels"

// labelFindings checks each label the document sets under labelsKey names a
// label, reporting each one that does not with its line.
func labelFindings(top *yaml.Node) []blueprint.Finding {
	if top == nil {
		return nil
	}
	labels := mappingValue(top, labelsKey)
	if labels == nil {
		return nil
	}
	var report []blueprint.Finding
	claimed := map[string]*yaml.Node{}
	for i := 0; i+1 < len(labels.Content); i += 2 {
		key, value := labels.Content[i], yamlmap.Resolve(labels.Content[i+1])
		path := labelsKey + "." + key.Value
		first, taken := claimed[value.Value]
		switch {
		case yamlmap.Empty(value):
			report = append(report, blueprint.Finding{Line: key.Line, Path: path, Message: "a label needs a name: set one, or leave the key out for the default"})
		case taken:
			report = append(report, blueprint.Finding{
				Line:    key.Line,
				Path:    path,
				Message: fmt.Sprintf("label %q is already %s.%s, on line %d: each label needs a name of its own", value.Value, labelsKey, first.Value, first.Line),
			})
		default:
			claimed[value.Value] = key
		}
	}
	return report
}

// mappingValue returns the mapping under key in node, or nil when node is no
// mapping or holds no mapping under key.
func mappingValue(node *yaml.Node, key string) *yaml.Node {
	if node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if value := yamlmap.Resolve(node.Content[i+1]); node.Content[i].Value == key && value.Kind == yaml.MappingNode {
			return value
		}
	}
	return nil
}

// validationError returns the findings, in document order, as the repo file's
// *blueprint.ValidationError, or nil when there are none.
func validationError(findings []blueprint.Finding) error {
	if len(findings) == 0 {
		return nil
	}
	slices.SortStableFunc(findings, func(a, b blueprint.Finding) int { return cmp.Compare(a.Line, b.Line) })
	return fmt.Errorf("parse repo file: %w", &blueprint.ValidationError{Subject: subject, Findings: findings})
}

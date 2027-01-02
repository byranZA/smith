package loopfile

import (
	"strconv"

	"go.yaml.in/yaml/v3"

	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/yamlmap"
)

// limitsKey is the loop file key the loop's limits are set under.
const limitsKey = "limits"

// Limits bound the runs of the loop for the operator. A field left zero is unset.
type Limits struct {
	// AgentRuns is the most agent runs one loop run makes. Zero is no cap.
	AgentRuns int
	// TaskAttempts is the most agent runs each task, and the review, gets
	// before it is skipped. Zero is unset.
	TaskAttempts int
}

// readLimits returns the valid limits and reports any invalid entries with their lines.
func readLimits(top *yaml.Node) (Limits, []blueprint.Finding) {
	var limits Limits
	key, value := yamlmap.Lookup(top, limitsKey)
	if key == nil || yamlmap.Empty(value) {
		return limits, nil
	}
	if value.Kind != yaml.MappingNode {
		return limits, []blueprint.Finding{{Line: key.Line, Path: limitsKey, Message: "limits is a mapping, such as agent_runs: 20"}}
	}
	var findings []blueprint.Finding
	for _, e := range yamlmap.Entries(value) {
		var dst *int
		switch e.Key.Value {
		case "agent_runs":
			dst = &limits.AgentRuns
		case "task_attempts":
			dst = &limits.TaskAttempts
		default:
			findings = append(findings, blueprint.Finding{Line: e.Key.Line, Path: limitsKey, Message: `unknown field "` + e.Key.Value + `"`})
			continue
		}
		n, err := strconv.Atoi(e.Value.Value)
		if e.Value.Kind != yaml.ScalarNode || e.Value.Tag != "!!int" || err != nil || n < 1 {
			findings = append(findings, blueprint.Finding{Line: e.Key.Line, Path: limitsKey + "." + e.Key.Value, Message: e.Key.Value + " must be a whole number of at least 1"})
			continue
		}
		*dst = n
	}
	return limits, findings
}

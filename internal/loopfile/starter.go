package loopfile

import (
	_ "embed"
	"fmt"

	"go.yaml.in/yaml/v3"

	"github.com/byranZA/smith/internal/agent"
)

//go:embed starter.yaml
var starter string

// Starter returns a commented loop file with work unset unless a worker is supplied.
func Starter(worker Preset) ([]byte, error) {
	if worker == (Preset{}) {
		return []byte(starter), nil
	}
	if worker.Agent == "" {
		if _, err := agent.ParseEffort(worker.Effort); err != nil {
			return nil, fmt.Errorf("select work effort: %w", err)
		}
		return nil, fmt.Errorf("--model and --effort require --agent")
	}
	file := File{
		Presets: map[string]Preset{worker.Agent: worker},
		Roles:   map[string]string{WorkRole: worker.Agent},
	}
	data, err := yaml.Marshal(file)
	if err != nil {
		return nil, fmt.Errorf("render loop starter: %w", err)
	}
	if _, err := Parse(data); err != nil {
		return nil, err
	}
	return append([]byte(starter+"\n"), data...), nil
}

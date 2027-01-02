// Package loopfile reads the operator's personal loop settings.
package loopfile

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/yamlmap"
)

// File holds the operator's presets, role assignments and run limits.
type File struct {
	Presets map[string]Preset `yaml:"presets"`
	Roles   map[string]string `yaml:"roles"`
	Limits  Limits            `yaml:"-"`
}

// Preset is a named agent setting, chosen whole: the agent adapter, the model
// it runs and how hard it thinks. An empty model or effort is unset, and the
// agent uses its own default for it.
type Preset struct {
	// Agent names the agent adapter the work is handed to.
	Agent string `yaml:"agent"`
	// Model is the model the agent runs, passed to it verbatim.
	Model string `yaml:"model,omitempty"`
	// Effort is how hard the agent thinks, on smith's own scale.
	Effort string `yaml:"effort,omitempty"`
}

// Path returns the loop file's location in home.
func Path(home config.Home) string {
	return filepath.Join(home.Path(), "loop.yaml")
}

// Load reads the loop file in home. A missing file returns an error.
func Load(home config.Home) (File, error) {
	path := Path(home)
	data, err := os.ReadFile(path)
	if err != nil {
		return File{}, fmt.Errorf("read loop file %s: %w", path, err)
	}
	file, err := Parse(data)
	if err != nil {
		return File{}, fmt.Errorf("%s: %w", path, err)
	}
	return file, nil
}

// Parse reads a loop file strictly. An empty document leaves all settings unset.
func Parse(data []byte) (File, error) {
	var doc struct {
		File   `yaml:",inline"`
		Limits yaml.Node `yaml:"limits"`
	}
	if err := blueprint.DecodeStrict(data, "loop file", &doc); err != nil {
		return File{}, fmt.Errorf("parse loop file: %w", err)
	}
	limits, findings := validate(yamlmap.Root(data), doc.Presets)
	if len(findings) > 0 {
		slices.SortStableFunc(findings, func(a, b blueprint.Finding) int { return cmp.Compare(a.Line, b.Line) })
		return File{}, fmt.Errorf("parse loop file: %w", &blueprint.ValidationError{Subject: "loop file", Findings: findings})
	}
	doc.File.Limits = limits
	return doc.File, nil
}

// validate checks a decoded document's presets, roles and limits, returning the limits and any findings.
func validate(top *yaml.Node, presets map[string]Preset) (Limits, []blueprint.Finding) {
	if top == nil {
		return Limits{}, nil
	}
	limits, findings := readLimits(top)
	return limits, slices.Concat(presetFindings(top), roleFindings(top, presets), findings)
}

package repofile

import (
	"bytes"
	_ "embed"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"text/template"

	"go.yaml.in/yaml/v3"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/starter"
)

// dirMode and fileMode are the permissions the repo file and its directory are
// written with: both are committed with the repo, so both are readable to all.
const (
	dirMode  fs.FileMode = 0o755
	fileMode fs.FileMode = 0o644
)

//go:embed starter.yaml
var starterFile string

//go:embed guide.md
var guideFile []byte

// Outcome is what Scaffold did with one file: its path and whether it was
// written there or an existing file was left alone.
type Outcome struct {
	// Path is where the file is.
	Path string
	// Created reports whether the file was written. False means one was
	// already there and was left untouched.
	Created bool
}

// Scaffold writes a commented starter repo file into repo, with one preset
// filled from values and the work role on it, and the repo guide beside it.
// Each is written only if absent, and the outcomes name the repo file then the
// repo guide. It writes nothing when the starter would not load.
func Scaffold(repo Repo, values Preset) ([]Outcome, error) {
	content, err := render(values)
	if err != nil {
		return nil, err
	}
	if _, err := Parse(content); err != nil {
		return nil, fmt.Errorf("scaffold repo file: %w", err)
	}
	files := []struct {
		path    string
		content []byte
	}{{repo.Path(), content}, {repo.GuidePath(), guideFile}}
	outcomes := make([]Outcome, 0, len(files))
	for _, f := range files {
		created, err := starter.WriteAbsent(f.path, f.content, dirMode, fileMode)
		if err != nil {
			return nil, fmt.Errorf("scaffold repo file: %w", err)
		}
		outcomes = append(outcomes, Outcome{Path: f.path, Created: created})
	}
	return outcomes, nil
}

// render returns a starter with one preset named for the selected agent.
func render(values Preset) ([]byte, error) {
	if values.Agent == "" {
		values.Agent = agent.Default
	}
	data := struct {
		Preset
		Default string
	}{values, agent.Default}
	tmpl, err := template.New("starter").Funcs(template.FuncMap{
		"scalar":                scalar,
		"supportsBuiltinReview": supportsBuiltinReview,
	}).Parse(starterFile)
	if err != nil {
		return nil, fmt.Errorf("parse repo starter: %w", err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("render repo starter: %w", err)
	}
	return buf.Bytes(), nil
}

// supportsBuiltinReview reports whether the starter can offer a built-in review.
// Parse reports unknown agents with the preset's other validation errors.
func supportsBuiltinReview(name string) bool {
	adapter, err := agent.Lookup(name)
	return err == nil && adapter.SupportsBuiltinReview()
}

// scalar returns a string encoded as a YAML scalar for the starter.
func scalar(value string) (string, error) {
	if strings.ContainsAny(value, "\r\n\u0085\u2028\u2029") {
		return strconv.Quote(value), nil
	}
	encoded, err := yaml.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode starter value: %w", err)
	}
	return strings.TrimSuffix(string(encoded), "\n"), nil
}

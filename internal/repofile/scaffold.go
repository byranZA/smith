package repofile

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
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

// Scaffold writes the missing files and returns outcomes for the repo file
// then the guide. Effort must be valid even on repeat init, but only a new
// repo file requires an agent for the starter work preset.
func Scaffold(repo Repo, values Preset) ([]Outcome, error) {
	file := Outcome{Path: repo.Path()}
	if values.Agent == "" {
		_, err := os.Lstat(file.Path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("creating %s requires --agent: choose %s", file.Path, strings.Join(agent.Known(), ", "))
		}
		if err != nil {
			return nil, fmt.Errorf("check repo file %s: %w", file.Path, err)
		}
		if _, err := agent.ParseEffort(values.Effort); err != nil {
			return nil, fmt.Errorf("scaffold repo file: %w", err)
		}
	} else {
		content, err := render(values)
		if err != nil {
			return nil, err
		}
		if _, err := Parse(content); err != nil {
			return nil, fmt.Errorf("scaffold repo file: %w", err)
		}
		file.Created, err = starter.WriteAbsent(file.Path, content, dirMode, fileMode)
		if err != nil {
			return nil, fmt.Errorf("scaffold repo file: %w", err)
		}
	}
	guide := Outcome{Path: repo.GuidePath()}
	created, err := starter.WriteAbsent(guide.Path, guideFile, dirMode, fileMode)
	if err != nil {
		return nil, fmt.Errorf("scaffold repo guide: %w", err)
	}
	guide.Created = created
	return []Outcome{file, guide}, nil
}

// render returns a starter with one preset named for the selected agent.
func render(values Preset) ([]byte, error) {
	tmpl, err := template.New("starter").Funcs(template.FuncMap{
		"scalar":                scalar,
		"supportsBuiltinReview": supportsBuiltinReview,
	}).Parse(starterFile)
	if err != nil {
		return nil, fmt.Errorf("parse repo starter: %w", err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, values); err != nil {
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

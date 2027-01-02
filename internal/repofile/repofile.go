// Package repofile reads and scaffolds the repo file, .smith/repo.yaml at a
// git repo's root: the shared project settings for the loop.
package repofile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/yamlmap"
)

// subject is how a report about the repo file names it.
const subject = "repo file"

// File is the repo file's contents. A field left empty or nil is unset, and
// the loop falls back to its built-in default for it.
type File struct {
	// Push says whether the loop pushes the branch after each task the agent
	// closes. Nil is unset, which the loop takes as on.
	Push *bool `yaml:"push"`
	// Labels name the triage labels the loop reads and writes on the tracker.
	Labels Labels `yaml:"labels"`
	// Prepare is the command that prepares a worktree of the repo, run by
	// sh -c in the worktree under its toolchain. Empty runs none.
	Prepare string `yaml:"-"`
	// Stack is the services the loop brings up before an attempt and takes
	// down after the run, on a box. The zero Stack declares none.
	Stack Stack `yaml:"-"`
}

// Labels are the names of the tracker's triage labels. A name left empty is
// unset, and the loop falls back to its built-in default for it.
type Labels struct {
	// Agent marks a task ready for an agent.
	Agent string `yaml:"agent"`
	// Human marks a task ready for a human, and is where a skipped task goes.
	Human string `yaml:"human"`
	// Spec marks an issue as a spec not yet split into tasks.
	Spec string `yaml:"spec"`
}

// document is the shape a repo file is decoded into: the File, with the
// prepare command taken as whatever node was written, so that its own check
// rather than the decoder reports a value of the wrong shape.
type document struct {
	File `yaml:",inline"`
	// Prepare is the node written under prepareKey.
	Prepare yaml.Node `yaml:"prepare"`
	// Stack is the node written under stackKey.
	Stack yaml.Node `yaml:"stack"`
	// Retired keys accept any shape so the migration hint takes precedence.
	Presets yaml.Node `yaml:"presets"`
	Roles   yaml.Node `yaml:"roles"`
	Limits  yaml.Node `yaml:"limits"`
	// Agent, Model and Effort are the retired flat keys, taken as whatever
	// was written so that their own check reports them.
	Agent  yaml.Node `yaml:"agent"`
	Model  yaml.Node `yaml:"model"`
	Effort yaml.Node `yaml:"effort"`
}

// Parse reads shared project settings and reports unknown or retired keys and
// invalid values with their lines in a *blueprint.ValidationError. An empty
// document leaves every field unset.
func Parse(data []byte) (File, error) {
	var doc document
	if err := blueprint.DecodeStrict(data, subject, &doc); err != nil {
		return File{}, fmt.Errorf("parse repo file: %w", err)
	}
	top := yamlmap.Root(data)
	if err := validationError(slices.Concat(retiredFindings(top), labelFindings(top), prepareFindings(top), stackFindings(top))); err != nil {
		return File{}, err
	}
	f := doc.File
	f.Prepare = yamlmap.Resolve(&doc.Prepare).Value
	if doc.Stack.Kind != 0 {
		f.Stack = stackOf(yamlmap.Resolve(&doc.Stack))
	}
	return f, nil
}

// Source supplies a run's repo file. Its zero value reads each worktree.
type Source struct {
	fixed *File
}

// Fixed keeps the selected settings, including an empty file, for the whole run.
func Fixed(file File) Source { return Source{fixed: &file} }

// Load returns the selected settings or reads the worktree at dir.
func (s Source) Load(dir string) (File, error) {
	if s.fixed != nil {
		return *s.fixed, nil
	}
	return Load(At(dir))
}

// Load reads and parses repo's repo file. The file is optional: a repo with
// none yields the empty File, which leaves every setting to its default.
func Load(repo Repo) (File, error) {
	data, err := os.ReadFile(repo.Path())
	if errors.Is(err, fs.ErrNotExist) {
		return File{}, nil
	}
	if err != nil {
		return File{}, fmt.Errorf("read repo file: %w", err)
	}
	f, err := Parse(data)
	if err != nil {
		return File{}, fmt.Errorf("%s: %w", repo.Path(), err)
	}
	return f, nil
}

// Package preset chooses the preset each piece of a loop run's work runs on,
// from the loop file's presets and roles and the run's flags. It is the one
// place that knows ADR-0022's precedence, and it has no side effects.
package preset

import (
	"errors"
	"fmt"
	"strings"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/tracker"
)

// Flags are the run flags that choose a preset. A field left empty is unset.
type Flags struct {
	// Preset pins the run to one of the loop file's presets by name.
	Preset string
	// Agent builds a one-off preset on this agent, inheriting nothing.
	Agent string
	// Model replaces the model of the preset the run would otherwise use, or
	// sets the one-off preset's model alongside Agent.
	Model string
	// Effort replaces the effort of whatever preset the run resolves.
	Effort string
}

// Resolved is a preset as a run resolved it: its name, empty for a one-off
// preset built from the flags, where it came from, and each setting with
// where that came from. An empty model or effort leaves it to the agent.
type Resolved struct {
	// Name is the preset's name, empty for a one-off preset.
	Name string
	// Origin is where the preset came from.
	Origin config.Origin
	// Agent names the agent adapter the work is handed to.
	Agent config.Value
	// Model is the model the agent runs, passed to it verbatim.
	Model config.Value
	// Effort is how hard the agent thinks, on smith's own scale.
	Effort config.Value
}

// Options are the model and effort the preset asks of its agent.
func (r Resolved) Options() agent.Options {
	return agent.Options{Model: r.Model.Value, Effort: agent.Effort(r.Effort.Value)}
}

// UndefinedError reports a reference to a preset missing from the selected catalogue.
type UndefinedError struct {
	// Name is the preset named.
	Name string
	// By is what named it, such as "role work".
	By string
	// Source identifies the file that should define the preset.
	Source config.Origin
}

// Error implements error.
func (e *UndefinedError) Error() string {
	return fmt.Sprintf("%s names preset %q, which the %s does not define", e.By, e.Name, e.Source)
}

// LabelsError reports a task carrying more than one preset: label, since a
// task runs on one preset.
type LabelsError struct {
	// Task is the task's number.
	Task int
	// Presets names the preset each of its labels chooses.
	Presets []string
}

// Error implements error.
func (e *LabelsError) Error() string {
	labels := make([]string, len(e.Presets))
	for i, name := range e.Presets {
		labels[i] = label(name)
	}
	last := len(labels) - 1
	return fmt.Sprintf("#%d carries the labels %s and %s: a task runs on one preset", e.Task, strings.Join(labels[:last], ", "), labels[last])
}

// ErrPresetWithAgent refuses the preset flag alongside the agent or model
// flag, since a preset already names its agent and model.
var ErrPresetWithAgent = errors.New("--preset cannot be combined with --agent or --model: a preset already names its agent and model")

// Choice is the preset choice for one run, built by Choose.
type Choice struct {
	file   loopfile.File
	source config.Origin
	work   Resolved
	// review is the preset the review role runs on, when the loop file sets it.
	review    Resolved
	reviewSet bool
	// pinned reports whether a run flag chose the preset of every task, over
	// its labels.
	pinned bool
	effort string
}

// Choose builds the run's preset choice from the loop file and the run's
// flags, refusing an agent flag smith has no adapter for, an effort flag off
// smith's scale, a preset flag alongside the agent or model flag, and a work
// role or preset flag naming a preset the loop file lacks.
func Choose(file loopfile.File, flags Flags) (Choice, error) {
	return choose(file, flags, config.FromLoopFile)
}

// ChooseRepo resolves the presets used by the existing list and session paths.
func ChooseRepo(file loopfile.File, flags Flags) (Choice, error) {
	return choose(file, flags, config.FromRepoFile)
}

// choose resolves both roles from one catalogue with the given origin.
func choose(file loopfile.File, flags Flags, origin config.Origin) (Choice, error) {
	if flags.Preset != "" && (flags.Agent != "" || flags.Model != "") {
		return Choice{}, ErrPresetWithAgent
	}
	if flags.Agent != "" {
		if _, err := agent.Lookup(flags.Agent); err != nil {
			return Choice{}, fmt.Errorf("--agent: %w", err)
		}
	}
	if _, err := agent.ParseEffort(flags.Effort); err != nil {
		return Choice{}, fmt.Errorf("--effort: %w", err)
	}
	choice := Choice{file: file, source: origin}
	work, err := choice.role(loopfile.WorkRole)
	if err != nil {
		return Choice{}, err
	}
	switch {
	case flags.Preset != "":
		work, err = choice.named(flags.Preset, "--preset", config.FromFlag)
		if err != nil {
			return Choice{}, err
		}
	case flags.Agent != "":
		work = Resolved{Origin: config.FromFlag, Agent: flagged(flags.Agent), Model: flagged(flags.Model), Effort: flagged("")}
	case flags.Model != "":
		work.Model = flagged(flags.Model)
	}
	if flags.Effort != "" {
		work.Effort = flagged(flags.Effort)
	}
	pinned := flags.Preset != "" || flags.Agent != "" || flags.Model != ""
	if name, ok := file.Roles[loopfile.ReviewRole]; ok {
		if choice.review, err = choice.named(name, "role "+loopfile.ReviewRole, origin); err != nil {
			return Choice{}, err
		}
		choice.reviewSet = true
		switch {
		case flags.Preset != "" || flags.Agent != "":
			// A preset or agent flag pins the review with the rest of the run.
			choice.review = work
		case flags.Model != "":
			// A model flag alone changes only the review's model.
			choice.review.Model = flagged(flags.Model)
			if flags.Effort != "" {
				choice.review.Effort = flagged(flags.Effort)
			}
		case flags.Effort != "":
			choice.review.Effort = flagged(flags.Effort)
		}
	}
	choice.work, choice.pinned, choice.effort = work, pinned, flags.Effort
	return choice, nil
}

// Review returns the preset the review role runs on in this run, and false
// when the loop file does not set the role, which turns the review off.
func (c Choice) Review() (Resolved, bool) { return c.review, c.reviewSet }

// WithoutReview returns c with the review role unset, as a run that skips the
// review has it.
func (c Choice) WithoutReview() Choice {
	c.review, c.reviewSet = Resolved{}, false
	return c
}

// Work returns the work preset, with an empty agent when none was chosen.
func (c Choice) Work() Resolved { return c.work }

// usesLabel reports whether the task's preset labels determine its work preset.
func (c Choice) usesLabel(task tracker.Task) bool {
	return !c.pinned && len(task.Presets) > 0
}

// Task returns the work preset if the run is pinned or the task has no
// preset: label, otherwise the preset named by the label with any effort
// override applied. It returns an error if the chosen preset lacks an agent
// or if an unpinned task has multiple preset: labels or names an undefined preset.
func (c Choice) Task(task tracker.Task) (Resolved, error) {
	if !c.usesLabel(task) {
		if c.work.Agent.Value == "" {
			path := "~/.smith/loop.yaml"
			if c.source == config.FromRepoFile {
				path = ".smith/repo.yaml"
			}
			return Resolved{}, fmt.Errorf("#%d needs a work agent: set roles.work to a preset in %s or pass --agent <name> or --preset <name>", task.Number, path)
		}
		return c.work, nil
	}
	if len(task.Presets) > 1 {
		return Resolved{}, &LabelsError{Task: task.Number, Presets: task.Presets}
	}
	name := task.Presets[0]
	r, err := c.named(name, fmt.Sprintf("#%d's label %s", task.Number, label(name)), config.FromTaskLabel)
	if err != nil {
		return Resolved{}, err
	}
	if c.effort != "" {
		r.Effort = flagged(c.effort)
	}
	return r, nil
}

// Check validates unpinned preset labels on open tasks and requires an agent
// for each open agent task before launch. Task also checks interactive handoffs.
func (c Choice) Check(execution tracker.Execution) error {
	for _, task := range execution.Tasks {
		if !task.Open || (task.For != tracker.Agent && !c.usesLabel(task)) {
			continue
		}
		if _, err := c.Task(task); err != nil {
			return err
		}
	}
	return nil
}

// role resolves the named role or returns the zero value when it is unset.
func (c Choice) role(name string) (Resolved, error) {
	preset, ok := c.file.Roles[name]
	if !ok {
		return Resolved{}, nil
	}
	return c.named(preset, "role "+name, c.source)
}

// named resolves a whole preset, reporting the reference that chose it if it is missing.
func (c Choice) named(name, by string, origin config.Origin) (Resolved, error) {
	p, ok := c.file.Presets[name]
	if !ok {
		return Resolved{}, &UndefinedError{Name: name, By: by, Source: c.source}
	}
	chosen := func(value string) config.Value { return config.Value{Value: value, Origin: origin} }
	return Resolved{Name: name, Origin: origin, Agent: chosen(p.Agent), Model: chosen(p.Model), Effort: chosen(p.Effort)}, nil
}

// label is the preset: label that chooses the preset called name.
func label(name string) string { return tracker.PresetPrefix + name }

// flagged is value as a run flag set it.
func flagged(value string) config.Value {
	return config.Value{Value: value, Origin: config.FromFlag}
}

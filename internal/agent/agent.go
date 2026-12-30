// Package agent holds smith's agent adapters: its built-in knowledge of each
// coding-agent CLI and how to run it. An adapter only builds a command line;
// it never starts a process.
package agent

import (
	"fmt"
	"slices"
	"strings"
)

// Command is a coding-agent invocation: the program, its arguments, the
// environment variables to add to smith's own, the directory it runs in, and
// whether it is attached to the operator's terminal.
type Command struct {
	Name string
	Args []string
	Env  []string
	// Dir is the directory the agent runs in; empty is smith's own.
	Dir string
	// Attached commands read the operator's terminal and own it until they
	// exit; the rest read no input.
	Attached bool
	// LoginFailure opts into copying login output in memory and diagnoses a
	// failed login from stdout followed by stderr. It returns "" for an unknown cause.
	LoginFailure func(output string) string
	// HoldStderr keeps an unattended command's stderr from the operator unless
	// the command fails, for agents whose activity stream on it is noise.
	HoldStderr bool
}

// Options are what a run asks of the agent beyond its prompt. A field left
// empty is unset, and the agent uses its own default for it.
type Options struct {
	// Model is the model the agent runs, passed to it verbatim.
	Model string
	// Effort is how hard the agent thinks, on smith's own scale.
	Effort Effort
}

// Adapter knows how to run one coding-agent CLI.
type Adapter interface {
	// SupportsBuiltinReview reports whether the agent can run smith's built-in review prompt.
	SupportsBuiltinReview() bool
	// Unattended returns the command that runs the agent headless and fully
	// autonomous on prompt, asking the operator nothing.
	Unattended(prompt string, opts Options) Command
	// Interactive returns the command that runs the agent's own interface
	// attached to the operator's terminal, starting on prompt.
	Interactive(prompt string, opts Options) Command
}

// Default is the agent the loop runs when nothing names one.
const Default = "claude"

// adapters is every agent smith knows, by the name configuration uses for it.
var adapters = map[string]Adapter{
	"agy":    agy{},
	"claude": claude{},
	"codex":  codex{},
	"pi":     pi{},
}

// UnknownError reports an agent name smith has no adapter for.
type UnknownError struct {
	Name string
}

// Error implements error.
func (e *UnknownError) Error() string {
	return fmt.Sprintf("unknown agent %q: known agents are %s", e.Name, strings.Join(Known(), ", "))
}

// Lookup returns the adapter for the agent called name.
func Lookup(name string) (Adapter, error) {
	adapter, ok := adapters[name]
	if !ok {
		return nil, &UnknownError{Name: name}
	}
	return adapter, nil
}

// Known returns the names of every agent smith has an adapter for, sorted.
func Known() []string {
	names := make([]string, 0, len(adapters))
	for name := range adapters {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// modelFlags passes the model verbatim when set.
func (o Options) modelFlags() []string {
	if o.Model == "" {
		return nil
	}
	return []string{"--model", o.Model}
}

// flags returns the model and effort flags for CLIs that accept effort as a separate value.
func (o Options) flags(effortFlag string) []string {
	args := o.modelFlags()
	if o.Effort != "" {
		args = append(args, effortFlag, string(o.Effort))
	}
	return args
}

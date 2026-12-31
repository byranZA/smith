package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/hint"
	"github.com/byranZA/smith/internal/relay"
	"github.com/byranZA/smith/internal/staging"
	"github.com/byranZA/smith/internal/workspace"
)

// stagedResolver reads the blueprint the box smith is running on was built
// from, for the command inv, which a refusal's suggested command is spelled
// for. It is passed into the workspace command rather than called inside it,
// so a test drives the real command against a document of its own.
type stagedResolver func(inv hint.Invocation) (blueprint.Blueprint, error)

// stagedBlueprint reads what `machine setup` staged on this box. A box with
// nothing staged, or a staged document that cannot be trusted, travels out
// untouched so it keeps the exit code its kind is owed — the refusals are
// inherited from the staged-config contract, never redefined here.
func stagedBlueprint(inv hint.Invocation) (blueprint.Blueprint, error) {
	return stagedBlueprintIn(staging.Root, inv)
}

// stagedBlueprintIn reads the blueprint staged under root.
func stagedBlueprintIn(root string, inv hint.Invocation) (blueprint.Blueprint, error) {
	b, err := staging.Load(root, inv)
	if err != nil {
		return blueprint.Blueprint{}, fmt.Errorf("read the blueprint staged on this box: %w", err)
	}
	return b, nil
}

// resolutionReader reads the resolution staged beside the blueprint: the
// fixed-key fields the operator's machine resolved. It is passed into the
// workspace command rather than called inside it, so a test drives the real
// command against a resolution of its own. A refusal's suggested command is
// spelled for inv.
type resolutionReader func(inv hint.Invocation) (staging.Resolution, error)

// stagedResolution reads the resolution `machine setup` staged on this box.
func stagedResolution(inv hint.Invocation) (staging.Resolution, error) {
	return stagedResolutionIn(staging.Root, inv)
}

// stagedResolutionIn reads the resolution staged under root. A box staged
// before the resolution existed, or one whose resolution cannot be parsed,
// travels out untouched so it keeps the exit code its kind is owed; there is
// no fallback to defaults, because a box resolves nothing itself.
func stagedResolutionIn(root string, inv hint.Invocation) (staging.Resolution, error) {
	r, err := staging.LoadResolution(root, inv)
	if err != nil {
		return staging.Resolution{}, fmt.Errorf("read the resolution staged on this box: %w", err)
	}
	return r, nil
}

// pathResolver locates a directory on the box a verb acts against. It is
// passed into the workspace command rather than read inside it, so a test
// drives the real command against a directory of its own.
type pathResolver func() (string, error)

// boxHomeDir locates the smith user's home on this box, which is where a
// ~/-relative placement destination lands.
func boxHomeDir() (string, error) { return boxPath("~") }

// workspaceWiring is everything the workspace verbs are built from: what they
// need to run on a box, and what they need to relay to one. Both halves are
// always present, because which one is used is decided by the operator's own
// command line and not at wiring time.
type workspaceWiring struct {
	// blueprint reads the blueprint staged on this box, for a verb running
	// here.
	blueprint stagedResolver
	// resolution reads the resolution staged on this box, which the
	// workspace root is taken from.
	resolution resolutionReader
	// home locates the operator's config home, where a box name is resolved
	// to the target it was proven at.
	home homeResolver
	// command launches the commands the stage converges the box with.
	command workspace.Runner
	// root is the box state directory `machine setup` staged the blueprint
	// and its placement bytes under.
	root string
	// boxHome locates the smith user's home on this box, which the
	// blueprint's ~/-relative paths resolve against.
	boxHome pathResolver
	// ssh launches the local ssh binary a relayed verb travels over.
	ssh connection.Exec
	// version is this smith's version, which every relayed invocation carries
	// so the box can refuse a command line it may not mean the same thing by.
	version string
	// skew is what a converge the box refused for version skew is reacted to
	// through: the operator's terminal, and the convergence it may accept.
	skew skew
}

// newWorkspaceCmd builds `smith workspace` and its subcommands.
func newWorkspaceCmd(w workspaceWiring) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "workspace",
		Short: "Converge a box to the workspace its blueprint declares",
	}
	cmd.AddCommand(newWorkspaceConvergeCmd(w))
	return cmd
}

// newWorkspaceConvergeCmd builds `smith workspace converge [<box>]`. It reads
// the blueprint staged on the box and converges the box to the workspace it
// declares, streaming each step as it finishes.
//
// It is the last stage of `machine setup`, which relays it to the box it has
// just provisioned, and it is a real verb of its own so an operator can
// re-converge a workspace without re-running the whole pipeline. The leading
// argument is the same rule every relayed verb shares: naming a box sends the
// verb to the smith installed there, naming none runs it here.
//
// It never deletes: a step it cannot converge is reported and the run exits
// non-zero, and what the box already holds is left where it is.
func newWorkspaceConvergeCmd(w workspaceWiring) *cobra.Command {
	return &cobra.Command{
		Use:         "converge [<box>]",
		Annotations: verbTraits(true, true, false),
		Short:       "Bring a box's workspace up to what its blueprint declares",
		Long: help(`Read the staged blueprint and converge the box's workspace to what it
declares: its repos, tools, env and placements, streaming each step. It is the
last stage of "smith machine setup", and re-runs it alone. It never deletes:
a repo the blueprint no longer declares is reported as an orphan and left
alone, and a step that fails exits 1.

`+relayedVerb, skewHelp) + "\n\n" + exits(0, 1, 4, 5, 6),
		Example: `  smith workspace converge
  smith workspace converge devbox`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			box, _ := leading(args, 0)
			target, err := relayTarget(w.home, box)
			if err != nil {
				return reportInvalid(cmd, err)
			}
			verb := relay.Verb{Target: target, Box: box, Version: w.version, Args: []string{"workspace", "converge"}}
			local := func() error { return w.converge(cmd) }
			run := func() error {
				return relay.Run(cmd.Context(), w.ssh, verb, local, cmd.OutOrStdout(), cmd.ErrOrStderr())
			}
			return reportRelay(cmd, w.skew.react(cmd, box, run))
		},
	}
}

// converge runs the stage on this box: read the staged blueprint and the
// staged resolution, plan the ordered units of work, and apply them, streaming
// progress to the operator's terminal as each step finishes. The final summary follows it, and a run with a failed
// step exits non-zero having already said which one.
func (w workspaceWiring) converge(cmd *cobra.Command) error {
	inv := invocation(cmd, "workspace converge", nil)
	b, err := w.blueprint(inv)
	if err != nil {
		return err
	}
	r, err := w.resolution(inv)
	if err != nil {
		return err
	}
	home, err := w.boxHome()
	if err != nil {
		return fmt.Errorf("locate the smith user's home on this box: %w", err)
	}
	stdout := cmd.OutOrStdout()
	env := workspace.Env{Command: w.command, StateRoot: w.root, Owner: workspace.SmithUser{}, Hint: inv}
	result, err := workspace.Converge(cmd.Context(), env, workspace.Plan(b, r, home), stdout)
	if err != nil {
		return fmt.Errorf("converge this box's workspace: %w", err)
	}
	if _, err := fmt.Fprint(stdout, result.Report()); err != nil {
		return fmt.Errorf("write workspace report: %w", err)
	}
	if result.Failed() {
		return &exitError{code: 1}
	}
	return nil
}

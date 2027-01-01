package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/byranZA/smith/internal/gitidentity"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/starter"
)

// newInitCmd builds smith init to scaffold the operator's config home.
func newInitCmd(resolve homeResolver, git gitidentity.Runner) *cobra.Command {
	var worker loopfile.Preset
	cmd := &cobra.Command{
		Use:         "init",
		Annotations: verbTraits(false, false, false),
		Short:       "Create starter preferences, a personal blueprint and a loop file",
		Long: `Create missing starters in the config home and report each file.
Preferences take your identity from the global git config when available.
The loop file leaves work and review unset. Use --agent to choose a work
preset, optionally with --model and --effort. Existing files are left alone.

` + exits(0, 1),
		Example: `  smith init
  smith init --agent codex --model example --effort high`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, err := resolve()
			if err != nil {
				return err
			}
			outcomes, scaffoldErr := starter.Scaffold(home, gitidentity.Global(cmd.Context(), git), worker)
			if _, err := fmt.Fprint(cmd.OutOrStdout(), outcomeLines(outcomes)); err != nil {
				return fmt.Errorf("write report: %w", err)
			}
			if scaffoldErr != nil {
				return reportInvalid(cmd, scaffoldErr)
			}
			if _, err := fmt.Fprint(cmd.OutOrStdout(), nextSteps); err != nil {
				return fmt.Errorf("write report: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&worker.Agent, "agent", "", "agent for the work preset in a new loop file")
	cmd.Flags().StringVar(&worker.Model, "model", "", "model for the work preset (requires --agent)")
	cmd.Flags().StringVar(&worker.Effort, "effort", "", "effort for the work preset (low, medium, high, requires --agent)")
	return cmd
}

// nextSteps is how init ends: the two commands that take a scaffolded config
// home to a built box.
var nextSteps = fmt.Sprintf("\nnext:\n  smith blueprint check %s\n  smith machine setup <login>@<host> --blueprint %s\n", starter.Blueprint, starter.Blueprint)

// outcomeLines renders one line per starter, saying whether it was created or
// an existing file was left alone, and where a declared git identity came from.
func outcomeLines(outcomes []starter.Outcome) string {
	var b strings.Builder
	for _, o := range outcomes {
		verb := "left alone"
		if o.Created {
			verb = "created"
		}
		fmt.Fprintf(&b, "%s %s\n", verb, o.Path)
		if o.Identity {
			b.WriteString("  git identity taken from the global git config\n")
		}
	}
	return b.String()
}

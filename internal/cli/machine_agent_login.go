package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/byranZA/smith/internal/agent"
)

// loginRunner runs an agent's attached login command on the terminal this
// process holds, returning its exit code; a command that cannot start reports
// -1.
type loginRunner func(ctx context.Context, cmd agent.Command) (exitCode int)

// runLoginCommand runs cmd in this process's environment, the one the loop's
// agent gets, with the operator's terminal as its own.
func runLoginCommand(ctx context.Context, cmd agent.Command) int {
	proc := exec.CommandContext(ctx, cmd.Name, cmd.Args...) // #nosec G204 -- the adapter names the command.
	proc.Env = append(os.Environ(), cmd.Env...)
	proc.Stdin, proc.Stdout, proc.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := proc.Run()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exitErr):
		return exitErr.ExitCode()
	default:
		return -1
	}
}

// newAgentLoginCmd builds the hidden `smith machine agent-login <agent>`, the
// on-box half of `machine auth`: it runs the agent's own login attached to
// the terminal it was handed, then prints the agent's sign-in line, with a
// warning for an env credential that takes precedence over the login.
func newAgentLoginCmd(staged stagedResolver, login loginRunner, status statusRunner) *cobra.Command {
	return &cobra.Command{
		Use:          "agent-login <agent>",
		Hidden:       true,
		SilenceUsage: true,
		Short:        "Sign an agent in on this box, then print its sign-in",
		Args:         cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			adapter, err := agent.Lookup(name)
			if err != nil {
				return reportInvalid(cmd, err)
			}
			signer, ok := adapter.(agent.Login)
			if !ok {
				return reportInvalid(cmd, fmt.Errorf("%s has no agent login; give it a credential in the box env", name))
			}
			b, err := staged(invocation(cmd, "machine agent-login", args))
			if err != nil {
				return err
			}
			if !slices.Contains(agent.OnBox(b), name) {
				return reportInvalid(cmd, fmt.Errorf("this box does not carry %s", name))
			}
			if name != "claude" {
				return reportInvalid(cmd, fmt.Errorf("signing %s in is not yet supported", name))
			}
			if login(cmd.Context(), signer.LoginCommand()) != 0 {
				return reportInvalid(cmd, fmt.Errorf("%s login did not finish: %s is still not signed in", name, name))
			}
			stdout, code := status(cmd.Context(), signer.StatusCommand())
			assessed := agent.Assess(name, signer.ParseStatus(stdout, code), time.Now())
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", name, assessed.Line); err != nil {
				return fmt.Errorf("write sign-in: %w", err)
			}
			for _, w := range assessed.Warnings {
				if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w); err != nil {
					return fmt.Errorf("write warning: %w", err)
				}
			}
			return nil
		},
	}
}

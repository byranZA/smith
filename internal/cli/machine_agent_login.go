package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/byranZA/smith/internal/agent"
)

// codexDeviceAuthTimeout is what codex prints when no code was ever accepted,
// which is all it shows when device code sign-in is off in ChatGPT.
const codexDeviceAuthTimeout = "device auth timed out"

// codexDeviceAuthOff is the stop message for a codex device login that timed
// out: how to enable the setting, and the box-only auth.json fallback.
const codexDeviceAuthOff = `codex login did not finish: codex is still not signed in.
Codex does not say when device code sign-in is turned off in your ChatGPT account, and a code that is never accepted ends this way. To enable it, open https://chatgpt.com/settings/security and turn on "Enable device code sign-in for Codex, Excel, PowerPoint, and Word", then run this again.
Or sign in with an auth.json made for this box alone: run "CODEX_HOME=<dir> codex login" on your machine and place <dir>/auth.json on the box with "mode: once". That makes it an agent credential, not an agent login`

// loginRunner runs an agent's attached login command on the terminal this
// process holds, returning its exit code and everything it printed; a command
// that cannot start reports -1.
type loginRunner func(ctx context.Context, cmd agent.Command) (output string, exitCode int)

// runLoginCommand runs cmd in this process's environment, the one the loop's
// agent gets, with the operator's terminal as its own while keeping a copy of
// what it printed.
func runLoginCommand(ctx context.Context, cmd agent.Command) (string, int) {
	proc := exec.CommandContext(ctx, cmd.Name, cmd.Args...) // #nosec G204 -- the adapter names the command.
	proc.Env = append(os.Environ(), cmd.Env...)
	var printed bytes.Buffer
	proc.Stdin = os.Stdin
	proc.Stdout = io.MultiWriter(os.Stdout, &printed)
	proc.Stderr = io.MultiWriter(os.Stderr, &printed)
	err := proc.Run()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return printed.String(), 0
	case errors.As(err, &exitErr):
		return printed.String(), exitErr.ExitCode()
	default:
		return printed.String(), -1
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
			if printed, code := login(cmd.Context(), signer.LoginCommand()); code != 0 {
				if name == "codex" && strings.Contains(printed, codexDeviceAuthTimeout) {
					return reportInvalid(cmd, errors.New(codexDeviceAuthOff))
				}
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

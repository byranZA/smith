package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/provider"
)

// loginRunner runs an agent's attached login command on the terminal this
// process holds, returning its exit code and any requested failure output.
// A command that cannot start reports -1.
type loginRunner func(ctx context.Context, cmd agent.Command) (output string, exitCode int)

// runLoginCommand runs cmd under mise exec with the operator's terminal as its own.
// Only a login requesting diagnostics gets a copy of its output.
func runLoginCommand(ctx context.Context, cmd agent.Command) (string, int) {
	argv := systemAgentArgv(cmd)
	proc := exec.CommandContext(ctx, argv[0], argv[1:]...) // #nosec G204 -- the adapter names the command.
	proc.Env = append(os.Environ(), cmd.Env...)
	var stdout, stderr bytes.Buffer
	proc.Stdin = os.Stdin
	proc.Stdout = os.Stdout
	proc.Stderr = os.Stderr
	if cmd.LoginFailure != nil {
		proc.Stdout = io.MultiWriter(os.Stdout, &stdout)
		proc.Stderr = io.MultiWriter(os.Stderr, &stderr)
	}
	err := proc.Run()
	if err == nil {
		return "", 0
	}
	var printed string
	if cmd.LoginFailure != nil {
		printed = stdout.String() + "\n" + stderr.String()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return printed, exitErr.ExitCode()
	}
	return printed, -1
}

// signInFor reads the named agent's sign-in through its status command.
func signInFor(ctx context.Context, signer agent.BoxLogin, status statusRunner, now time.Time) (agent.SignIn, agent.Assessment) {
	stdout, code := status(ctx, signer.StatusCommand())
	in := signer.ParseStatus(stdout, code)
	return in, agent.Assess(signer.Name, in, now)
}

// printSignIn writes the agent's sign-in line to stdout and its warnings to stderr.
func printSignIn(cmd *cobra.Command, name string, assessed agent.Assessment) error {
	if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", name, assessed.Line); err != nil {
		return fmt.Errorf("write sign-in: %w", err)
	}
	for _, w := range assessed.Warnings {
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w); err != nil {
			return fmt.Errorf("write warning: %w", err)
		}
	}
	return nil
}

// signInAgent runs the agent's login, then prints its sign-in. A login that
// exits unsuccessfully is a usage error saying the agent is still not signed in.
func signInAgent(cmd *cobra.Command, signer agent.BoxLogin, login loginRunner, status statusRunner, clock provider.Clock) error {
	loginCmd := signer.LoginCommand()
	if printed, code := login(cmd.Context(), loginCmd); code != 0 {
		if diagnose := loginCmd.LoginFailure; diagnose != nil {
			if diagnostic := diagnose(printed); diagnostic != "" {
				return reportInvalid(cmd, errors.New(diagnostic))
			}
		}
		return reportInvalid(cmd, fmt.Errorf("%s login did not finish: %s is still not signed in", signer.Name, signer.Name))
	}
	_, assessed := signInFor(cmd.Context(), signer, status, clock.Now())
	return printSignIn(cmd, signer.Name, assessed)
}

// offerSignIns shows each agent's sign-in and offers, in turn, a login for
// each one that is not signed in. A declined offer or a failed login names the
// `machine auth` command for later and moves on to the next agent.
func offerSignIns(cmd *cobra.Command, logins agent.Logins, login loginRunner, status statusRunner, term terminal, clock provider.Clock) error {
	box := invocation(cmd, "", nil).Box
	var missing agent.Logins
	for _, signer := range logins {
		in, assessed := signInFor(cmd.Context(), signer, status, clock.Now())
		if err := printSignIn(cmd, signer.Name, assessed); err != nil {
			return err
		}
		if in.Method == agent.MethodNone {
			missing = append(missing, signer)
		}
	}
	for _, signer := range missing {
		name := signer.Name
		answer, err := term.ReadLine(fmt.Sprintf("Sign %s in now? [y/N] ", name))
		if err != nil {
			return fmt.Errorf("read answer: %w", err)
		}
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			if err := printLater(cmd, box, name); err != nil {
				return err
			}
			continue
		}
		if err := signInAgent(cmd, signer, login, status, clock); err != nil {
			if _, ok := errors.AsType[*exitError](err); !ok {
				return err
			}
			if err := printLater(cmd, box, name); err != nil {
				return err
			}
		}
	}
	return nil
}

// printLater writes the `machine auth` command that signs name in on box
// later, and nothing when the offer was typed on the box itself.
func printLater(cmd *cobra.Command, box, name string) error {
	if box == "" {
		return nil
	}
	if _, err := fmt.Fprintf(cmd.OutOrStdout(), "sign %s in later: %s\n", name, authCommand(box, name)); err != nil {
		return fmt.Errorf("write sign-in command: %w", err)
	}
	return nil
}

// newAgentLoginCmd builds the hidden `smith machine agent-login [agent]`, the
// on-box half of `machine auth`. With an agent it runs that agent's login on
// the terminal it was handed, then prints the sign-in line. With none it offers
// a login for each agent not signed in.
func newAgentLoginCmd(staged stagedLogins, login loginRunner, status statusRunner, term terminal, clock provider.Clock) *cobra.Command {
	return &cobra.Command{
		Use:          "agent-login [agent]",
		Hidden:       true,
		SilenceUsage: true,
		Short:        "Sign an agent in on this box, then print its sign-in",
		Args:         cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !attended(term) {
				return reportInvalid(cmd, errors.New("no terminal is attached, and signing an agent in needs one: run it from a terminal"))
			}
			logins, err := staged(cmd, "machine agent-login", args)
			if err != nil {
				return err
			}
			if len(args) == 0 {
				return offerSignIns(cmd, logins, login, status, term, clock)
			}
			return signInAgent(cmd, logins[0], login, status, clock)
		},
	}
}

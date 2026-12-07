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

// runLoginCommand runs cmd the way the loop launches an agent, under mise exec, with the operator's terminal as its own while keeping a copy of
// what it printed.
func runLoginCommand(ctx context.Context, cmd agent.Command) (string, int) {
	argv := systemAgentArgv(cmd)
	proc := exec.CommandContext(ctx, argv[0], argv[1:]...) // #nosec G204 -- the adapter names the command.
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

// signInFor reads the named agent's sign-in through its status command.
func signInFor(ctx context.Context, signer agent.Login, name string, status statusRunner) (agent.SignIn, agent.Assessment) {
	stdout, code := status(ctx, signer.StatusCommand())
	in := signer.ParseStatus(stdout, code)
	return in, agent.Assess(name, in, time.Now())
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
func signInAgent(cmd *cobra.Command, name string, signer agent.Login, login loginRunner, status statusRunner) error {
	if printed, code := login(cmd.Context(), signer.LoginCommand()); code != 0 {
		if name == "codex" && strings.Contains(printed, codexDeviceAuthTimeout) {
			return reportInvalid(cmd, errors.New(codexDeviceAuthOff))
		}
		return reportInvalid(cmd, fmt.Errorf("%s login did not finish: %s is still not signed in", name, name))
	}
	_, assessed := signInFor(cmd.Context(), signer, name, status)
	return printSignIn(cmd, name, assessed)
}

// offerSignIns shows each agent's sign-in and offers, in turn, a login for
// each one that is not signed in. A declined offer or a failed login names the
// `machine auth` command for later and moves on to the next agent.
func offerSignIns(cmd *cobra.Command, names []string, login loginRunner, status statusRunner, term terminal) error {
	box := invocation(cmd, "", nil).Box
	missing := map[string]agent.Login{}
	for _, name := range names {
		signer, err := loginAdapter(name)
		if err != nil {
			return err
		}
		in, assessed := signInFor(cmd.Context(), signer, name, status)
		if err := printSignIn(cmd, name, assessed); err != nil {
			return err
		}
		if in.Method == agent.MethodNone {
			missing[name] = signer
		}
	}
	for _, name := range names {
		signer, ok := missing[name]
		if !ok {
			continue
		}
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
		if err := signInAgent(cmd, name, signer, login, status); err != nil {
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

// loginAdapter returns the named agent's adapter as one that can sign in.
func loginAdapter(name string) (agent.Login, error) {
	adapter, err := agent.Lookup(name)
	if err != nil {
		return nil, fmt.Errorf("agent %s: %w", name, err)
	}
	signer, ok := adapter.(agent.Login)
	if !ok {
		return nil, fmt.Errorf("%s has no agent login; give it a credential in the box env", name)
	}
	return signer, nil
}

// newAgentLoginCmd builds the hidden `smith machine agent-login [agent]`, the
// on-box half of `machine auth`. With an agent it runs that agent's own login
// attached to the terminal it was handed, then prints the sign-in line, with a
// warning for an env credential that takes precedence over the login. With none
// it shows every agent's sign-in and offers a login for each not signed in.
func newAgentLoginCmd(staged stagedResolver, login loginRunner, status statusRunner, term terminal) *cobra.Command {
	return &cobra.Command{
		Use:          "agent-login [agent]",
		Hidden:       true,
		SilenceUsage: true,
		Short:        "Sign an agent in on this box, then print its sign-in",
		Args:         cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				if !attended(term) {
					return reportInvalid(cmd, errors.New("no terminal is attached, and offering a sign-in needs one: run it from a terminal"))
				}
				b, err := staged(invocation(cmd, "machine agent-login", args))
				if err != nil {
					return err
				}
				return offerSignIns(cmd, agent.OnBox(b), login, status, term)
			}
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
			return signInAgent(cmd, name, signer, login, status)
		},
	}
}

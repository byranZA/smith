package cli

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/relay"
)

// authWiring is what `machine auth` runs through on the operator's machine.
type authWiring struct {
	// home locates the config home, where a box name resolves to its target.
	home homeResolver
	// ssh launches the local ssh binary the readiness check travels over.
	ssh connection.Exec
	// connect replaces smith with ssh, handing the terminal to the box.
	connect relay.Execer
	// version is this smith's version, declared to the box on the relay.
	version string
	// skew is what a box that refuses the relay for version skew is reacted to
	// through.
	skew skew
	// term is the operator's own terminal.
	term terminal
}

// newAuthCmd builds `smith machine auth <box> <agent>`, which signs an agent
// in on the box: it relays to the box's `machine agent-login` over the same
// terminal-handing path `session attach` uses, so the agent's own login owns
// the operator's terminal, and the box's smith prints the sign-in afterwards.
func newAuthCmd(w authWiring) *cobra.Command {
	return &cobra.Command{
		Use:         "auth <box> [agent]",
		Annotations: verbTraits(true, false, true),
		Short:       "Sign a coding agent in on a box, on your terminal",
		Long: help(`Run an agent's own login on the box, attached to this terminal, and then
print its sign-in. Name an agent to run its login even if it is already
signed in. The agent must be agy, claude or codex and be listed in the box
or repo tools.

With no agent named, smith shows the sign-in status of each agent that supports
login and offers to sign in each one that needs it, one at a time.
It skips unreadable statuses and runs no login if every agent is signed in.

For Google Antigravity, smith runs agy login --no-browser on the box. Open
the link in your browser and paste the code directly into agy's prompt.

pi uses a credential in the box env instead of an interactive login.
For Claude, ANTHROPIC_API_KEY or CLAUDE_CODE_OAUTH_TOKEN in the box env takes
precedence over login. smith warns you and still succeeds if the login succeeds.

A login that exits unsuccessfully exits non-zero, saying the agent is still not
signed in.`, handsOverHelp) + "\n\n" + exits(0, 1, 3, 4, 5, 6),
		Example: `  smith machine auth dev claude
  smith machine auth dev agy
  smith machine auth dev`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			box := args[0]
			if !attended(w.term) {
				return reportInvalid(cmd, errors.New("no terminal is attached, and machine auth hands one over to the agent's login: run it from a terminal"))
			}
			target, err := relayTarget(w.home, box)
			if err != nil {
				return reportInvalid(cmd, err)
			}
			verb := relay.Verb{Target: target, Box: box, Version: w.version, Args: append([]string{"machine", "agent-login"}, args[1:]...)}
			run := func() error {
				return relay.Connect(cmd.Context(), w.ssh, w.connect, verb, nil, cmd.ErrOrStderr())
			}
			return reportRelay(cmd, w.skew.react(cmd, box, run))
		},
	}
}

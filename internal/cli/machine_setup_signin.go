package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/hint"
	"github.com/byranZA/smith/internal/relay"
	"github.com/byranZA/smith/internal/status"
)

// setupSignIn is what the end of `machine setup` offers a sign-in through: the
// operator's terminal, and the exec that hands it to the box's login.
type setupSignIn struct {
	// connect replaces smith with ssh, handing the terminal to the box.
	connect relay.Execer
	// term is the operator's own terminal.
	term terminal
}

// offerSetupSignIn ends a setup by listing each agent on the box with its
// sign-in. On a terminal with an agent not signed in it hands the terminal to
// the box's offer flow, the one `machine auth <box>` runs, which lists them
// itself. Otherwise it prints the `machine auth` command for each agent not
// signed in. A box with no agent that can sign in gets neither, and nothing
// here fails the setup.
func offerSetupSignIn(ctx context.Context, exec connection.Exec, w setupSignIn, box, target string, stdout, stderr io.Writer) error {
	lines := boxAgents(ctx, exec, target, box, time.Now())
	var missing []string
	for _, l := range lines {
		if l.Method == string(agent.MethodNone) {
			missing = append(missing, l.Name)
		}
	}
	if attended(w.term) && len(missing) > 0 {
		verb := relay.Verb{Target: target, Box: box, Version: resolveVersion(), Args: []string{"machine", "agent-login"}}
		if err := relay.Connect(ctx, exec, w.connect, verb, nil, stderr); err == nil {
			return nil
		}
	}
	return printSetupSignIns(lines, missing, box, stdout, stderr)
}

// printSetupSignIns writes each agent's sign-in line and warnings, then the
// `machine auth` command for each agent in missing.
func printSetupSignIns(lines []status.AgentLine, missing []string, box string, stdout, stderr io.Writer) error {
	for _, l := range lines {
		if _, err := fmt.Fprintf(stdout, "%s: %s\n", l.Name, l.Line); err != nil {
			return fmt.Errorf("write sign-in: %w", err)
		}
		for _, w := range l.Warnings {
			if _, err := fmt.Fprintf(stderr, "warning: %s\n", w); err != nil {
				return fmt.Errorf("write warning: %w", err)
			}
		}
	}
	for _, name := range missing {
		if _, err := fmt.Fprintf(stdout, "sign %s in later: %s\n", name, authCommand(box, name)); err != nil {
			return fmt.Errorf("write sign-in command: %w", err)
		}
	}
	return nil
}

// authCommand is the `machine auth` command that signs agent in on box.
func authCommand(box, agentName string) string {
	return hint.Invocation{Box: box}.Command("machine auth", agentName)
}

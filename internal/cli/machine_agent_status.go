package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/spf13/cobra"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/relay"
	"github.com/byranZA/smith/internal/status"
)

// agentStatusTimeout bounds each agent's status command.
const agentStatusTimeout = 30 * time.Second

// agentSignIn is one agent's sign-in as `machine agent-status` prints it.
type agentSignIn struct {
	Name string `json:"name"`
	agent.SignIn
}

// statusRunner runs an agent's status command, returning its stdout (its stderr when stdout is empty) and exit
// code; a command that cannot start or time out reports a code of -1.
type statusRunner func(ctx context.Context, cmd agent.Command) (stdout string, exitCode int)

// firstNonEmpty returns out, or errOut when out is empty.
func firstNonEmpty(out, errOut bytes.Buffer) bytes.Buffer {
	if out.Len() == 0 {
		return errOut
	}
	return out
}

// runStatusCommand runs cmd the way the loop launches an agent, under mise exec.
func runStatusCommand(ctx context.Context, cmd agent.Command) (string, int) {
	ctx, cancel := context.WithTimeout(ctx, agentStatusTimeout)
	defer cancel()
	argv := systemAgentArgv(cmd)
	proc := exec.CommandContext(ctx, argv[0], argv[1:]...) // #nosec G204 -- the adapter names the command.
	proc.Env = append(os.Environ(), cmd.Env...)
	var out, errOut bytes.Buffer
	proc.Stdout, proc.Stderr = &out, &errOut
	err := proc.Run()
	out = firstNonEmpty(out, errOut)
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return out.String(), 0
	case errors.As(err, &exitErr):
		return out.String(), exitErr.ExitCode()
	default:
		return "", -1
	}
}

// newAgentStatusCmd builds the hidden `smith machine agent-status`, the on-box
// half of the sign-in line in `machine status`: it prints each agent on this
// box's sign-in as a JSON array, reading each agent CLI's own status report.
func newAgentStatusCmd(staged stagedResolver, run statusRunner) *cobra.Command {
	return &cobra.Command{
		Use:          "agent-status",
		Hidden:       true,
		SilenceUsage: true,
		Short:        "Print each agent's sign-in on this box as JSON",
		Args:         cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			b, err := staged(invocation(cmd, "machine agent-status", nil))
			if err != nil {
				return err
			}
			signIns := []agentSignIn{}
			for _, name := range agent.OnBox(b) {
				adapter, err := agent.Lookup(name)
				if err != nil {
					return fmt.Errorf("agent-status: %w", err)
				}
				login, ok := adapter.(agent.Login)
				if !ok {
					continue
				}
				stdout, code := run(cmd.Context(), login.StatusCommand())
				signIns = append(signIns, agentSignIn{Name: name, SignIn: login.ParseStatus(stdout, code)})
			}
			return writeDocument(cmd.OutOrStdout(), signIns)
		},
	}
}

// boxAgents reads each agent's sign-in on the box target through the relay,
// shaped for the status report. A box that cannot answer, such as one with no
// smith or no staged blueprint, yields none.
func boxAgents(ctx context.Context, exec connection.Exec, target, box string, now time.Time) []status.AgentLine {
	var out bytes.Buffer
	verb := relay.Verb{Target: target, Box: box, Version: resolveVersion(), Args: []string{"machine", "agent-status"}}
	if err := relay.Send(ctx, connection.New(target, exec), verb, &out, io.Discard); err != nil {
		return nil
	}
	var signIns []agentSignIn
	if err := json.Unmarshal(out.Bytes(), &signIns); err != nil {
		return nil
	}
	lines := make([]status.AgentLine, 0, len(signIns))
	for _, s := range signIns {
		a := agent.Assess(s.Name, s.SignIn, now)
		lines = append(lines, status.AgentLine{
			Name: s.Name, Method: string(s.Method),
			EarliestEnd: s.EarliestEnd, LatestEnd: s.LatestEnd,
			Line: a.Line, Warnings: a.Warnings,
		})
	}
	return lines
}

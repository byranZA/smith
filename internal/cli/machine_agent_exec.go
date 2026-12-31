package cli

import (
	"os"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/misetrust"
	"github.com/spf13/cobra"
)

// stagedLogins reads the selected logins for an on-box command.
type stagedLogins func(cmd *cobra.Command, verb string, args []string) (agent.Logins, error)

// stagedAgentLogins resolves the workspace only for selected repo tools.
func stagedAgentLogins(root string) stagedLogins {
	return func(cmd *cobra.Command, verb string, args []string) (agent.Logins, error) {
		inv := invocation(cmd, verb, args)
		b, err := stagedBlueprintIn(root, inv)
		if err != nil {
			return nil, err
		}
		var logins agent.Logins
		if len(args) == 0 {
			logins = agent.OnBox(b)
		} else {
			login, err := agent.LoginFor(b, args[0])
			if err != nil {
				return nil, reportInvalid(cmd, err)
			}
			logins = agent.Logins{login}
		}
		return logins.InWorkspace(func() (string, error) {
			r, err := stagedResolutionIn(root, inv)
			if err != nil {
				return "", err
			}
			return boxPath(r.Workspace)
		})
	}
}

// agentArgv is what the on-box login and status commands run for cmd: the
// agent under `mise exec` in its directory, as the loop launches it, so a
// stripped non-interactive SSH environment still finds the agent on the
// blueprint's toolchain and gets the blueprint's env. A cmd with no directory
// runs in home, where the box's own mise config applies. With no mise it is the
// agent itself.
func agentArgv(mise, home string, cmd agent.Command) []string {
	argv := append([]string{cmd.Name}, cmd.Args...)
	if mise == "" {
		return argv
	}
	dir := cmd.Dir
	if dir == "" {
		dir = home
	}
	return misetrust.Command(mise, dir, append([]string{"--cd", dir, "exec", "--"}, argv...)...)
}

// systemAgentArgv is agentArgv with the mise and home of this machine.
func systemAgentArgv(cmd agent.Command) []string {
	home, _ := os.UserHomeDir()
	return agentArgv(systemMise(), home, cmd)
}

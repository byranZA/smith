package cli

import (
	"os"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/misetrust"
)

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

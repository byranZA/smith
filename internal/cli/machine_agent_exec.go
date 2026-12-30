package cli

import (
	"os"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/hint"
	"github.com/byranZA/smith/internal/misetrust"
)

// stagedAgentBlueprint reads the staged blueprint with the resolved workspace
// when an agent needs a repo's toolchain.
func stagedAgentBlueprint(root string) stagedResolver {
	return func(inv hint.Invocation) (blueprint.Blueprint, error) {
		b, err := stagedBlueprintIn(root, inv)
		if err != nil {
			return blueprint.Blueprint{}, err
		}
		for _, name := range agent.OnBox(b) {
			if _, ok := b.Tools[name]; ok {
				continue
			}
			r, err := stagedResolutionIn(root, inv)
			if err != nil {
				return blueprint.Blueprint{}, err
			}
			b.Workspace, err = boxPath(r.Workspace)
			return b, err
		}
		return b, nil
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

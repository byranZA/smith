// Package cli is the cobra command surface for smith. It stays thin: each RunE
// parses flags, calls the domain packages, and formats the result. Process
// exit codes are owned here so main can stay a one-liner.
package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/provider"
	"github.com/byranZA/smith/internal/relay"
	"github.com/byranZA/smith/internal/secret"
	"github.com/byranZA/smith/internal/staging"
)

// buildVersion is the smith version a release pipeline injects via
// -ldflags "-X …/internal/cli.buildVersion=<version>". It is a var solely so
// the linker can override it; the "dev" literal is the local-build fallback,
// and resolveVersion turns it into the honest version for every provenance.
var buildVersion = "dev"

// exitError carries a process exit code out of a command's RunE. The command
// has already reported the outcome to the user, so Execute does not print it
// again.
type exitError struct {
	code int
}

// Error implements error.
func (e *exitError) Error() string { return fmt.Sprintf("exit code %d", e.code) }

// Execute runs the smith root command and returns the process exit code. An
// operator interrupt cancels the command rather than killing smith outright, so
// the command still cleans up after itself on the box.
func Execute() int {
	return execute(newRootCmd(), interruptGrace)
}

// The exit codes a staged-config refusal is owed. exitCodes says what each
// means, alongside every other code smith exits with.
const (
	exitStagedBlueprintAbsent    = 4
	exitStagedBlueprintMalformed = 5
)

// codeFromError maps a command error to a process exit code, one of exitCodes.
// An exitError carries its own already-reported code, a refused relay and a
// staged-config refusal carry theirs however deeply they are wrapped, and any
// other error is a general failure.
func codeFromError(err error) int {
	if err == nil {
		return 0
	}
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	fmt.Fprintln(os.Stderr, "smith:", err)

	var refused *relayRefusedError
	if errors.As(err, &refused) {
		return relay.RefusalExitCode
	}

	var absent *staging.AbsentError
	if errors.As(err, &absent) {
		return exitStagedBlueprintAbsent
	}
	var malformed *staging.MalformedError
	if errors.As(err, &malformed) {
		return exitStagedBlueprintMalformed
	}
	return 1
}

// newRootCmd builds the root command tree. Usage and error printing are
// silenced so the cli owns all user-facing output and exit codes.
func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "smith",
		Short: "Provision a fresh VPS and run coding agents on it",
		Long: help("Provision a fresh VPS and run coding agents on it.",
			"With nobody at the terminal smith never waits on a [y/N] question: it takes the answer that changes nothing and prints the command that would.",
			"--yes answers every such question yes, attended or not.",
			"It never answers a secret prompt, and a verb that hands the terminal over still refuses with nobody at one."),
		Version:       resolveVersion(),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	// --relayed-from is what the relay always passes and only the relay
	// passes: hidden, because an operator never types it, and optional,
	// because the operator who SSHed in and ran a verb by hand is not
	// relaying and has nothing to declare. It is compared against this
	// binary's own version below.
	var relayedFrom string
	root.PersistentFlags().StringVar(&relayedFrom, "relayed-from", "", "the version of the smith relaying this command")
	if err := root.PersistentFlags().MarkHidden("relayed-from"); err != nil {
		// The flag was registered on the line above, so a failure here is
		// not a runtime condition but a build that cannot be correct.
		panic(fmt.Sprintf("hide --relayed-from: %v", err))
	}
	root.PersistentFlags().String(relayedBoxFlag, "", "the box as the operator relaying this command named it")
	if err := root.PersistentFlags().MarkHidden(relayedBoxFlag); err != nil {
		panic(fmt.Sprintf("hide --%s: %v", relayedBoxFlag, err))
	}
	addYesFlag(root)
	// Every verb inherits the check, before any of them run: a command line
	// this smith may not mean the same thing by is refused rather than
	// half-understood.
	root.PersistentPreRunE = func(*cobra.Command, []string) error {
		return acceptRelayedFrom(resolveVersion(), relayedFrom)
	}
	machineCmd := newMachineCmd(userConfigHome, connection.System(), connection.SystemDialer(), provider.SystemClock(),
		setupSignIn{stdin: os.Stdin, term: secret.NewStdTerminal(), login: runLoginCommand, status: runStatusCommand})
	machineCmd.AddCommand(newAuthCmd(authWiring{
		home:    userConfigHome,
		ssh:     connection.System(),
		connect: connection.System(),
		version: resolveVersion(),
		skew:    operatorSkew(),
		term:    secret.NewStdTerminal(),
	}))
	root.AddCommand(newBlueprintCmd(userConfigHome), machineCmd, newSessionCmd(sessionWiring{
		box:     stagedBoxConfig,
		home:    userConfigHome,
		root:    staging.Root,
		git:     connection.System(),
		tmux:    connection.System(),
		connect: connection.System(),
		ssh:     connection.System(),
		mise:    connection.System(),
		version: resolveVersion(),
		skew:    operatorSkew(),
		term:    secret.NewStdTerminal(),
	}), newWorkspaceCmd(workspaceWiring{
		blueprint:  stagedBlueprint,
		resolution: stagedResolution,
		home:       userConfigHome,
		command:    connection.System(),
		root:       staging.Root,
		boxHome:    boxHomeDir,
		ssh:        connection.System(),
		version:    resolveVersion(),
		skew:       operatorSkew(),
	}), newInitCmd(userConfigHome, connection.System()), newLoopCmd(systemLoop()), newRepoCmd(userConfigHome, connection.System(), currentDir, secret.NewStdTerminal()), newUpdateCmd(systemUpdate()), newVersionCmd(resolveVersion(), readBuildStamp()), systemTool(), newExitCodesTopic(), newAgentsTopic(), newJSONTopic())
	return root
}

// operatorSkew is the reaction to a refused relay as the operator's own machine
// makes it: their terminal, and the convergence `machine upgrade` runs.
func operatorSkew() skew {
	return skew{
		term:     secret.NewStdTerminal(),
		converge: convergeNamedBox(userConfigHome, connection.System()),
	}
}

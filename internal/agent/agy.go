package agent

// agy is the adapter for Google Antigravity's CLI.
type agy struct{}

// SupportsBuiltinReview reports whether agy can run smith's built-in review prompt.
func (agy) SupportsBuiltinReview() bool { return true }

// Unattended runs agy with an isolated server and auto-approves all tool calls.
func (a agy) Unattended(prompt string, opts Options) Command {
	args := append([]string{"--no-server", "--dangerously-skip-permissions"}, opts.flags("--effort")...)
	return Command{
		Name:       "agy",
		Args:       append(args, "--print", prompt),
		HoldStderr: true,
	}
}

// Interactive starts agy on the operator's terminal with its normal approvals.
func (a agy) Interactive(prompt string, opts Options) Command {
	args := append([]string{"--no-server"}, opts.flags("--effort")...)
	return Command{
		Name:     "agy",
		Args:     append(args, "--prompt-interactive", prompt),
		Attached: true,
	}
}

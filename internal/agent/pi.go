package agent

// pi is the adapter for the pi coding agent.
type pi struct{}

// SupportsBuiltinReview reports whether pi can run smith's built-in review prompt.
func (pi) SupportsBuiltinReview() bool { return false }

// Unattended runs pi in print mode, which processes prompt and exits; pi has
// no approval prompts to bypass.
func (p pi) Unattended(prompt string, opts Options) Command {
	return Command{
		Name: "pi",
		Args: append(opts.flags("--thinking"), "--print", prompt),
	}
}

// Interactive runs pi's own interface on the operator's terminal with prompt
// as its first message.
func (p pi) Interactive(prompt string, opts Options) Command {
	return Command{
		Name:     "pi",
		Args:     append(opts.flags("--thinking"), prompt),
		Attached: true,
	}
}

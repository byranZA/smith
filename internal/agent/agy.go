package agent

import "strings"

// agy is the adapter for Google Antigravity's CLI.
type agy struct{}

// LoginCommand hands the terminal to agy's browser and paste-code flow.
func (agy) LoginCommand() Command {
	return Command{Name: "agy", Args: []string{"login", "--no-browser"}, Attached: true}
}

// LoginFailure returns no diagnostic for agy's uncaptured login dialogue.
func (agy) LoginFailure(string) string { return "" }

// StatusCommand asks agy for its sign-in without making a model request.
func (agy) StatusCommand() Command {
	return Command{Name: "agy", Args: []string{"login", "--status"}}
}

// ParseStatus reads agy's Google OAuth and signed-out messages with their matching exits.
// A Google login reports neither the account nor an end date.
func (agy) ParseStatus(output string, exitCode int) SignIn {
	line := strings.TrimSpace(output)
	if exitCode == 1 && (line == "Error: not signed in; run 'agy login' to sign in" ||
		line == "Error: not signed in; run 'antigravity login' to sign in") {
		return SignIn{Method: MethodNone}
	}
	account, signedIn := strings.CutPrefix(line, "Signed in as ")
	account, google := strings.CutSuffix(account, " (Google OAuth).")
	if exitCode != 0 || !signedIn || !google || account == "" || strings.ContainsAny(account, " \t\r\n") {
		return SignIn{Method: MethodUnreadable}
	}
	return SignIn{Method: MethodLogin, NoEnd: true}
}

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

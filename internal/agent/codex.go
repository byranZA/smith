package agent

import (
	"fmt"
	"strings"
)

// codex is the adapter for OpenAI's Codex CLI.
type codex struct{}

// SupportsBuiltinReview reports whether codex can run smith's built-in review prompt.
func (codex) SupportsBuiltinReview() bool { return true }

// Unattended runs codex exec with --yolo, which bypasses every approval and
// the sandbox, so it asks the operator nothing. Its activity stream, on stderr,
// is held back unless the run fails; its final message, on stdout, is shown.
func (c codex) Unattended(prompt string, opts Options) Command {
	args := append([]string{"exec", "--yolo"}, c.options(opts)...)
	return Command{
		Name:       "codex",
		Args:       append(args, prompt),
		HoldStderr: true,
	}
}

// Interactive runs codex's own interface on the operator's terminal with
// prompt as its first message, leaving approvals to the operator.
func (c codex) Interactive(prompt string, opts Options) Command {
	return Command{
		Name:     "codex",
		Args:     append(c.options(opts), prompt),
		Attached: true,
	}
}

// options are codex's flags for the model and effort opts set, in codex's
// own terms: the model verbatim, and its model_reasoning_effort setting, whose
// scale includes smith's.
func (codex) options(opts Options) []string {
	args := opts.modelFlags()
	if opts.Effort != "" {
		args = append(args, "--config", fmt.Sprintf("model_reasoning_effort=%q", opts.Effort))
	}
	return args
}

// LoginCommand runs codex's own login by device code, which needs no browser
// on the box.
func (codex) LoginCommand() Command {
	return Command{Name: "codex", Args: []string{"login", "--device-auth"}, Attached: true, LoginFailure: codexLoginFailure}
}

// codexDeviceAuthTimeout is what codex prints when no code was ever accepted,
// which is all it shows when device code sign-in is off in ChatGPT.
const codexDeviceAuthTimeout = "device auth timed out"

// codexDeviceAuthOff is the diagnostic for a codex device login that timed
// out: how to enable the setting, and the box-only auth.json fallback.
const codexDeviceAuthOff = `codex login did not finish: codex is still not signed in.
Codex does not say when device code sign-in is turned off in your ChatGPT account, and a code that is never accepted ends this way. To enable it, open https://chatgpt.com/settings/security and turn on "Enable device code sign-in for Codex, Excel, PowerPoint, and Word", then run this again.
Or sign in with an auth.json made for this box alone: run "CODEX_HOME=<dir> codex login" on your machine and place <dir>/auth.json on the box with "mode: once". That makes it an agent credential, not an agent login`

// codexLoginFailure recognises the device login that timed out and explains the
// ChatGPT setting behind it.
func codexLoginFailure(output string) string {
	if strings.Contains(output, codexDeviceAuthTimeout) {
		return codexDeviceAuthOff
	}
	return ""
}

// StatusCommand asks codex for its sign-in.
func (codex) StatusCommand() Command {
	return Command{Name: "codex", Args: []string{"login", "status"}}
}

// ParseStatus reads `codex login status`, whose text names the sign-in and
// whose exit is 0 signed in and 1 not. It reports no end date.
func (codex) ParseStatus(output string, exitCode int) SignIn {
	switch {
	case exitCode == 0 && strings.HasPrefix(output, "Logged in using ChatGPT"):
		return SignIn{Method: MethodLogin, NoEnd: true}
	case exitCode == 0 && strings.HasPrefix(output, "API key configured"):
		return SignIn{Method: MethodStoredKey, NoEnd: true}
	case exitCode == 1 && strings.HasPrefix(output, "Not logged in"):
		return SignIn{Method: MethodNone}
	default:
		return SignIn{Method: MethodUnreadable}
	}
}

package agent

import (
	"encoding/json"
	"time"
)

// claude is the adapter for Anthropic's Claude Code CLI.
type claude struct{}

// SupportsBuiltinReview reports whether claude can run smith's built-in review prompt.
func (claude) SupportsBuiltinReview() bool { return true }

// options requests bypassPermissions with the selected model and effort.
func (claude) options(opts Options) []string {
	return append([]string{"--permission-mode", "bypassPermissions"}, opts.flags("--effort")...)
}

// Unattended runs claude headless with bypassPermissions for work and review.
// Effort passes through to --effort.
func (c claude) Unattended(prompt string, opts Options) Command {
	args := c.options(opts)
	return Command{
		Name: "claude",
		Args: append(args, "--print", prompt),
	}
}

// Interactive runs claude's own interface on the operator's terminal with
// bypassPermissions and prompt as its first message.
func (c claude) Interactive(prompt string, opts Options) Command {
	return Command{
		Name:     "claude",
		Args:     append(c.options(opts), prompt),
		Attached: true,
	}
}

// LoginCommand runs claude's own login, where the operator pastes back a code.
func (claude) LoginCommand() Command {
	return Command{Name: "claude", Args: []string{"auth", "login"}, Attached: true}
}

// StatusCommand asks claude for its sign-in, which spends no model request.
func (claude) StatusCommand() Command {
	return Command{Name: "claude", Args: []string{"auth", "status"}}
}

// ParseStatus reads `claude auth status`: its JSON authMethod and, from
// claude v2.1.318, loginExpiresAt. It exits 0 signed in and 1 not; any other
// exit or output it cannot read is unreadable.
func (claude) ParseStatus(stdout string, exitCode int) SignIn {
	unreadable := SignIn{Method: MethodUnreadable}
	if exitCode != 0 && exitCode != 1 {
		return unreadable
	}
	var doc struct {
		AuthMethod     string `json:"authMethod"`
		LoginExpiresAt string `json:"loginExpiresAt"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		return unreadable
	}
	switch doc.AuthMethod {
	case "claude.ai":
		in := SignIn{Method: MethodLogin}
		if doc.LoginExpiresAt == "" {
			return in
		}
		end, err := time.Parse(time.RFC3339, doc.LoginExpiresAt)
		if err != nil {
			return unreadable
		}
		in.EarliestEnd, in.LatestEnd = end, end
		return in
	case "oauth_token":
		return SignIn{Method: MethodEnvToken, EnvVar: "CLAUDE_CODE_OAUTH_TOKEN"}
	case "api_key":
		return SignIn{Method: MethodEnvKey, EnvVar: "ANTHROPIC_API_KEY"}
	case "none":
		return SignIn{Method: MethodNone}
	default:
		return unreadable
	}
}

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/byranZA/smith/internal/blueprint"
)

// Method is how an agent CLI is signed in, as a fixed token.
type Method string

// The sign-in methods an agent CLI reports.
const (
	// MethodLogin is the CLI's own stored login.
	MethodLogin Method = "login"
	// MethodEnvToken is a token in the environment.
	MethodEnvToken Method = "env_token"
	// MethodEnvKey is an API key in the environment.
	MethodEnvKey Method = "env_key"
	// MethodStoredKey is an API key the CLI itself has stored.
	MethodStoredKey Method = "stored_key"
	// MethodNone is no sign-in at all.
	MethodNone Method = "none"
	// MethodUnreadable is a status the CLI gave that smith could not read.
	MethodUnreadable Method = "unreadable"
)

// SignIn is what an agent CLI says its sign-in is.
type SignIn struct {
	// Method is how the CLI is signed in.
	Method Method `json:"method"`
	// EnvVar names the environment variable in use for an env method.
	EnvVar string `json:"env_var,omitempty"`
	// EarliestEnd and LatestEnd bound when a stored login ends; both are zero
	// when the CLI reports no end.
	EarliestEnd time.Time `json:"earliest_end,omitzero"`
	LatestEnd   time.Time `json:"latest_end,omitzero"`
	// NoEnd is true when the CLI never reports an end date.
	NoEnd bool `json:"no_end,omitempty"`
}

// Login is the optional capability of an Adapter whose CLI has its own
// sign-in. Like the rest of the adapter it builds commands and parses text,
// and never starts a process.
type Login interface {
	// LoginCommand returns the command that runs the CLI's own login attached
	// to the operator's terminal.
	LoginCommand() Command
	// LoginFailure reads everything an unsuccessful login printed and returns
	// the diagnostic that explains it, or "" when the CLI's output has no
	// known cause.
	LoginFailure(output string) string
	// StatusCommand returns the command that asks the CLI for its sign-in.
	StatusCommand() Command
	// ParseStatus reads the status command's stdout and exit code into a sign-in.
	ParseStatus(stdout string, exitCode int) SignIn
}

// LoginCommand runs claude's own login, where the operator pastes back a code.
func (claude) LoginCommand() Command {
	return Command{Name: "claude", Args: []string{"auth", "login"}, Attached: true}
}

// LoginFailure has no diagnostic: claude's login failures have no known cause.
func (claude) LoginFailure(string) string { return "" }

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

// LoginCommand runs codex's own login by device code, which needs no browser
// on the box.
func (codex) LoginCommand() Command {
	return Command{Name: "codex", Args: []string{"login", "--device-auth"}, Attached: true}
}

// codexDeviceAuthTimeout is what codex prints when no code was ever accepted,
// which is all it shows when device code sign-in is off in ChatGPT.
const codexDeviceAuthTimeout = "device auth timed out"

// codexDeviceAuthOff is the diagnostic for a codex device login that timed
// out: how to enable the setting, and the box-only auth.json fallback.
const codexDeviceAuthOff = `codex login did not finish: codex is still not signed in.
Codex does not say when device code sign-in is turned off in your ChatGPT account, and a code that is never accepted ends this way. To enable it, open https://chatgpt.com/settings/security and turn on "Enable device code sign-in for Codex, Excel, PowerPoint, and Word", then run this again.
Or sign in with an auth.json made for this box alone: run "CODEX_HOME=<dir> codex login" on your machine and place <dir>/auth.json on the box with "mode: once". That makes it an agent credential, not an agent login`

// LoginFailure recognises the device login that timed out and explains the
// ChatGPT setting behind it.
func (codex) LoginFailure(output string) string {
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

// expiryWarning is how close a login's latest end warns.
const expiryWarning = 10 * 24 * time.Hour

// Assessment is how a sign-in is shown: the line, and any warnings.
type Assessment struct {
	// Line is the sign-in in one phrase.
	Line string
	// Warnings are what the operator should act on, each one sentence.
	Warnings []string
}

// Assess turns the sign-in of the agent called name into its line and
// warnings at time now. It is the one place that wording lives.
func Assess(name string, s SignIn, now time.Time) Assessment {
	switch s.Method {
	case MethodLogin:
		return assessLogin(name, s, now)
	case MethodEnvToken, MethodEnvKey:
		return Assessment{
			Line:     fmt.Sprintf("using %s from the box env", s.EnvVar),
			Warnings: []string{fmt.Sprintf("%s will use %s from the box env, not a login", name, s.EnvVar)},
		}
	case MethodStoredKey:
		return Assessment{Line: "signed in · using an API key"}
	case MethodNone:
		return Assessment{Line: "not signed in"}
	case MethodUnreadable:
		return Assessment{Line: "sign-in could not be read"}
	default:
		return Assessment{Line: "sign-in could not be read"}
	}
}

// assessLogin assesses a stored login against its end window.
func assessLogin(name string, s SignIn, now time.Time) Assessment {
	const day = "2 Jan"
	if s.NoEnd {
		return Assessment{Line: "signed in · no end date known"}
	}
	if s.LatestEnd.IsZero() {
		return Assessment{Line: "signed in · end unknown, update " + name}
	}
	a := Assessment{}
	switch {
	case s.EarliestEnd.IsZero() || s.EarliestEnd.Format(day) == s.LatestEnd.Format(day):
		a.Line = "signed in · ends " + s.LatestEnd.Format(day)
	default:
		a.Line = fmt.Sprintf("signed in · ends between %s and %s", s.EarliestEnd.Format(day), s.LatestEnd.Format(day))
	}
	if s.LatestEnd.Sub(now) < expiryWarning {
		a.Warnings = []string{fmt.Sprintf("%s's sign-in ends soon (%s); renew it with `smith machine auth <box> %s`", name, s.LatestEnd.Format(day), name)}
	}
	return a
}

// OnBox returns the sorted, de-duplicated agents a blueprint's box-level and
// repo-level tools name whose adapter can sign in.
func OnBox(b blueprint.Blueprint) []string {
	var names []string
	add := func(tools map[string]string) {
		for name := range tools {
			adapter, err := Lookup(name)
			if _, ok := adapter.(Login); err == nil && ok && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	add(b.Tools)
	for _, r := range b.Repos {
		add(r.Tools)
	}
	slices.Sort(names)
	return names
}

// StatusRunner runs an agent's status command, returning its stdout (its stderr
// when stdout is empty) and exit code; a command that cannot run reports -1.
type StatusRunner func(ctx context.Context, cmd Command) (stdout string, exitCode int)

// Status is one agent's sign-in on a box, named.
type Status struct {
	Name string `json:"name"`
	SignIn
}

// NoLoginError reports an agent whose adapter has no login of its own.
type NoLoginError struct {
	Name string
}

// Error describes the agent as one that takes a credential in the box env.
func (e *NoLoginError) Error() string {
	return fmt.Sprintf("%s has no agent login; give it a credential in the box env", e.Name)
}

// NotOnBoxError reports an agent the box's blueprint does not carry.
type NotOnBoxError struct {
	Name string
}

// Error names the agent the box does not carry.
func (e *NotOnBoxError) Error() string {
	return fmt.Sprintf("this box does not carry %s", e.Name)
}

// LoginFor returns the named agent's login when it can sign in and the
// blueprint puts it on the box. The error is an UnknownError, a NoLoginError
// or a NotOnBoxError.
func LoginFor(b blueprint.Blueprint, name string) (Login, error) {
	adapter, err := Lookup(name)
	if err != nil {
		return nil, err
	}
	signer, ok := adapter.(Login)
	if !ok {
		return nil, &NoLoginError{Name: name}
	}
	if !slices.Contains(OnBox(b), name) {
		return nil, &NotOnBoxError{Name: name}
	}
	return signer, nil
}

// Statuses reads the sign-in of each agent the blueprint puts on the box,
// in name order, by running each agent's status command through run.
func Statuses(ctx context.Context, b blueprint.Blueprint, run StatusRunner) ([]Status, error) {
	out := []Status{}
	for _, name := range OnBox(b) {
		signer, err := LoginFor(b, name)
		if err != nil {
			return nil, fmt.Errorf("agent %s: %w", name, err)
		}
		stdout, code := run(ctx, signer.StatusCommand())
		out = append(out, Status{Name: name, SignIn: signer.ParseStatus(stdout, code)})
	}
	return out, nil
}

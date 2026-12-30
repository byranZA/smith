package agent

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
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
	// LoginFailure returns a diagnostic for captured login output, or "" when
	// capture was disabled or the output has no known cause.
	LoginFailure(output string) string
	// StatusCommand returns the command that asks the CLI for its sign-in.
	StatusCommand() Command
	// ParseStatus reads the status command's stdout and exit code into a sign-in.
	ParseStatus(stdout string, exitCode int) SignIn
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

// BoxLogin pairs an agent's login with its declaring repo, empty for box tools.
type BoxLogin struct {
	Name string
	Login
	Repo string
	dir  string
}

// Logins holds selected logins in agent name order.
type Logins []BoxLogin

// OnBox returns the box's logins once each in agent name order.
func OnBox(b blueprint.Blueprint) Logins {
	var logins Logins
	for _, name := range Known() {
		signer, ok := adapters[name].(Login)
		if !ok {
			continue
		}
		if login, found := loginOnBox(b, name, signer); found {
			logins = append(logins, login)
		}
	}
	return logins
}

// LoginFor returns the named agent's login if the box carries it.
func LoginFor(b blueprint.Blueprint, name string) (BoxLogin, error) {
	adapter, err := Lookup(name)
	if err != nil {
		return BoxLogin{}, err
	}
	signer, ok := adapter.(Login)
	if !ok {
		return BoxLogin{}, &NoLoginError{Name: name}
	}
	login, found := loginOnBox(b, name, signer)
	if !found {
		return BoxLogin{}, &NotOnBoxError{Name: name}
	}
	return login, nil
}

// loginOnBox prefers box tools and otherwise uses the first declaring repo.
func loginOnBox(b blueprint.Blueprint, name string, signer Login) (BoxLogin, bool) {
	login := BoxLogin{Name: name, Login: signer}
	if _, ok := b.Tools[name]; ok {
		return login, true
	}
	for _, repo := range b.Repos {
		if _, ok := repo.Tools[name]; ok {
			login.Repo = repo.Name
			return login, true
		}
	}
	return BoxLogin{}, false
}

// InWorkspace sets command directories, resolving the workspace once if any login needs it.
func (logins Logins) InWorkspace(resolve func() (string, error)) (Logins, error) {
	if !slices.ContainsFunc(logins, func(l BoxLogin) bool { return l.Repo != "" }) {
		return logins, nil
	}
	workspace, err := resolve()
	if err != nil {
		return nil, fmt.Errorf("resolve agent workspace: %w", err)
	}
	out := slices.Clone(logins)
	for i, login := range out {
		if login.Repo != "" {
			out[i].dir = filepath.Join(workspace, login.Repo)
		}
	}
	return out, nil
}

// LoginCommand starts the login in the selected toolchain.
func (l BoxLogin) LoginCommand() Command {
	cmd := l.Login.LoginCommand()
	cmd.Dir = l.dir
	return cmd
}

// StatusCommand reads sign-in state in the selected toolchain.
func (l BoxLogin) StatusCommand() Command {
	cmd := l.Login.StatusCommand()
	cmd.Dir = l.dir
	return cmd
}

// Statuses reads each selected agent's sign-in in order through run.
func Statuses(ctx context.Context, logins Logins, run StatusRunner) []Status {
	out := make([]Status, 0, len(logins))
	for _, login := range logins {
		stdout, code := run(ctx, login.StatusCommand())
		out = append(out, Status{Name: login.Name, SignIn: login.ParseStatus(stdout, code)})
	}
	return out
}

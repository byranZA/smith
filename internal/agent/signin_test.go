package agent_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/blueprint"
)

func at(day int) time.Time {
	return time.Date(2026, time.December, day, 12, 0, 0, 0, time.UTC)
}

func TestClaudeParseStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		stdout string
		code   int
		want   agent.SignIn
	}{
		{"stored login with end", `{"loggedIn":true,"authMethod":"claude.ai","loginExpiresAt":"2026-12-19T12:00:00Z"}`, 0,
			agent.SignIn{Method: agent.MethodLogin, EarliestEnd: at(19), LatestEnd: at(19)}},
		{"stored login from an older claude", `{"loggedIn":true,"authMethod":"claude.ai"}`, 0,
			agent.SignIn{Method: agent.MethodLogin}},
		{"oauth token", `{"loggedIn":true,"authMethod":"oauth_token"}`, 0,
			agent.SignIn{Method: agent.MethodEnvToken, EnvVar: "CLAUDE_CODE_OAUTH_TOKEN"}},
		{"api key", `{"loggedIn":true,"authMethod":"api_key"}`, 0,
			agent.SignIn{Method: agent.MethodEnvKey, EnvVar: "ANTHROPIC_API_KEY"}},
		{"not signed in", `{"loggedIn":false,"authMethod":"none"}`, 1,
			agent.SignIn{Method: agent.MethodNone}},
		// Captured from claude 2.1.337 (#827), emails redacted.
		{"captured stored login", `{
  "loggedIn": true,
  "authMethod": "claude.ai",
  "apiProvider": "firstParty",
  "analyticsDisabled": false,
  "projectsDirectory": "/root/.claude/projects",
  "configDirectory": "/root/.claude",
  "loginExpiresAt": "2027-01-03T18:29:28.942Z",
  "consoleProfileSignInOffered": true,
  "email": "REDACTED",
  "orgId": "8cb23909-9f85-420e-8cd2-ca321b7c1fb5",
  "orgName": "REDACTED's Organization",
  "subscriptionType": "max",
  "storedClaudeAiLogin": true,
  "planTier": "max_5x",
  "storedLoginOrganizationUuid": "8cb23909-9f85-420e-8cd2-ca321b7c1fb5"
}`, 0,
			agent.SignIn{Method: agent.MethodLogin, EarliestEnd: time.Date(2027, time.January, 3, 18, 29, 28, 942000000, time.UTC), LatestEnd: time.Date(2027, time.January, 3, 18, 29, 28, 942000000, time.UTC)}},
		{"captured signed out", `{
  "loggedIn": false,
  "authMethod": "none",
  "apiProvider": "firstParty",
  "analyticsDisabled": false,
  "projectsDirectory": "/root/.claude/projects",
  "configDirectory": "/root/.claude",
  "loginExpiresAt": null,
  "consoleProfileSignInOffered": true
}`, 1, agent.SignIn{Method: agent.MethodNone}},
		{"captured api key", `{
  "loggedIn": true,
  "authMethod": "api_key",
  "apiProvider": "firstParty",
  "analyticsDisabled": false,
  "projectsDirectory": "/root/.claude/projects",
  "configDirectory": "/root/.claude",
  "loginExpiresAt": null,
  "consoleProfileSignInOffered": true,
  "apiKeySource": "ANTHROPIC_API_KEY"
}`, 0,
			agent.SignIn{Method: agent.MethodEnvKey, EnvVar: "ANTHROPIC_API_KEY"}},
		{"captured oauth token", `{
  "loggedIn": true,
  "authMethod": "oauth_token",
  "apiProvider": "firstParty",
  "analyticsDisabled": false,
  "projectsDirectory": "/root/.claude/projects",
  "configDirectory": "/root/.claude",
  "loginExpiresAt": null,
  "consoleProfileSignInOffered": true
}`, 0,
			agent.SignIn{Method: agent.MethodEnvToken, EnvVar: "CLAUDE_CODE_OAUTH_TOKEN"}},
		{"failed command", ``, 127, agent.SignIn{Method: agent.MethodUnreadable}},
		{"unreadable output", `not json`, 0, agent.SignIn{Method: agent.MethodUnreadable}},
		{"unknown method", `{"authMethod":"carrier-pigeon"}`, 0, agent.SignIn{Method: agent.MethodUnreadable}},
		{"bad end date", `{"authMethod":"claude.ai","loginExpiresAt":"soon"}`, 0, agent.SignIn{Method: agent.MethodUnreadable}},
	}
	login := loginFor(t, "claude")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := login.ParseStatus(tt.stdout, tt.code); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ParseStatus(%q, %d) = %+v, want %+v", tt.stdout, tt.code, got, tt.want)
			}
		})
	}
}

func TestCodexParseStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		output string
		code   int
		want   agent.SignIn
	}{
		{"chatgpt login", "Logged in using ChatGPT\n", 0, agent.SignIn{Method: agent.MethodLogin, NoEnd: true}},
		{"api key", "API key configured (sk-...abcd)\n", 0, agent.SignIn{Method: agent.MethodStoredKey, NoEnd: true}},
		{"not signed in", "Not logged in\n", 1, agent.SignIn{Method: agent.MethodNone}},
		// Captured from codex-cli 0.174.0 (#827).
		{"captured api key", "API key configured - sk-proj-***XXXXX\nAuthentication is checked when you send a request.\n", 0,
			agent.SignIn{Method: agent.MethodStoredKey, NoEnd: true}},
		{"failed command", "", 127, agent.SignIn{Method: agent.MethodUnreadable}},
		{"empty output", "", 0, agent.SignIn{Method: agent.MethodUnreadable}},
		{"unrecognised output", "hello", 0, agent.SignIn{Method: agent.MethodUnreadable}},
	}
	login := loginFor(t, "codex")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := login.ParseStatus(tt.output, tt.code); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ParseStatus(%q, %d) = %+v, want %+v", tt.output, tt.code, got, tt.want)
			}
		})
	}
}

func TestAgyParseStatus(t *testing.T) {
	t.Parallel()
	const signedIn = "Signed in as operator@example.com (Google OAuth).\n"
	const signedOut = "Error: not signed in; run 'antigravity login' to sign in\n"
	const agySignedOut = "Error: not signed in; run 'agy login' to sign in"
	tests := []struct {
		name   string
		output string
		code   int
		want   agent.SignIn
	}{
		{"Google OAuth", signedIn, 0, agent.SignIn{Method: agent.MethodLogin, NoEnd: true}},
		{"signed out 1.6.1", "  " + signedOut, 1, agent.SignIn{Method: agent.MethodNone}},
		{"signed out 1.6.5", "\t" + agySignedOut + "\r\n", 1, agent.SignIn{Method: agent.MethodNone}},
		{"signed out 1.6.5 with success", agySignedOut, 0, agent.SignIn{Method: agent.MethodUnreadable}},
		{"signed out 1.6.5 with other failure", agySignedOut, 2, agent.SignIn{Method: agent.MethodUnreadable}},
		{"signed out with extra text", agySignedOut + "\nwarning", 1, agent.SignIn{Method: agent.MethodUnreadable}},
		{"unknown method", "Signed in as operator@example.com (Vertex AI).", 0, agent.SignIn{Method: agent.MethodUnreadable}},
		{"success text with failure", signedIn, 1, agent.SignIn{Method: agent.MethodUnreadable}},
		{"signed out text with success", signedOut, 0, agent.SignIn{Method: agent.MethodUnreadable}},
		{"missing executable", "", -1, agent.SignIn{Method: agent.MethodUnreadable}},
		{"invocation error", "unknown flag: --status", 1, agent.SignIn{Method: agent.MethodUnreadable}},
		{"conflicting lines", signedIn + signedIn, 0, agent.SignIn{Method: agent.MethodUnreadable}},
		{"missing account", "Signed in as  (Google OAuth).", 0, agent.SignIn{Method: agent.MethodUnreadable}},
	}
	login := loginFor(t, "agy")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := login.ParseStatus(tt.output, tt.code); got != tt.want {
				t.Errorf("ParseStatus(%q, %d) = %+v, want %+v", tt.output, tt.code, got, tt.want)
			}
		})
	}
}

func TestStatusCommandsRunDetached(t *testing.T) {
	t.Parallel()
	for _, want := range []agent.Command{
		{Name: "agy", Args: []string{"login", "--status"}},
		{Name: "claude", Args: []string{"auth", "status"}},
		{Name: "codex", Args: []string{"login", "status"}},
	} {
		t.Run(want.Name, func(t *testing.T) {
			t.Parallel()
			got := loginFor(t, want.Name).StatusCommand()
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s StatusCommand() = %+v, want %+v", want.Name, got, want)
			}
		})
	}
}

func TestLoginCommandsRunAttached(t *testing.T) {
	t.Parallel()
	for _, want := range []agent.Command{
		{Name: "agy", Args: []string{"login", "--no-browser"}, Attached: true},
		{Name: "claude", Args: []string{"auth", "login"}, Attached: true},
		{Name: "codex", Args: []string{"login", "--device-auth"}, Attached: true},
	} {
		t.Run(want.Name, func(t *testing.T) {
			t.Parallel()
			got := loginFor(t, want.Name).LoginCommand()
			got.LoginFailure = nil
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s LoginCommand() = %+v, want %+v", want.Name, got, want)
			}
		})
	}
}

func TestAssessCodex(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   agent.SignIn
		line string
	}{
		{"chatgpt", agent.SignIn{Method: agent.MethodLogin, NoEnd: true}, "signed in · no end date known"},
		{"api key", agent.SignIn{Method: agent.MethodStoredKey, NoEnd: true}, "signed in · using an API key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := agent.Assess("codex", tt.in, at(10))
			if got.Line != tt.line || len(got.Warnings) != 0 {
				t.Errorf("Assess(codex, %+v) = %+v, want line %q and no warnings", tt.in, got, tt.line)
			}
		})
	}
}

func TestPiHasNoSignIn(t *testing.T) {
	t.Parallel()
	adapter, err := agent.Lookup("pi")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := adapter.(agent.Login); ok {
		t.Error("pi adapter can sign in, want it not to")
	}
}

func TestAssess(t *testing.T) {
	t.Parallel()
	now := at(10)
	tests := []struct {
		name     string
		in       agent.SignIn
		line     string
		warnings []string
	}{
		{"window", agent.SignIn{Method: agent.MethodLogin, EarliestEnd: at(12), LatestEnd: at(28)},
			"signed in · ends between 12 Dec and 28 Dec", nil},
		{"single end", agent.SignIn{Method: agent.MethodLogin, EarliestEnd: at(30), LatestEnd: at(30)},
			"signed in · ends 30 Dec", nil},
		{"no end", agent.SignIn{Method: agent.MethodLogin},
			"signed in · end unknown, update claude", nil},
		{"nine days", agent.SignIn{Method: agent.MethodLogin, EarliestEnd: at(19), LatestEnd: at(19)},
			"signed in · ends 19 Dec",
			[]string{"claude's sign-in ends soon (19 Dec); renew it with `smith machine auth <box> claude`"}},
		{"ten days", agent.SignIn{Method: agent.MethodLogin, EarliestEnd: at(20), LatestEnd: at(20)},
			"signed in · ends 20 Dec", nil},
		{"env token", agent.SignIn{Method: agent.MethodEnvToken, EnvVar: "CLAUDE_CODE_OAUTH_TOKEN"},
			"using CLAUDE_CODE_OAUTH_TOKEN from the box env",
			[]string{"claude will use CLAUDE_CODE_OAUTH_TOKEN from the box env, not a login"}},
		{"env key", agent.SignIn{Method: agent.MethodEnvKey, EnvVar: "ANTHROPIC_API_KEY"},
			"using ANTHROPIC_API_KEY from the box env",
			[]string{"claude will use ANTHROPIC_API_KEY from the box env, not a login"}},
		{"none", agent.SignIn{Method: agent.MethodNone}, "not signed in", nil},
		{"unreadable", agent.SignIn{Method: agent.MethodUnreadable}, "sign-in could not be read", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := agent.Assess("claude", tt.in, now)
			want := agent.Assessment{Line: tt.line, Warnings: tt.warnings}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Assess(claude, %+v) = %+v, want %+v", tt.in, got, want)
			}
		})
	}
}

func TestOnBoxSelectsOneLoginPerAgentInNameOrder(t *testing.T) {
	t.Parallel()
	bp := blueprint.Blueprint{
		Tools: map[string]string{"codex": "latest", "pi": "latest"},
		Repos: []blueprint.Repo{
			{Name: "first", Tools: map[string]string{"codex": "1", "claude": "1"}},
			{Name: "second", Tools: map[string]string{"agy": "1", "claude": "2"}},
		},
	}
	var got []string
	for _, login := range agent.OnBox(bp) {
		got = append(got, login.Name+":"+login.Repo)
	}
	if want := []string{"agy:second", "claude:first", "codex:"}; !reflect.DeepEqual(got, want) {
		t.Errorf("OnBox(%+v) = %v, want %v", bp, got, want)
	}
}

func TestSelectedLoginsResolveWorkspaceOnceForRepoCommands(t *testing.T) {
	t.Parallel()
	bp := blueprint.Blueprint{
		Tools: map[string]string{"codex": "latest"},
		Repos: []blueprint.Repo{
			{Name: "first", Tools: map[string]string{"codex": "1", "claude": "1"}},
			{Name: "second", Tools: map[string]string{"agy": "1", "claude": "2"}},
		},
	}
	calls := 0
	logins, err := agent.OnBox(bp).InWorkspace(func() (string, error) {
		calls++
		return "/code", nil
	})
	if err != nil || calls != 1 {
		t.Fatalf("InWorkspace = %v, %d resolutions, want success with one resolution", err, calls)
	}
	var got []string
	for _, login := range logins {
		got = append(got, login.LoginCommand().Dir, login.StatusCommand().Dir)
	}
	if want := []string{"/code/second", "/code/second", "/code/first", "/code/first", "", ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("selected command directories = %q, want %q", got, want)
	}
}

func TestOnBox(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		bp   blueprint.Blueprint
		want []string
	}{
		{"box level", blueprint.Blueprint{Tools: map[string]string{"claude": "latest"}}, []string{"claude"}},
		{"repo level", blueprint.Blueprint{Repos: []blueprint.Repo{{Tools: map[string]string{"claude": "latest"}}}}, []string{"claude"}},
		{"both levels once", blueprint.Blueprint{
			Tools: map[string]string{"claude": "latest"},
			Repos: []blueprint.Repo{{Tools: map[string]string{"claude": "1"}}, {Tools: map[string]string{"claude": "2"}}}}, []string{"claude"}},
		{"pi left out", blueprint.Blueprint{Tools: map[string]string{"pi": "latest"}}, nil},
		{"non-agent tool left out", blueprint.Blueprint{Tools: map[string]string{"gh": "latest"}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got []string
			for _, login := range agent.OnBox(tt.bp) {
				got = append(got, login.Name)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("OnBox(%+v) = %v, want %v", tt.bp, got, tt.want)
			}
		})
	}
}

func TestLoginForRejectsAgentsThatCannotSignInOrAreOffTheBox(t *testing.T) {
	t.Parallel()
	bp := blueprint.Blueprint{Tools: map[string]string{"claude": "latest", "pi": "latest"}}
	var unknown *agent.UnknownError
	var noLogin *agent.NoLoginError
	var offBox *agent.NotOnBoxError
	tests := []struct {
		name  string
		agent string
		as    any
		want  string
	}{
		{"unknown agent", "nope", &unknown, ""},
		{"agent without login", "pi", &noLogin, "pi has no agent login; give it a credential in the box env"},
		{"agent not in blueprint", "codex", &offBox, "this box does not carry codex"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := agent.LoginFor(bp, tt.agent)
			if err == nil || !errors.As(err, tt.as) {
				t.Fatalf("LoginFor(%q) error = %v, want kind %T", tt.agent, err, tt.as)
			}
			if tt.want != "" && err.Error() != tt.want {
				t.Errorf("LoginFor(%q) error = %q, want %q", tt.agent, err.Error(), tt.want)
			}
		})
	}
	if signer, err := agent.LoginFor(bp, "claude"); err != nil || signer.Login == nil {
		t.Errorf("LoginFor(claude) = %v, %v, want a login", signer, err)
	}
}

func TestStatusesReadsEachAgentOnTheBoxInNameOrder(t *testing.T) {
	t.Parallel()
	bp := blueprint.Blueprint{Tools: map[string]string{"codex": "latest", "claude": "latest", "pi": "latest"}}
	run := func(_ context.Context, cmd agent.Command) (string, int) {
		if cmd.Name == "claude" {
			return `{"authMethod":"none"}`, 1
		}
		return "", -1
	}
	got := agent.Statuses(t.Context(), agent.OnBox(bp), run)
	want := []agent.Status{
		{Name: "claude", SignIn: agent.SignIn{Method: agent.MethodNone}},
		{Name: "codex", SignIn: agent.SignIn{Method: agent.MethodUnreadable}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Statuses = %+v, want %+v", got, want)
	}
}

func TestCodexLoginFailureExplainsDeviceCodeSetting(t *testing.T) {
	t.Parallel()
	diagnose := loginFor(t, "codex").LoginCommand().LoginFailure
	if diagnose == nil {
		t.Fatal("codex LoginCommand().LoginFailure = nil, want a device login diagnostic")
	}
	got := diagnose("waiting...\nError: device auth timed out after 15 minutes\n")
	for _, want := range []string{
		"codex login did not finish: codex is still not signed in.",
		"https://chatgpt.com/settings/security",
		"CODEX_HOME=<dir> codex login",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("LoginFailure() = %q, want it to contain %q", got, want)
		}
	}
}

func TestCodexLoginFailureOtherOutputHasNoDiagnostic(t *testing.T) {
	t.Parallel()
	if got := loginFor(t, "codex").LoginCommand().LoginFailure("network unreachable"); got != "" {
		t.Errorf("LoginFailure() = %q, want empty", got)
	}
}

func TestLoginsWithoutDiagnosticsLeaveOutputOnTheTerminal(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"claude", "agy"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := loginFor(t, name).LoginCommand().LoginFailure; got != nil {
				t.Errorf("%s LoginCommand().LoginFailure = %p, want nil", name, got)
			}
		})
	}
}

func loginFor(t *testing.T, name string) agent.Login {
	t.Helper()
	adapter, err := agent.Lookup(name)
	if err != nil {
		t.Fatal(err)
	}
	login, ok := adapter.(agent.Login)
	if !ok {
		t.Fatalf("%s adapter has no sign-in capability", name)
	}
	return login
}

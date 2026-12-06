package agent_test

import (
	"reflect"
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
		{"failed command", ``, 127, agent.SignIn{Method: agent.MethodUnreadable}},
		{"unreadable output", `not json`, 0, agent.SignIn{Method: agent.MethodUnreadable}},
		{"unknown method", `{"authMethod":"carrier-pigeon"}`, 0, agent.SignIn{Method: agent.MethodUnreadable}},
		{"bad end date", `{"authMethod":"claude.ai","loginExpiresAt":"soon"}`, 0, agent.SignIn{Method: agent.MethodUnreadable}},
	}
	adapter, err := agent.Lookup("claude")
	if err != nil {
		t.Fatal(err)
	}
	login, ok := adapter.(agent.Login)
	if !ok {
		t.Fatal("claude adapter has no sign-in capability")
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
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
		{"failed command", "", 127, agent.SignIn{Method: agent.MethodUnreadable}},
		{"empty output", "", 0, agent.SignIn{Method: agent.MethodUnreadable}},
		{"unrecognised output", "hello", 0, agent.SignIn{Method: agent.MethodUnreadable}},
	}
	adapter, err := agent.Lookup("codex")
	if err != nil {
		t.Fatal(err)
	}
	login, ok := adapter.(agent.Login)
	if !ok {
		t.Fatal("codex adapter has no sign-in capability")
	}
	if got := login.StatusCommand(); got.Name != "codex" || !reflect.DeepEqual(got.Args, []string{"login", "status"}) {
		t.Errorf("StatusCommand() = %+v", got)
	}
	if got := login.LoginCommand(); !got.Attached || !reflect.DeepEqual(got.Args, []string{"login", "--device-auth"}) {
		t.Errorf("LoginCommand() = %+v", got)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := login.ParseStatus(tt.output, tt.code); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ParseStatus(%q, %d) = %+v, want %+v", tt.output, tt.code, got, tt.want)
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
			got := agent.Assess("codex", tt.in, at(10))
			if got.Line != tt.line || len(got.Warnings) != 0 {
				t.Errorf("Assess(codex, %+v) = %+v, want line %q and no warnings", tt.in, got, tt.line)
			}
		})
	}
}

func TestOnBoxCountsCodex(t *testing.T) {
	t.Parallel()
	bp := blueprint.Blueprint{Tools: map[string]string{"codex": "latest"}, Repos: []blueprint.Repo{{Tools: map[string]string{"claude": "1"}}}}
	if got, want := agent.OnBox(bp), []string{"claude", "codex"}; !reflect.DeepEqual(got, want) {
		t.Errorf("OnBox = %v, want %v", got, want)
	}
}

func TestClaudeSignInCommands(t *testing.T) {
	t.Parallel()
	adapter, _ := agent.Lookup("claude")
	login := adapter.(agent.Login)
	if got := login.StatusCommand(); got.Name != "claude" || !reflect.DeepEqual(got.Args, []string{"auth", "status"}) {
		t.Errorf("StatusCommand() = %+v, want claude auth status", got)
	}
	got := login.LoginCommand()
	if got.Name != "claude" || !reflect.DeepEqual(got.Args, []string{"auth", "login"}) || !got.Attached {
		t.Errorf("LoginCommand() = %+v, want attached claude auth login", got)
	}
}

func TestPiHasNoSignIn(t *testing.T) {
	t.Parallel()
	adapter, _ := agent.Lookup("pi")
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
			got := agent.Assess("claude", tt.in, now)
			want := agent.Assessment{Line: tt.line, Warnings: tt.warnings}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Assess(claude, %+v) = %+v, want %+v", tt.in, got, want)
			}
		})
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
			if got := agent.OnBox(tt.bp); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("OnBox(%+v) = %v, want %v", tt.bp, got, tt.want)
			}
		})
	}
}

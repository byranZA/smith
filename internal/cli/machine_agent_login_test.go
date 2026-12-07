package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/hint"
)

// loginOutput is what the fake login prints; tests that set it run serially.
var loginOutput string

// loginBox runs the on-box agent-login verb against a box carrying claude and pi,
// whose login exits loginCode and whose status then answers statusJSON.
func loginBox(t *testing.T, loginCode int, statusJSON string, args ...string) (stdout, stderr string, ran []string, code int) {
	t.Helper()
	return loginBoxWith(t, map[string]string{"claude": "latest", "codex": "latest", "pi": "latest"}, loginCode, statusJSON, args...)
}

// loginBoxWith is loginBox for a box carrying the given tools.
func loginBoxWith(t *testing.T, tools map[string]string, loginCode int, statusJSON string, args ...string) (stdout, stderr string, ran []string, code int) {
	t.Helper()
	staged := func(hint.Invocation) (blueprint.Blueprint, error) {
		return blueprint.Blueprint{Tools: tools}, nil
	}
	login := func(_ context.Context, c agent.Command) (string, int) {
		ran = append(ran, "login "+c.Name+" "+strings.Join(c.Args, " "))
		return loginOutput, loginCode
	}
	status := func(_ context.Context, c agent.Command) (string, int) {
		ran = append(ran, "status "+c.Name+" "+strings.Join(c.Args, " "))
		return statusJSON, 0
	}
	cmd := newAgentLoginCmd(staged, login, status)
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs(args)
	code = codeFromError(cmd.ExecuteContext(context.Background()))
	return out.String(), errBuf.String(), ran, code
}

func TestAgentLoginRunsClaudeLoginThenPrintsItsSignIn(t *testing.T) {
	t.Parallel()
	stdout, stderr, ran, code := loginBox(t, 0, `{"authMethod":"claude.ai","loginExpiresAt":"2030-03-04T00:00:00Z"}`, "claude")

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if want := []string{"login claude auth login", "status claude auth status"}; strings.Join(ran, "|") != strings.Join(want, "|") {
		t.Errorf("ran %v, want %v", ran, want)
	}
	if want := "claude: signed in · ends 4 Mar\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestAgentLoginWarnsWhenAnEnvCredentialTakesPrecedence(t *testing.T) {
	t.Parallel()
	stdout, stderr, _, code := loginBox(t, 0, `{"authMethod":"api_key"}`, "claude")

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if want := "claude: using ANTHROPIC_API_KEY from the box env\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if want := "warning: claude will use ANTHROPIC_API_KEY from the box env, not a login\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestAgentLoginThatFailsExitsNonZeroSayingStillNotSignedIn(t *testing.T) {
	t.Parallel()
	_, stderr, ran, code := loginBox(t, 1, `{"authMethod":"claude.ai"}`, "claude")

	if code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	if want := "claude login did not finish: claude is still not signed in\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if len(ran) != 1 {
		t.Errorf("ran %v, want only the login", ran)
	}
}

func TestAgentLoginRefusesPiAsHavingNoLogin(t *testing.T) {
	t.Parallel()
	_, stderr, ran, code := loginBox(t, 0, ``, "pi")

	if code != 1 || len(ran) != 0 {
		t.Errorf("exit = %d, ran %v, want 1 and nothing run", code, ran)
	}
	if want := "pi has no agent login; give it a credential in the box env\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestAgentLoginRefusesAnUnknownAgentListingTheKnownOnes(t *testing.T) {
	t.Parallel()
	_, stderr, ran, code := loginBox(t, 0, ``, "gemini")

	if code != 1 || len(ran) != 0 {
		t.Errorf("exit = %d, ran %v, want 1 and nothing run", code, ran)
	}
	if !strings.HasPrefix(stderr, `unknown agent "gemini": known agents are `) {
		t.Errorf("stderr = %q, want the known agents listed", stderr)
	}
}

func TestAgentLoginRefusesAnAgentTheBoxDoesNotCarry(t *testing.T) {
	t.Parallel()
	_, stderr, ran, code := loginBoxWith(t, map[string]string{"claude": "latest"}, 0, ``, "codex")

	if code != 1 || len(ran) != 0 {
		t.Errorf("exit = %d, ran %v, want 1 and nothing run", code, ran)
	}
	if want := "this box does not carry codex\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestAgentLoginRunsCodexDeviceLoginThenPrintsItsSignIn(t *testing.T) {
	loginOutput = ""
	stdout, stderr, ran, code := loginBox(t, 0, "Logged in using ChatGPT", "codex")

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if want := []string{"login codex login --device-auth", "status codex login status"}; strings.Join(ran, "|") != strings.Join(want, "|") {
		t.Errorf("ran %v, want %v", ran, want)
	}
	if want := "codex: signed in\n"; !strings.HasPrefix(stdout, "codex: ") {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestAgentLoginNamesTheSettingAndFallbackWhenCodexDeviceAuthTimesOut(t *testing.T) {
	loginOutput = "Error logging in: device auth timed out after 15 minutes\n"
	t.Cleanup(func() { loginOutput = "" })
	_, stderr, _, code := loginBox(t, 1, ``, "codex")

	if code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	for _, want := range []string{"codex is still not signed in", `https://chatgpt.com/settings/security`, `Enable device code sign-in for Codex, Excel, PowerPoint, and Word`, `CODEX_HOME=<dir> codex login`, "mode: once"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
}

func TestAgentLoginThatFailsOtherwiseForCodexJustSaysStillNotSignedIn(t *testing.T) {
	loginOutput = "Error logging in: boom\n"
	t.Cleanup(func() { loginOutput = "" })
	_, stderr, _, code := loginBox(t, 1, ``, "codex")

	if want := "codex login did not finish: codex is still not signed in\n"; code != 1 || stderr != want {
		t.Errorf("exit = %d, stderr = %q, want 1 and %q", code, stderr, want)
	}
}

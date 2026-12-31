package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/provider"
	"github.com/byranZA/smith/internal/staging"
)

// loginOutput is what the fake login prints; tests that set it run serially.
var loginOutput string

// loginBox runs agent-login on a box with claude, codex and pi.
func loginBox(t *testing.T, loginCode int, statusJSON string, args ...string) (stdout, stderr string, ran []string, code int) {
	t.Helper()
	return loginBoxWith(t, "tools: {claude: latest, codex: latest, pi: latest}", loginCode, statusJSON, args...)
}

// loginBoxWith is loginBox for a box carrying the given tools.
func loginBoxWith(t *testing.T, document string, loginCode int, statusJSON string, args ...string) (stdout, stderr string, ran []string, code int) {
	t.Helper()
	staged := stagedAgentLogins(stageBox(t, document, nil))
	login := func(_ context.Context, c agent.Command) (string, int) {
		ran = append(ran, "login "+c.Name+" "+strings.Join(c.Args, " "))
		return loginOutput, loginCode
	}
	status := func(_ context.Context, c agent.Command) (string, int) {
		ran = append(ran, "status "+c.Name+" "+strings.Join(c.Args, " "))
		return statusJSON, 0
	}
	cmd := newAgentLoginCmd(staged, login, status, &scriptedTerminal{attended: true}, provider.SystemClock())
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs(args)
	code = codeFromError(cmd.ExecuteContext(t.Context()))
	return out.String(), errBuf.String(), ran, code
}

func TestExplicitBoxLoginIgnoresUnrelatedRepoWithoutStagedResolution(t *testing.T) {
	t.Parallel()
	root := stageBox(t, `tools: {agy: latest}
repos:
  - url: https://forge.test/project.git
    tools: {codex: latest}
`, nil)
	var ran []string
	run := func(_ context.Context, c agent.Command) (string, int) {
		ran = append(ran, c.Name+" "+strings.Join(c.Args, " ")+" dir="+c.Dir)
		return "Signed in as operator@example.com (Google OAuth).", 0
	}
	cmd := newAgentLoginCmd(stagedAgentLogins(root), run, run, &scriptedTerminal{attended: true}, provider.SystemClock())
	cmd.SetArgs([]string{"agy"})
	cmd.SetOut(io.Discard)
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"agy login --no-browser dir=", "agy login --status dir="}; !reflect.DeepEqual(ran, want) {
		t.Errorf("agent-login agy ran %q, want %q", ran, want)
	}
}

func TestSelectedRepoLoginRequiresStagedResolutionBeforeRunningCommands(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		args []string
	}{
		{"explicit", []string{"codex"}},
		{"bulk", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := stageBox(t, `tools: {agy: latest}
repos:
  - url: https://forge.test/project.git
    tools: {codex: latest}
`, nil)
			run := func(_ context.Context, c agent.Command) (string, int) {
				t.Fatalf("agent-login %v ran %+v without a staged resolution", tt.args, c)
				return "", -1
			}
			cmd := newAgentLoginCmd(stagedAgentLogins(root), run, run, &scriptedTerminal{attended: true}, provider.SystemClock())
			cmd.SetArgs(tt.args)
			cmd.SilenceErrors = true
			err := cmd.ExecuteContext(t.Context())
			var absent *staging.AbsentError
			if !errors.As(err, &absent) {
				t.Errorf("agent-login %v error = %v, want missing staged resolution", tt.args, err)
			}
		})
	}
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

func TestAgentLoginRenewsAgyLoginBeforeCheckingStatus(t *testing.T) {
	t.Parallel()
	stdout, stderr, ran, code := loginBoxWith(t, "tools: {agy: latest}", 0, "Signed in as operator@example.com (Google OAuth).\n", "agy")
	if code != 0 || stderr != "" {
		t.Fatalf("agent-login agy exited %d with stderr %q, want 0 and no warnings", code, stderr)
	}
	if want := []string{"login agy login --no-browser", "status agy login --status"}; !reflect.DeepEqual(ran, want) {
		t.Errorf("agent-login agy ran %v, want %v", ran, want)
	}
	if want := "agy: signed in · no end date known\n"; stdout != want {
		t.Errorf("agent-login agy stdout = %q, want %q", stdout, want)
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
	for _, name := range []string{"codex", "agy"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, stderr, ran, code := loginBoxWith(t, "tools: {claude: latest}", 0, "", name)
			if want := "this box does not carry " + name + "\n"; code != 1 || len(ran) != 0 || stderr != want {
				t.Errorf("agent-login %s = exit %d, ran %v, stderr %q, want 1, no commands and %q", name, code, ran, stderr, want)
			}
		})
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

// answersTerminal answers each prompt with the next canned line.
type answersTerminal struct {
	attended bool
	answers  []string
	prompts  []string
}

func (a *answersTerminal) Attended() bool { return a.attended }

func (a *answersTerminal) ReadLine(prompt string) (string, error) {
	a.prompts = append(a.prompts, prompt)
	if len(a.answers) == 0 {
		return "", io.EOF
	}
	answer := a.answers[0]
	a.answers = a.answers[1:]
	return answer, nil
}

// offerBox runs agent-login with no agent on a box with claude and codex.
func offerBox(t *testing.T, term *answersTerminal, statuses map[string]string) (stdout string, ran []string, code int) {
	t.Helper()
	staged := stagedAgentLogins(stageBox(t, "tools: {claude: latest, codex: latest}", nil))
	login := func(_ context.Context, c agent.Command) (string, int) {
		ran = append(ran, "login "+c.Name)
		return "", 0
	}
	status := func(_ context.Context, c agent.Command) (string, int) {
		ran = append(ran, "status "+c.Name)
		if strings.HasPrefix(statuses[c.Name], "Not logged in") {
			return statuses[c.Name], 1
		}
		return statuses[c.Name], 0
	}
	cmd := newAgentLoginCmd(staged, login, status, term, provider.SystemClock())
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs(nil)
	code = codeFromError(cmd.ExecuteContext(t.Context()))
	return out.String(), ran, code
}

const (
	claudeSignedIn  = `{"authMethod":"claude.ai"}`
	claudeSignedOut = `{"authMethod":"none"}`
	codexSignedOut  = "Not logged in"
)

func TestAgentLoginWithNoAgentOffersOnlyTheAgentsNotSignedIn(t *testing.T) {
	t.Parallel()
	term := &answersTerminal{attended: true, answers: []string{"y"}}

	stdout, ran, code := offerBox(t, term, map[string]string{"claude": claudeSignedIn, "codex": codexSignedOut})

	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if want := "claude: signed in · end unknown, update claude\ncodex: not signed in\n"; !strings.HasPrefix(stdout, want) {
		t.Errorf("stdout = %q, want it to start with %q", stdout, want)
	}
	if want := []string{"Sign codex in now? [y/N] "}; !reflect.DeepEqual(term.prompts, want) {
		t.Errorf("prompts = %q, want %q", term.prompts, want)
	}
	if want := []string{"status claude", "status codex", "login codex", "status codex"}; !reflect.DeepEqual(ran, want) {
		t.Errorf("ran %v, want %v", ran, want)
	}
}

func TestAgentLoginWithNoAgentMovesOnWhenAnOfferIsDeclined(t *testing.T) {
	t.Parallel()
	term := &answersTerminal{attended: true, answers: []string{"n", "y"}}

	_, ran, code := offerBox(t, term, map[string]string{"claude": claudeSignedOut, "codex": codexSignedOut})

	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if want := []string{"status claude", "status codex", "login codex", "status codex"}; !reflect.DeepEqual(ran, want) {
		t.Errorf("ran %v, want %v", ran, want)
	}
}

func TestAgentLoginWithNoAgentAndEveryAgentSignedInRunsNoLogin(t *testing.T) {
	t.Parallel()
	term := &answersTerminal{attended: true}

	_, ran, code := offerBox(t, term, map[string]string{"claude": claudeSignedIn, "codex": "Logged in using ChatGPT"})

	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if want := []string{"status claude", "status codex"}; !reflect.DeepEqual(ran, want) {
		t.Errorf("ran %v, want %v", ran, want)
	}
	if len(term.prompts) != 0 {
		t.Errorf("prompts = %q, want none", term.prompts)
	}
}

func TestAgentLoginWithNoAgentAndNoTerminalIsAUsageError(t *testing.T) {
	t.Parallel()
	_, ran, code := offerBox(t, &answersTerminal{}, map[string]string{"claude": claudeSignedOut})

	if code != 1 || len(ran) != 0 {
		t.Errorf("exit = %d, ran %v, want 1 and nothing run", code, ran)
	}
}

func TestAgentLoginWithANamedAgentAndNoTerminalIsAUsageError(t *testing.T) {
	t.Parallel()
	var ran []string
	staged := stagedAgentLogins(stageBox(t, "tools: {claude: latest}", nil))
	run := func(_ context.Context, c agent.Command) (string, int) {
		ran = append(ran, c.Name)
		return "", 0
	}
	cmd := newAgentLoginCmd(staged, run, run, &scriptedTerminal{attended: false}, provider.SystemClock())
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{"claude"})
	code := codeFromError(cmd.ExecuteContext(t.Context()))

	if code != 1 || len(ran) != 0 {
		t.Errorf("exit = %d, ran %v, want 1 and nothing run", code, ran)
	}
}

func TestAgentLoginOffersAgyOnceOnlyForRecognisedSignOut(t *testing.T) {
	t.Parallel()
	const signedOut = "Error: not signed in; run 'antigravity login' to sign in"
	for _, tt := range []struct {
		name, status string
		exit         int
		want         string
		prompts      []string
	}{
		{"declined", signedOut, 1, "agy: not signed in\nsign agy in later: smith machine auth dev agy\n", []string{"Sign agy in now? [y/N] "}},
		{"declined 1.6.5", "Error: not signed in; run 'agy login' to sign in\n", 1, "agy: not signed in\nsign agy in later: smith machine auth dev agy\n", []string{"Sign agy in now? [y/N] "}},
		{"signed in", "Signed in as operator@example.com (Google OAuth).", 0, "agy: signed in · no end date known\n", nil},
		{"unfamiliar", "Signed in as operator@example.com (Vertex AI).", 0, "agy: sign-in could not be read\n", nil},
		{"contradictory", signedOut, 0, "agy: sign-in could not be read\n", nil},
		{"unavailable", "", -1, "agy: sign-in could not be read\n", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			staged := stagedAgentLogins(stageBox(t, `tools: {agy: latest}
repos:
  - url: https://forge.test/project.git
    tools: {agy: latest}
`, nil))
			var ran []string
			status := func(_ context.Context, c agent.Command) (string, int) {
				ran = append(ran, c.Name+" "+strings.Join(c.Args, " "))
				return tt.status, tt.exit
			}
			login := func(context.Context, agent.Command) (string, int) {
				t.Fatal("unexpected agy login")
				return "", 1
			}
			term := &answersTerminal{attended: true, answers: []string{"n"}}
			cmd := newAgentLoginCmd(staged, login, status, term, provider.SystemClock())
			cmd.Flags().String(relayedBoxFlag, "", "")
			cmd.SetArgs([]string{"--" + relayedBoxFlag, "dev"})
			var out bytes.Buffer
			cmd.SetOut(&out)
			if err := cmd.ExecuteContext(t.Context()); err != nil {
				t.Fatalf("agent-login: %v", err)
			}
			if want := []string{"agy login --status"}; !reflect.DeepEqual(ran, want) {
				t.Errorf("agent-login ran %v, want %v", ran, want)
			}
			if !reflect.DeepEqual(term.prompts, tt.prompts) {
				t.Errorf("agent-login prompts = %q, want %q", term.prompts, tt.prompts)
			}
			if out.String() != tt.want {
				t.Errorf("agent-login stdout = %q, want %q", out.String(), tt.want)
			}
		})
	}
}

func TestAgentLoginOfferNamesTheAuthCommandForADeclinedAgent(t *testing.T) {
	t.Parallel()
	staged := stagedAgentLogins(stageBox(t, "tools: {codex: latest}", nil))
	status := func(context.Context, agent.Command) (string, int) { return codexSignedOut, 1 }
	login := func(context.Context, agent.Command) (string, int) { return "", 1 }
	for _, answer := range []string{"n", "y"} {
		cmd := newAgentLoginCmd(staged, login, status, &answersTerminal{attended: true, answers: []string{answer}}, provider.SystemClock())
		cmd.Flags().String(relayedBoxFlag, "", "")
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs([]string{"--" + relayedBoxFlag, "dev"})

		code := codeFromError(cmd.ExecuteContext(t.Context()))

		if code != 0 || !strings.Contains(out.String(), "sign codex in later: smith machine auth dev codex\n") {
			t.Errorf("answer %q: exit = %d, stdout = %q, want 0 and the auth command for codex", answer, code, out.String())
		}
	}
}

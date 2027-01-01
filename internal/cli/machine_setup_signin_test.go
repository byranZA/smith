package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/provider"
)

const agentsBothOut = `[{"name":"claude","method":"none"},{"name":"codex","method":"login","no_end":true}]`

// runSetupSigningIn runs `machine setup` for a box answering with the given agent status, on a terminal or not.
func runSetupSigningIn(t *testing.T, attended bool, agentStatus string) (stdout, stderr string, box *setupSSH, code int) {
	t.Helper()
	return runSetupSigningInBox(t, &scriptedTerminal{attended: attended}, &setupSSH{agentStatus: agentStatus})
}

// runSetupSigningInBox is runSetupSigningIn against a box the test has shaped.
func runSetupSigningInBox(t *testing.T, term terminal, box *setupSSH) (stdout, stderr string, _ *setupSSH, code int) {
	t.Helper()
	dir := t.TempDir()
	cmd := newSetupCmd(
		func() (config.Home, error) { return config.NewHome(dir), nil },
		box,
		setupSignIn{term: term},
		provider.SystemClock(),
	)
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{"--smith-version", "0.2.0", "--name", "dev", "root@203.0.113.10"})
	code = codeFromError(cmd.Execute())
	return out.String(), errBuf.String(), box, code
}

func TestSetupWarnsOfAgentAuthorityWithoutPrompting(t *testing.T) {
	t.Parallel()
	const want = "warning: interactive and unattended agents request maximum permissions. They can use passwordless sudo and reach other repos and provisioned secrets on the box. Use a dedicated box with scoped credentials.\n"
	for _, tt := range []struct {
		name     string
		attended bool
		status   string
	}{
		{"terminal with login offer", true, agentsBothOut},
		{"terminal without login offer", true, "[]"},
		{"no terminal", false, agentsBothOut},
		{"no terminal or login agent", false, "[]"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			term := &scriptedTerminal{attended: tt.attended}
			_, stderr, _, code := runSetupSigningInBox(t, term, &setupSSH{agentStatus: tt.status})
			if code != 0 || term.asked || strings.Count(stderr, want) != 1 {
				t.Errorf("setup exit = %d, prompt = %q, stderr = %q, want exit 0, no prompt and one %q", code, term.question, stderr, want)
			}
		})
	}
}

func TestSetupOnATerminalHandsItToTheBoxOfferWhenAnAgentIsNotSignedIn(t *testing.T) {
	_, stderr, execer, code := runSetupSigningIn(t, true, agentsBothOut)

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	logins := execer.logins()
	if len(logins) != 1 || !strings.Contains(logins[0], "'machine' 'agent-login'") || strings.Contains(logins[0], "'agent-login' '") {
		t.Errorf("logins = %q, want one agent-login with no agent named", logins)
	}
}

func TestSetupWithNoTerminalListsSignInsAndNamesTheAuthCommandPerMissingAgent(t *testing.T) {
	stdout, stderr, execer, code := runSetupSigningIn(t, false, agentsBothOut)

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if len(execer.logins()) != 0 {
		t.Errorf("logins %v, want the terminal never handed over", execer.logins())
	}
	for _, want := range []string{"claude: not signed in\n", "codex: signed in", "smith machine auth dev claude\n"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if strings.Contains(stdout, "machine auth dev codex") {
		t.Errorf("stdout = %q, want no command for the agent already signed in", stdout)
	}
}

func signedOutAgy165OnBoxAndRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir+":/bin")
	const mise = `#!/bin/sh
test "$1" = --cd && test "$2" = "$HOME" || exit 2
shift 4
exec "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "mise"), []byte(mise), 0o700); err != nil {
		t.Fatal(err)
	}
	const script = `#!/bin/sh
test "$*" = "login --status" || exit 2
echo "Error: not signed in; run 'agy login' to sign in" >&2
exit 1
`
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	staged := stagedAgentLogins(stageBox(t, `tools: {agy: latest}
repos:
  - url: https://forge.test/project.git
    tools: {agy: latest}
`, nil))
	return agySetupStatus(t, staged, runStatusCommand)
}

func TestSetupOnATerminalOffersLoginOnceForAgy165SignedOutOnBoxAndRepo(t *testing.T) {
	response := signedOutAgy165OnBoxAndRepo(t)
	stdout, stderr, box, code := runSetupSigningIn(t, true, response)
	if code != 0 || len(box.logins()) != 1 || strings.Contains(stdout, "smith machine auth dev agy") {
		t.Errorf("terminal setup = (%q, %q, %v, %d), want one login offer and success", stdout, stderr, box.logins(), code)
	}
}

func TestUnattendedSetupNamesTheAuthCommandForAgy165SignedOutOnBoxAndRepo(t *testing.T) {
	checkUnattendedAgySetup(t, signedOutAgy165OnBoxAndRepo(t))
}

func TestUnattendedSetupNamesTheAuthCommandForRepoOnlyAgy(t *testing.T) {
	box := repoOnlyAgy(t, signedOutAgy)
	checkUnattendedAgySetup(t, agySetupStatus(t, box, runStatusCommand))
}

func TestMissingRepoOnlyAgyReportsUnreadable(t *testing.T) {
	box := repoOnlyAgy(t, signedOutAgy)
	if err := os.Remove(filepath.Join("code", "project", "agy")); err != nil {
		t.Fatal(err)
	}
	got := agySetupStatus(t, box, runStatusCommand)
	if want := `[{"name":"agy","method":"unreadable"}]` + "\n"; got != want {
		t.Errorf("agent-status for missing agy = %q, want %q", got, want)
	}
}

const signedOutAgy = `#!/bin/sh
test "$*" = "login --status" || exit 2
echo "Error: not signed in; run 'antigravity login' to sign in" >&2
exit 1
`

// repoOnlyAgy exposes the stand-in CLI only through the declaring repo's mise environment.
func repoOnlyAgy(t *testing.T, script string) stagedLogins {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home+":/bin")
	t.Chdir(home)
	repo := filepath.Join(home, "code", "project")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	const mise = `#!/bin/sh
test "$1" = --cd && test "$3" = exec && test "$4" = -- || exit 2
cd "$2" || exit 2
shift 4
PATH="$PWD:$PATH"
exec "$@"
`
	if err := os.WriteFile(filepath.Join(home, "mise"), []byte(mise), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "agy"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	root := stageBox(t, `tools: {gh: latest}
repos:
  - url: https://forge.test/other.git
  - url: https://forge.test/project.git
    tools: {agy: 1.6.1}
`, []byte(`{"access":"public","terminal":"tmux","workspace":"~/code"}`))
	return stagedAgentLogins(root)
}

func agySetupStatus(t *testing.T, staged stagedLogins, status statusRunner) string {
	t.Helper()
	var response bytes.Buffer
	cmd := newAgentStatusCmd(staged, status)
	cmd.SetOut(&response)
	cmd.SetArgs(nil)
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	return response.String()
}

func checkUnattendedAgySetup(t *testing.T, response string) {
	t.Helper()
	stdout, stderr, box, code := runSetupSigningIn(t, false, response)
	if code != 0 || len(box.logins()) != 0 {
		t.Fatalf("setup exit = %d, logins = %v, stderr = %q, want success without login", code, box.logins(), stderr)
	}
	if want := "sign agy in later: smith machine auth dev agy\n"; strings.Count(stdout, want) != 1 {
		t.Errorf("setup stdout = %q, want %q once", stdout, want)
	}
}

func TestSetupOffersAgyLoginOnlyForSignedOutStatus(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		method, line string
		logins       int
	}{
		{"none", "", 1},
		{"login", "agy: signed in", 0},
		{"unreadable", "agy: sign-in could not be read", 0},
	} {
		t.Run(tt.method, func(t *testing.T) {
			t.Parallel()

			response := `[{"name":"agy","method":"` + tt.method + `"}]`
			stdout, stderr, box, code := runSetupSigningIn(t, true, response)
			if code != 0 || len(box.logins()) != tt.logins {
				t.Fatalf("setup exit = %d, logins = %v, stderr = %q, want success with %d offers", code, box.logins(), stderr, tt.logins)
			}
			if !strings.Contains(stdout, tt.line) || strings.Contains(stdout, "smith machine auth dev agy") {
				t.Errorf("setup stdout = %q, want %q without a later login command", stdout, tt.line)
			}
		})
	}
}

func TestSetupOnATerminalWithEveryAgentSignedInOffersNothing(t *testing.T) {
	stdout, _, execer, code := runSetupSigningIn(t, true, `[{"name":"codex","method":"login","no_end":true}]`)

	if code != 0 || len(execer.logins()) != 0 {
		t.Errorf("exit = %d, exec %v, want 0 and no login handed over", code, execer.logins())
	}
	if !strings.Contains(stdout, "codex: signed in") || strings.Contains(stdout, "machine auth") {
		t.Errorf("stdout = %q, want codex's sign-in listed and no auth command", stdout)
	}
}

func TestSetupWarnsOfAClaudeLoginEndingSoon(t *testing.T) {
	soon := time.Now().Add(5 * 24 * time.Hour).Format(time.RFC3339)
	_, stderr, _, code := runSetupSigningIn(t, false, `[{"name":"claude","method":"login","earliest_end":"`+soon+`","latest_end":"`+soon+`"}]`)

	if code != 0 || !strings.Contains(stderr, "warning: claude") {
		t.Errorf("exit = %d, stderr = %q, want 0 and a claude warning", code, stderr)
	}
}

func TestSetupOnABoxWithNoLoginAgentOffersNothing(t *testing.T) {
	stdout, _, execer, code := runSetupSigningIn(t, true, `[]`)

	if code != 0 || len(execer.logins()) != 0 || strings.Contains(stdout, "machine auth") {
		t.Errorf("exit = %d, exec %v, stdout %q, want 0 and no offer", code, execer.logins(), stdout)
	}
}

func TestSetupWithATargetStillListsSignInsOverTheReachedAddress(t *testing.T) {
	dir := t.TempDir()
	cmd := newSetupCmd(
		func() (config.Home, error) { return config.NewHome(dir), nil },
		&setupSSH{agentStatus: agentsBothOut},
		setupSignIn{term: &scriptedTerminal{attended: false}},
		provider.SystemClock(),
	)
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{"--smith-version", "0.2.0", "--name", "dev", "--target", "mybox", "root@203.0.113.10"})
	if code := codeFromError(cmd.Execute()); code != 0 {
		t.Fatalf("exit = %d (stderr: %s)", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "smith machine auth dev claude") {
		t.Errorf("stdout = %q, want the auth command for claude", out.String())
	}
}

func TestSetupStillSucceedsAndNamesTheAuthCommandWhenTheOfferEndsEarly(t *testing.T) {
	ssh := &setupSSH{agentStatus: agentsBothOut, loginErr: errors.New("connection dropped")}
	stdout, stderr, box, code := runSetupSigningInBox(t, &scriptedTerminal{attended: true}, ssh)

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if len(box.logins()) != 1 {
		t.Errorf("logins = %q, want the offer attempted once", box.logins())
	}
	if !strings.Contains(stdout, "smith machine auth dev claude\n") {
		t.Errorf("stdout = %q, want the later auth command", stdout)
	}
}

// logins are the agent-login commands the box was handed.
func (s *setupSSH) logins() []string {
	var out []string
	for _, c := range s.commands {
		if strings.Contains(c, "'agent-login'") {
			out = append(out, c)
		}
	}
	return out
}

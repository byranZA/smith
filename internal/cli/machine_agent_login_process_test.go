package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/provider"
)

func TestRepoOnlyAgentsReportSignInFromFirstDeclaringRepo(t *testing.T) {
	box := conflictingAgentEnvironments(t)
	cmd := newAgentStatusCmd(box, runStatusCommand)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(nil)
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	const want = `[{"name":"claude","method":"env_key","env_var":"ANTHROPIC_API_KEY"},{"name":"codex","method":"login","no_end":true}]` + "\n"
	if got := out.String(); got != want {
		t.Errorf("agent-status for repo-only Claude and Codex = %q, want %q", got, want)
	}
}

func TestExplicitLoginUsesEnvironmentOfFirstDeclaringRepo(t *testing.T) {
	box := conflictingAgentEnvironments(t)
	for _, name := range []string{"claude", "codex"} {
		t.Run(name, func(t *testing.T) {
			cmd := newAgentLoginCmd(box, runLoginCommand, runStatusCommand, &scriptedTerminal{attended: true}, provider.SystemClock())
			cmd.SetArgs([]string{name})
			var out, errOut bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errOut)
			if err := cmd.ExecuteContext(t.Context()); err != nil {
				t.Errorf("agent-login %s = %v (%s), want login in project", name, err, errOut.String())
			}
		})
	}
}

// conflictingAgentEnvironments gives the first repo a Claude key and a signed-in Codex profile.
func conflictingAgentEnvironments(t *testing.T) stagedLogins {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home+":/bin")
	t.Chdir(home)
	for _, repo := range []string{"project", "other"} {
		if err := os.MkdirAll(filepath.Join(home, "code", repo), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const mise = `#!/bin/sh
test "$1" = --cd && test "$3" = exec && test "$4" = -- || exit 2
cd "$2" || exit 2
shift 4
unset ANTHROPIC_API_KEY
export CODEX_HOME="$PWD/.codex"
if test "$PWD" = "$HOME/code/project"; then
    export ANTHROPIC_API_KEY=project-only
fi
exec "$@"
`
	const claude = `#!/bin/sh
case "$*" in
    "auth login") test "$ANTHROPIC_API_KEY" = project-only; exit $? ;;
    "auth status") ;;
    *) exit 2 ;;
esac
if test -n "$ANTHROPIC_API_KEY"; then
    echo '{"authMethod":"api_key"}'
else
    echo '{"authMethod":"none"}'
    exit 1
fi
`
	const codex = `#!/bin/sh
case "$*" in
    "login --device-auth") test "$CODEX_HOME" = "$HOME/code/project/.codex"; exit $? ;;
    "login status") ;;
    *) exit 2 ;;
esac
if test "$CODEX_HOME" = "$HOME/code/project/.codex"; then
    echo "Logged in using ChatGPT"
else
    echo "Not logged in"
    exit 1
fi
`
	for name, script := range map[string]string{"mise": mise, "claude": claude, "codex": codex} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	root := stageBox(t, `tools: {gh: latest}
repos:
  - url: https://forge.test/project.git
    tools: {claude: latest, codex: latest}
  - url: https://forge.test/other.git
    tools: {claude: latest, codex: latest}
`, []byte(`{"access":"public","terminal":"tmux","workspace":"~/code"}`))
	return stagedAgentLogins(root)
}

func TestExplicitLoginUsesRepoOnlyAgyForLoginAndStatus(t *testing.T) {
	box := repoOnlyAgy(t, `#!/bin/sh
case "$*" in
    "login --no-browser") exit 0 ;;
    "login --status") echo "Signed in as operator@example.com (Google OAuth)." ;;
    *) exit 2 ;;
esac
`)
	cmd := newAgentLoginCmd(box, runLoginCommand, runStatusCommand, &scriptedTerminal{attended: true}, provider.SystemClock())
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"agy"})
	err := cmd.ExecuteContext(t.Context())
	if want := "agy: signed in · no end date known\n"; err != nil || out.String() != want || errOut.Len() != 0 {
		t.Errorf("agent-login agy = (%q, %q, %v), want (%q, empty stderr, success)", out.String(), errOut.String(), err, want)
	}
}

func TestAgentLoginOffersRepoOnlyAgyOnce(t *testing.T) {
	box := repoOnlyAgy(t, signedOutAgy)
	term := &answersTerminal{attended: true, answers: []string{"n"}}
	cmd := newAgentLoginCmd(box, runLoginCommand, runStatusCommand, term, provider.SystemClock())
	cmd.SetArgs(nil)
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if want := "Sign agy in now? [y/N] "; len(term.prompts) != 1 || term.prompts[0] != want {
		t.Errorf("agent-login prompts = %q, want %q once", term.prompts, want)
	}
}

func TestLoginInheritsTheOperatorsStreams(t *testing.T) {
	const script = `#!/bin/sh
case "$*" in
    "auth status")
        echo '{"authMethod":"claude.ai"}'
        exit 0 ;;
    "login --status")
        echo "Signed in as operator@example.com (Google OAuth)."
        exit 0 ;;
    "auth login"|"login --no-browser") ;;
    *) exit 2 ;;
esac
test -f /dev/fd/1 && test -f /dev/fd/2 || exit 2
echo "open browser"
echo "paste code" >&2
read -r code
test "$code" = example
`
	for _, tt := range []struct {
		name, agent, input, stdout, stderr string
		code                               int
	}{
		{"claude accepted", "claude", "example\n", "open browser\nclaude: signed in · end unknown, update claude\n", "paste code\n", 0},
		{"claude rejected", "claude", "wrong\n", "open browser\n", "paste code\nclaude login did not finish: claude is still not signed in\n", 1},
		{"agy accepted", "agy", "example\n", "open browser\nagy: signed in · no end date known\n", "paste code\n", 0},
		{"agy rejected", "agy", "wrong\n", "open browser\n", "paste code\nagy login did not finish: agy is still not signed in\n", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, errOut, code := loginProcess(t, tt.agent, script, tt.input)
			if out != tt.stdout || errOut != tt.stderr || code != tt.code {
				t.Errorf("agent-login %s = (%q, %q, %d), want (%q, %q, %d)", tt.agent, out, errOut, code, tt.stdout, tt.stderr, tt.code)
			}
		})
	}
}

func TestCodexLoginStreamsDeviceTimeoutWithGuidance(t *testing.T) {
	for _, tt := range []struct {
		name, script, stdout, stderr string
	}{
		{"stderr", "echo waiting\necho 'device auth timed out' >&2", "waiting\n", "device auth timed out\n"},
		{"stdout", "echo 'device auth timed out'\necho retrying >&2", "device auth timed out\n", "retrying\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, errOut, code := loginProcess(t, "codex", "#!/bin/sh\n"+tt.script+"\nexit 1\n", "")
			if code != 1 || out != tt.stdout || !strings.HasPrefix(errOut, tt.stderr+"codex login did not finish: ") {
				t.Errorf("agent-login codex = (%q, %q, %d), want (%q, %q followed by guidance, 1)", out, errOut, code, tt.stdout, tt.stderr)
			}
			for _, want := range []string{"https://chatgpt.com/settings/security", "CODEX_HOME=<dir> codex login"} {
				if !strings.Contains(errOut, want) {
					t.Errorf("agent-login codex stderr = %q, want it to contain %q", errOut, want)
				}
			}
		})
	}
}

// loginProcess runs agent-login with a stand-in CLI and file-backed standard streams.
func loginProcess(t *testing.T, name, script, input string) (string, string, int) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "in"), input)
	in := loginStream(t, filepath.Join(dir, "in"))
	out := loginStream(t, filepath.Join(dir, "out"))
	errOut := loginStream(t, filepath.Join(dir, "err"))
	stdin, stdout, stderr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = in, out, errOut
	t.Cleanup(func() {
		os.Stdin, os.Stdout, os.Stderr = stdin, stdout, stderr
	})
	staged := stagedAgentLogins(stageBox(t, "tools: {"+name+": latest}", nil))
	cmd := newAgentLoginCmd(staged, runLoginCommand, runStatusCommand, &scriptedTerminal{attended: true}, provider.SystemClock())
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{name})
	code := codeFromError(cmd.ExecuteContext(t.Context()))
	return readFile(t, out.Name()), readFile(t, errOut.Name()), code
}

// loginStream opens a standard stream for the stand-in CLI.
func loginStream(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
	return f
}

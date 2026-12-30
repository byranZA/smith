package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/hint"
	"github.com/byranZA/smith/internal/provider"
)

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
	staged := func(hint.Invocation) (blueprint.Blueprint, error) {
		return blueprint.Blueprint{Tools: map[string]string{name: "latest"}}, nil
	}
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

package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/connection"
)

// runAuth drives `machine auth` against the inventory box dev.
func runAuth(t *testing.T, attended bool, ssh *fakeSSHRelay, execer *fakeExec, args ...string) (stderr string, code int) {
	t.Helper()
	dir := t.TempDir()
	writeInventory(t, dir, `{"schema_version":1,"boxes":{"dev":{"target":"smith@100.92.14.7"}}}`)
	cmd := newAuthCmd(authWiring{
		home:    func() (config.Home, error) { return config.NewHome(dir), nil },
		ssh:     ssh,
		connect: execer,
		version: "0.2.0",
		skew:    skew{term: &scriptedTerminal{attended: attended}},
		term:    &scriptedTerminal{attended: attended},
	})
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs(args)
	code = codeFromError(cmd.Execute())
	return errBuf.String(), code
}

func TestMachineAuthHelpNamesAgyLoginAndExplainsUnreadableStatus(t *testing.T) {
	t.Parallel()
	root := newRootCmd()
	root.SetArgs([]string{"machine", "auth", "--help"})
	var out bytes.Buffer
	root.SetOut(&out)
	if err := root.Execute(); err != nil {
		t.Fatalf("machine auth --help: %v", err)
	}
	for _, want := range []string{"smith machine auth dev agy", "agy login --no-browser", "skips unreadable"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("machine auth --help lacks %q", want)
		}
	}
}

func TestMachineAuthHelpScopesCredentialPrecedenceToClaude(t *testing.T) {
	t.Parallel()
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"machine", "auth", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("machine auth --help: %v", err)
	}
	help := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{
		"Run an agent's own login on the box",
		"pi uses a credential in the box env",
		"For Claude, ANTHROPIC_API_KEY or CLAUDE_CODE_OAUTH_TOKEN in the box env takes precedence over login",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("machine auth --help = %q, want it to contain %q", help, want)
		}
	}
}

func TestMachineAuthHandsTheTerminalToTheBoxLogin(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"claude", "agy"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			execer := &fakeExec{}

			stderr, code := runAuth(t, true, &fakeSSHRelay{}, execer, "dev", name)

			if code != 0 {
				t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
			}
			line := execer.line(t)
			for _, want := range []string{"ssh", "-t", "smith@100.92.14.7", "/usr/local/bin/smith", "'machine' 'agent-login' '" + name + "'"} {
				if !strings.Contains(line, want) {
					t.Errorf("exec argv = %q, want it to contain %q", line, want)
				}
			}
		})
	}
}

func TestMachineAuthWithNoTerminalIsAUsageErrorAndRunsNothing(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"claude", "agy"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ssh, execer := &fakeSSHRelay{}, &fakeExec{}

			stderr, code := runAuth(t, false, ssh, execer, "dev", name)

			if code != 1 {
				t.Errorf("exit = %d, want 1", code)
			}
			if !strings.Contains(stderr, "no terminal is attached") {
				t.Errorf("stderr = %q, want it to say no terminal is attached", stderr)
			}
			if len(ssh.calls) != 0 || len(execer.calls) != 0 {
				t.Errorf("ssh %v, exec %v, want nothing launched", ssh.calls, execer.calls)
			}
		})
	}
}

func TestMachineAuthOnAnUnreachableBoxFailsAsAConnectionFailure(t *testing.T) {
	t.Parallel()
	ssh := &fakeSSHRelay{err: connection.ErrConnect}
	execer := &fakeExec{}

	stderr, code := runAuth(t, true, ssh, execer, "dev", "claude")

	if code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	if len(execer.calls) != 0 {
		t.Errorf("exec %v, want the terminal never handed over", execer.calls)
	}
	if stderr == "" {
		t.Errorf("stderr is empty, want the connection failure said")
	}
}

func TestMachineAuthWithNoAgentRelaysTheOfferToTheBox(t *testing.T) {
	t.Parallel()
	execer := &fakeExec{}

	stderr, code := runAuth(t, true, &fakeSSHRelay{}, execer, "dev")

	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr: %s)", code, stderr)
	}
	if line := execer.line(t); !strings.Contains(line, "'machine' 'agent-login'; fi") {
		t.Errorf("exec argv = %q, want it to end with the agent-login verb and no agent", line)
	}
}

func TestMachineAuthWithNoAgentAndNoTerminalIsAUsageError(t *testing.T) {
	t.Parallel()
	ssh, execer := &fakeSSHRelay{}, &fakeExec{}

	_, code := runAuth(t, false, ssh, execer, "dev")

	if code != 1 || len(ssh.calls) != 0 || len(execer.calls) != 0 {
		t.Errorf("exit = %d, ssh %v, exec %v, want 1 and nothing launched", code, ssh.calls, execer.calls)
	}
}

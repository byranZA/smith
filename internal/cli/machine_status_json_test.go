package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/bootstrap"
	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/hint"
	"github.com/byranZA/smith/internal/provider"
)

// probeBoxSSH stands in for ssh to a reachable box: it answers the reach check
// and the shipping of the script, and prints probeOutput for the probe.
type probeBoxSSH struct{ probeOutput string }

func (p probeBoxSSH) Run(_ context.Context, name string, args []string, _ io.Reader, stdout, _ io.Writer) error {
	if name != "ssh" || len(args) < 2 {
		return nil
	}
	remoteCmd := args[len(args)-1]
	if answered, err := answerShip(remoteCmd, stdout); answered {
		return err
	}
	if isSubcommand(remoteCmd, "probe") {
		_, err := io.WriteString(stdout, p.probeOutput)
		return err
	}
	return nil
}

func probeOutputWithMarker(markerJSON, access string) string {
	return "marker-begin\n" + markerJSON + "\nmarker-end\n" +
		"smith-user-exists=yes\npasswordless-sudo=yes\n" +
		"ufw-active=active\nufw-default-deny=deny\nufw-ssh-allow=" + access + "\n" +
		"permit-root-login=no\npassword-authentication=no\n" +
		"fail2ban=running\nauto-updates=enabled\n" +
		"mem-total-kb=4026532\nswap-total-kb=0\n" +
		"docker-ports=ok\ndocker-container=web 0.0.0.0:8083->80/tcp\n"
}

func TestMachineStatusJSONPrintsOneDocumentPerVerdict(t *testing.T) {
	t.Parallel()
	allPhases := `["` + strings.Join(bootstrap.Phases, `","`) + `"]`
	tests := []struct {
		name     string
		exec     connection.Exec
		wantOut  string
		wantCode int
	}{
		{
			"matches",
			probeBoxSSH{probeOutputWithMarker(`{"schema_version":2,"access_mode":"public","completed_phases":`+allPhases+`}`, "allow")},
			`{"schema_version":1,"box":"root@203.0.113.10","verdict":"matches","access_mode":"public","findings":[{"phase":"smith-user","fact":"smith user","expected":"present","actual":"present","status":"match"},{"phase":"smith-user","fact":"passwordless sudo","expected":"present","actual":"present","status":"match"},{"phase":"firewall","fact":"ufw active","expected":"active","actual":"active","status":"match"},{"phase":"firewall","fact":"ufw default-deny incoming","expected":"deny","actual":"deny","status":"match"},{"phase":"firewall","fact":"public SSH (port 22)","expected":"allow","actual":"allow","status":"match"},{"phase":"ssh-hardening","fact":"PermitRootLogin","expected":"no","actual":"no","status":"match"},{"phase":"ssh-hardening","fact":"PasswordAuthentication","expected":"no","actual":"no","status":"match"},{"phase":"fail2ban","fact":"fail2ban service","expected":"running","actual":"running","status":"match"},{"phase":"auto-updates","fact":"unattended security upgrades","expected":"enabled","actual":"enabled","status":"match"}],"memory_kib":4026532,"swap_kib":0,"docker":{"ports":[{"binding":"web 0.0.0.0:8083-\u003e80/tcp","exposed":true}],"unreadable":false}}` + "\n", 0,
		},
		{
			"drifted",
			probeBoxSSH{probeOutputWithMarker(`{"schema_version":2,"access_mode":"public","completed_phases":`+allPhases+`}`, "deny")},
			`{"schema_version":1,"box":"root@203.0.113.10","verdict":"drifted","access_mode":"public","findings":[{"phase":"smith-user","fact":"smith user","expected":"present","actual":"present","status":"match"},{"phase":"smith-user","fact":"passwordless sudo","expected":"present","actual":"present","status":"match"},{"phase":"firewall","fact":"ufw active","expected":"active","actual":"active","status":"match"},{"phase":"firewall","fact":"ufw default-deny incoming","expected":"deny","actual":"deny","status":"match"},{"phase":"firewall","fact":"public SSH (port 22)","expected":"allow","actual":"deny","status":"drift"},{"phase":"ssh-hardening","fact":"PermitRootLogin","expected":"no","actual":"no","status":"match"},{"phase":"ssh-hardening","fact":"PasswordAuthentication","expected":"no","actual":"no","status":"match"},{"phase":"fail2ban","fact":"fail2ban service","expected":"running","actual":"running","status":"match"},{"phase":"auto-updates","fact":"unattended security upgrades","expected":"enabled","actual":"enabled","status":"match"}],"memory_kib":4026532,"swap_kib":0,"docker":{"ports":[{"binding":"web 0.0.0.0:8083-\u003e80/tcp","exposed":true}],"unreadable":false}}` + "\n", 1,
		},
		{
			"partial",
			probeBoxSSH{probeOutputWithMarker(`{"schema_version":2,"access_mode":"public","completed_phases":["swap"]}`, "allow")},
			`{"schema_version":1,"box":"root@203.0.113.10","verdict":"partial","access_mode":"public","findings":[],"missing_phases":["packages","tmux-oom-policy","smith-user","smith-keys","firewall","ssh-hardening","fail2ban","auto-updates","access"],"memory_kib":4026532,"swap_kib":0,"docker":{"ports":[{"binding":"web 0.0.0.0:8083-\u003e80/tcp","exposed":true}],"unreadable":false}}` + "\n", 2,
		},
		{
			"never set up",
			probeBoxSSH{"mem-total-kb=4026532\nswap-total-kb=0\n"},
			`{"schema_version":1,"box":"root@203.0.113.10","verdict":"never_set_up","findings":[],"memory_kib":4026532,"swap_kib":0,"docker":{"ports":[],"unreadable":false}}` + "\n", 2,
		},
		{
			"unreachable",
			unconnectableSSH{stderr: "ssh: connect to host 203.0.113.10 port 22: Connection timed out\n"},
			`{"schema_version":1,"box":"root@203.0.113.10","verdict":"unreachable","findings":[],"error":"ssh root@203.0.113.10: could not connect to box: the box did not answer; check the address, that sshd is listening on port 22, and the provider's firewall"}` + "\n", 3,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, code := runStatus(t, t.TempDir(), tt.exec, "root@203.0.113.10", "--json")

			if stdout != tt.wantOut {
				t.Errorf("stdout = %s, want %s", stdout, tt.wantOut)
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want empty", stderr)
			}
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
		})
	}
}

func runStatus(t *testing.T, dir string, exec connection.Exec, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := newMachineCmd(
		func() (config.Home, error) { return config.NewHome(dir), nil },
		exec, &fakeDialer{}, provider.SystemClock(), setupSignIn{},
	)
	cmd.SetArgs(append([]string{"status"}, args...))
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	code = codeFromError(cmd.Execute())
	return out.String(), errBuf.String(), code
}

func TestMachineStatusJSONOfAnUnregisteredNameThatDoesNotAnswerPrintsNoDocument(t *testing.T) {
	t.Parallel()
	stdout, stderr, code := runStatus(t, t.TempDir(), unconnectableSSH{}, "ghost", "--json")

	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "ghost is not a registered box") {
		t.Errorf("stderr = %q, want the prose saying why", stderr)
	}
	if code != 3 {
		t.Errorf("exit code = %d, want 3 as without --json", code)
	}
}

// agentBoxSSH is a set-up box whose agent-status relay answers agentStatus.
type agentBoxSSH struct {
	agentStatus string
	agentFails  bool
}

func (a agentBoxSSH) Run(ctx context.Context, name string, args []string, in io.Reader, stdout, stderr io.Writer) error {
	remoteCmd := args[len(args)-1]
	if strings.Contains(remoteCmd, "'agent-status'") {
		if a.agentFails {
			return refusedExit{}
		}
		_, err := io.WriteString(stdout, a.agentStatus)
		return err
	}
	allPhases := `["` + strings.Join(bootstrap.Phases, `","`) + `"]`
	return probeBoxSSH{probeOutputWithMarker(`{"schema_version":2,"access_mode":"public","completed_phases":`+allPhases+`}`, "allow")}.Run(ctx, name, args, in, stdout, stderr)
}

func TestMachineStatusReportsSignedOutAgyFromTheStagedWorkspace(t *testing.T) {
	box := repoOnlyAgy(t, signedOutAgy)
	exec := agentBoxSSH{agentStatus: agySetupStatus(t, box, runStatusCommand)}
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"root@203.0.113.10"}, "  agy: not signed in\n"},
		{[]string{"root@203.0.113.10", "--json"}, `"agents":[{"name":"agy","method":"none"}]`},
	} {
		out, stderr, code := runStatus(t, t.TempDir(), exec, tt.args...)
		if code != 0 || stderr != "" || !strings.Contains(out, tt.want) {
			t.Errorf("status %v = (%q, %q, %d), want %q and success", tt.args, out, stderr, code, tt.want)
		}
	}
}

func TestMachineStatusReportsOnlyAgySignInState(t *testing.T) {
	t.Parallel()
	const account = "operator@example.com"
	for _, tt := range []struct {
		name, output string
		exit         int
		line, json   string
	}{
		{"Google OAuth", "Signed in as " + account + " (Google OAuth).\n", 0,
			"  agy: signed in · no end date known\n", `{"name":"agy","method":"login"}`},
		{"signed out 1.6.1", "Error: not signed in; run 'antigravity login' to sign in\n", 1,
			"  agy: not signed in\n", `{"name":"agy","method":"none"}`},
		{"signed out 1.6.5", "Error: not signed in; run 'agy login' to sign in\n", 1,
			"  agy: not signed in\n", `{"name":"agy","method":"none"}`},
		{"unknown method", "Signed in as " + account + " (Vertex AI).", 0,
			"  agy: sign-in could not be read\n", `{"name":"agy","method":"unreadable"}`},
		{"contradictory exit", "Signed in as " + account + " (Google OAuth).", 1,
			"  agy: sign-in could not be read\n", `{"name":"agy","method":"unreadable"}`},
		{"cannot start", "", -1,
			"  agy: sign-in could not be read\n", `{"name":"agy","method":"unreadable"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			staged := func(hint.Invocation) (blueprint.Blueprint, error) {
				return blueprint.Blueprint{Tools: map[string]string{"agy": "latest"}}, nil
			}
			run := func(_ context.Context, c agent.Command) (string, int) {
				if c.Name != "agy" || strings.Join(c.Args, " ") != "login --status" {
					t.Errorf("agent-status ran %+v, want agy login --status", c)
				}
				return tt.output, tt.exit
			}
			var relay bytes.Buffer
			cmd := newAgentStatusCmd(staged, run)
			cmd.SetOut(&relay)
			cmd.SetArgs(nil)
			if err := cmd.ExecuteContext(t.Context()); err != nil {
				t.Fatal(err)
			}
			exec := agentBoxSSH{agentStatus: relay.String()}
			for _, args := range [][]string{{"root@203.0.113.10"}, {"root@203.0.113.10", "--json"}} {
				out, stderr, code := runStatus(t, t.TempDir(), exec, args...)
				want := tt.line
				if len(args) == 2 {
					want = `"agents":[` + tt.json + `]}` + "\n"
				}
				if code != 0 || stderr != "" || !strings.Contains(out, want) || strings.Contains(out, account) || strings.Contains(out, "ends soon") {
					t.Errorf("status %v = (%q, %q, %d), want %q without account or expiry warning", args, out, stderr, code, want)
				}
			}
		})
	}
}

func TestMachineStatusJSONCarriesEachAgentsSignIn(t *testing.T) {
	t.Parallel()
	exec := agentBoxSSH{agentStatus: `[{"name":"claude","method":"login","earliest_end":"2099-12-12T12:00:00Z","latest_end":"2099-12-19T12:00:00Z"},{"name":"codex","method":"env_key"}]`}
	stdout, _, _ := runStatus(t, t.TempDir(), exec, "root@203.0.113.10", "--json")

	want := `"agents":[{"name":"claude","method":"login","earliest_end":"2099-12-12T12:00:00Z","latest_end":"2099-12-19T12:00:00Z"},{"name":"codex","method":"env_key"}]}` + "\n"
	if !strings.HasSuffix(stdout, want) {
		t.Errorf("status JSON = %s, want it to end with %s", stdout, want)
	}
}

func TestMachineStatusShowsEachAgentsSignIn(t *testing.T) {
	t.Parallel()
	exec := agentBoxSSH{agentStatus: `[{"name":"claude","method":"login","earliest_end":"2099-12-12T12:00:00Z","latest_end":"2099-12-19T12:00:00Z"}]`}
	stdout, _, _ := runStatus(t, t.TempDir(), exec, "root@203.0.113.10")

	if want := "  claude: signed in · ends between 12 Dec and 19 Dec\n"; !strings.Contains(stdout, want) {
		t.Errorf("status = %s, want it to contain %q", stdout, want)
	}
}

func TestMachineStatusShowsAnUnreadableAgentAndTheRest(t *testing.T) {
	t.Parallel()
	exec := agentBoxSSH{agentStatus: `[{"name":"claude","method":"unreadable"}]`}
	stdout, _, code := runStatus(t, t.TempDir(), exec, "root@203.0.113.10")

	if want := "  claude: sign-in could not be read\n"; !strings.Contains(stdout, want) {
		t.Errorf("status = %s, want it to contain %q", stdout, want)
	}
	if !strings.Contains(stdout, "✓ matches") || code != 0 {
		t.Errorf("status = %s (exit %d), want the rest of the status shown", stdout, code)
	}
}

func TestMachineStatusWithNoAgentAnswerShowsNoAgents(t *testing.T) {
	t.Parallel()
	stdout, _, _ := runStatus(t, t.TempDir(), agentBoxSSH{agentFails: true}, "root@203.0.113.10", "--json")

	if strings.Contains(stdout, `"agents"`) {
		t.Errorf("status JSON = %s, want no agents section", stdout)
	}
}

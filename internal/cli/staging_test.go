package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/hint"
	"github.com/byranZA/smith/internal/marker"
	"github.com/byranZA/smith/internal/provider"
	"github.com/byranZA/smith/internal/relay"
	"github.com/byranZA/smith/internal/staging"
)

// fakeStagingBox stands in for a box reached over ssh during the staging
// stage, so no test here reaches a real one.
//
// It is deliberately thin: what applying does to the disk is internal/staging's
// own behavior, tested there against a real directory. What is tested here is
// the wiring — that the stage relays the whole tree in one call, through sudo,
// with the bytes on stdin and none in argv.
type fakeStagingBox struct {
	// err is what the box answers the relayed verb with.
	err error

	commands []string
	inputs   []string
}

func (f *fakeStagingBox) Run(_ context.Context, cmd string, _, _ io.Writer) error {
	f.commands = append(f.commands, cmd)
	return f.err
}

func (f *fakeStagingBox) RunWithInput(_ context.Context, cmd string, stdin io.Reader, stdout, _ io.Writer) error {
	data, err := io.ReadAll(stdin)
	if err != nil {
		return err
	}
	f.commands = append(f.commands, cmd)
	f.inputs = append(f.inputs, string(data))
	if _, err := io.WriteString(stdout, "  staged    box says hello\n"); err != nil {
		return err
	}
	return f.err
}

// stage runs the stage against the box with fixed relay arguments.
func (f *fakeStagingBox) stage(staged *stagedConfig, stdout io.Writer) error {
	return stageConfig(context.Background(), f, "smith@10.0.0.7", "dev", "0.2.0", staged, stdout, io.Discard)
}

// staged is the bytes the relayed stream carried for the file at path.
func (f *fakeStagingBox) staged(path string) (string, bool) {
	for _, in := range f.inputs {
		bundle, err := staging.Decode(strings.NewReader(in))
		if err != nil {
			continue
		}
		for _, file := range bundle.Files {
			if file.Path == path {
				return string(file.Bytes), true
			}
		}
	}
	return "", false
}

// documentOrFatal reads the named blueprint from the config home at dir, failing the test if it will not.
func documentOrFatal(t *testing.T, dir, name string) *config.Document {
	t.Helper()
	doc, err := config.LoadDocument(config.NewHome(dir), name)
	if err != nil {
		t.Fatalf("LoadDocument(%q) err = %v, want it to read", name, err)
	}
	return &doc
}

// stagedOrFatal resolves the named blueprint from a config home rooted at dir,
// as `machine setup` does before it touches the box, and fails the test if it
// will not resolve.
func stagedOrFatal(t *testing.T, dir, name string) *stagedConfig {
	t.Helper()
	staged, err := resolveStagedConfig(config.NewHome(dir), documentOrFatal(t, dir, name), staging.Resolution{}, io.Discard)
	if err != nil {
		t.Fatalf("resolveStagedConfig(%q) err = %v, want it to resolve", name, err)
	}
	return staged
}

// gateRejection is the exit code the setup family answers a refusal that
// mutated nothing with, and whether the error carries one at all.
func gateRejection(err error) (int, bool) {
	var exit *exitError
	if !errors.As(err, &exit) {
		return 0, false
	}
	return exit.code, true
}

func TestSetupTakesTheBlueprintToStage(t *testing.T) {
	cmd := newSetupCmd(func() (config.Home, error) { return config.NewHome(t.TempDir()), nil }, connection.System(), setupSignIn{}, provider.SystemClock())
	if cmd.Flags().Lookup("blueprint") == nil {
		t.Error("machine setup has no --blueprint flag, so no box can be told what kind of box it is")
	}
}

// TestSetupTakesTheBoxName pins the flag that names the box: without it the
// operator-chosen name lives only in the operator's inventory, so an entry
// rebuilt from the box comes back as an address.
func TestSetupTakesTheBoxName(t *testing.T) {
	cmd := newSetupCmd(func() (config.Home, error) { return config.NewHome(t.TempDir()), nil }, connection.System(), setupSignIn{}, provider.SystemClock())
	flag := cmd.Flags().Lookup("name")
	if flag == nil {
		t.Fatal("machine setup has no --name flag, so no box can record what it is called")
	}
	if flag.DefValue != "" {
		t.Errorf("--name default = %q, want empty: smith never invents a name", flag.DefValue)
	}
}

func TestStageConfigStagesTheNamedBlueprintByteForByte(t *testing.T) {
	dir := t.TempDir()
	document := "# acme\naccess: tailscale\nterminal: tmux\n"
	writeBlueprint(t, dir, "acme", document)
	box := &fakeStagingBox{}
	var out bytes.Buffer

	if err := box.stage(stagedOrFatal(t, dir, "acme"), &out); err != nil {
		t.Fatalf("stageConfig() err = %v, want nil", err)
	}
	if got, ok := box.staged(staging.DocumentPath); !ok || got != document {
		t.Errorf("staged bytes = %q, want the blueprint byte for byte, %q", got, document)
	}
	if !strings.Contains(out.String(), "box says hello") {
		t.Errorf("stageConfig() reported %q, want the box's report passed through", out.String())
	}
}

func TestStageConfigRelaysTheWholeTreeInOneCallThroughSudoWithNoSecretInArgv(t *testing.T) {
	const credential = "//registry.npmjs.org/:_authToken=s3cr3t"
	t.Setenv("NPM_TOKEN", credential)
	dir := t.TempDir()
	writeBlueprint(t, dir, "acme", "placements:\n  - from: env:NPM_TOKEN\n    to: ~/.npmrc\n")
	staged := stagedOrFatal(t, dir, "acme")
	box := &fakeStagingBox{}

	if err := box.stage(staged, io.Discard); err != nil {
		t.Fatalf("stageConfig() err = %v, want nil", err)
	}

	if len(box.commands) != 1 || len(box.inputs) != 1 {
		t.Fatalf("stageConfig() made %d call(s), want exactly one RunWithInput: %q", len(box.commands), box.commands)
	}
	cmd := box.commands[0]
	for _, want := range []string{"sudo -n " + relay.BoxSmith, "--relayed-from '0.2.0'", "stage-config"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("command = %q, want it to contain %q", cmd, want)
		}
	}
	if strings.Contains(cmd, "s3cr3t") {
		t.Errorf("command = %q, want no secret in argv", cmd)
	}
	got, err := staging.Decode(strings.NewReader(box.inputs[0]))
	if err != nil {
		t.Fatalf("stdin did not decode: %v", err)
	}
	if want := staging.BundleOf(staged.tree); !reflect.DeepEqual(got, want) {
		t.Errorf("stdin decodes to %+v, want the tree %+v", got, want)
	}
}

func TestStageConfigStagesNothingWithoutABlueprint(t *testing.T) {
	box := &fakeStagingBox{}
	var out bytes.Buffer

	if err := box.stage(nil, &out); err != nil {
		t.Fatalf("stageConfig() err = %v, want nil", err)
	}
	if len(box.commands) != 0 {
		t.Errorf("stageConfig() ran %q on the box, want nothing staged", box.commands)
	}
}

func TestResolveStagedConfigResolvesEveryPlacementSourceOnTheOperatorsMachine(t *testing.T) {
	const credential = "//registry.npmjs.org/:_authToken=s3cr3t"
	t.Setenv("NPM_TOKEN", credential)
	dir := t.TempDir()
	writeBlueprint(t, dir, "acme", "placements:\n  - from: env:NPM_TOKEN\n    to: ~/.npmrc\n    perms: \"0640\"\n")

	staged := stagedOrFatal(t, dir, "acme")
	if len(staged.tree.Placements) != 1 {
		t.Fatalf("resolved %d placement(s), want the one the blueprint declares", len(staged.tree.Placements))
	}
	if got := string(staged.tree.Placements[0].File.Bytes); got != credential {
		t.Errorf("resolved bytes = %q, want the value the source names, %q", got, credential)
	}
}

func TestStageConfigNamesTheBlueprintTheBoxChokedOn(t *testing.T) {
	dir := t.TempDir()
	writeBlueprint(t, dir, "acme", "access: tailscale\n")
	staged := stagedOrFatal(t, dir, "acme")
	box := &fakeStagingBox{err: errors.New("permission denied")}
	var out bytes.Buffer

	err := box.stage(staged, &out)
	if err == nil {
		t.Fatal("stageConfig() err = nil, want a box that rejected a write reported")
	}
	want := "stage blueprint " + filepath.Join(dir, "blueprints", "acme.yaml") + ":"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("stageConfig() err = %v, want %q", err, want)
	}
}

func TestSetupRefusesAnInvalidBlueprintAsAGateRejectionBeforeTouchingTheBox(t *testing.T) {
	dir := t.TempDir()
	writeBlueprint(t, dir, "acme", "terminals: tmux\n")
	ssh := &setupSSH{}

	_, stderr, code := runSetup(t, dir, ssh, "--blueprint", "acme", "root@203.0.113.10")

	if code != 2 {
		t.Errorf("exit code = %d, want 2, a gate rejection (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stderr, "terminals") {
		t.Errorf("stderr = %q, want it to name the unknown field", stderr)
	}
	if len(ssh.targets) != 0 {
		t.Errorf("ssh targets = %v, want the box never reached", ssh.targets)
	}
}

func TestResolveStagedConfigRefusesAnUnresolvableSourceAsAGateRejection(t *testing.T) {
	dir := t.TempDir()
	writeBlueprint(t, dir, "acme", "placements:\n  - from: file:"+dir+"/missing\n    to: /home/smith/.npmrc\n")
	var errOut bytes.Buffer

	staged, err := resolveStagedConfig(config.NewHome(dir), documentOrFatal(t, dir, "acme"), staging.Resolution{}, &errOut)
	if err == nil {
		t.Fatal("resolveStagedConfig() err = nil, want the unresolvable source refused")
	}
	if staged != nil {
		t.Errorf("resolveStagedConfig() = %v, want nothing to stage on a refusal", staged)
	}
	if code, ok := gateRejection(err); !ok || code != 2 {
		t.Errorf("resolveStagedConfig() err = %v, want a gate rejection (exit 2)", err)
	}
	if !strings.Contains(errOut.String(), dir+"/missing") {
		t.Errorf("resolveStagedConfig() reported %q, want it to name the unresolvable reference", errOut.String())
	}
}

func TestSetupReportsABlueprintPointerRefusalAsAGateRejection(t *testing.T) {
	var errOut bytes.Buffer

	err := refuseSetup(&errOut, staging.Pointer(marker.Marker{Blueprint: "acme"}, ""))
	if err == nil {
		t.Fatal("refuseSetup() err = nil, want a box built from a blueprint to refuse a blueprint-less re-run")
	}
	if code, ok := gateRejection(err); !ok || code != 2 {
		t.Errorf("refuseSetup() err = %v, want a gate rejection (exit 2)", err)
	}
	if !strings.Contains(errOut.String(), "acme") {
		t.Errorf("refuseSetup() reported %q, want it to name the blueprint the box was built from", errOut.String())
	}
}

// TestStageConfigStagesTheResolvedEnvBeforeTheWorkspaceStageRelays proves the
// wiring resolves both scopes of the blueprint's env on the operator's machine
// and stages the values onto the box, in the same pass that stages the
// document — which is the pass that runs before `machine setup` relays
// `workspace converge`. A box handed the references instead would export
// something else entirely, or nothing.
func TestStageConfigStagesTheResolvedEnvBeforeTheWorkspaceStageRelays(t *testing.T) {
	t.Setenv("GH_TOKEN", "ghp_fromtheoperator")
	dir := t.TempDir()
	writeBlueprint(t, dir, "acme", "env:\n  GITHUB_TOKEN: env:GH_TOKEN\n"+
		"repos:\n  - url: https://forge.test/acme.git\n    env:\n      LOG_LEVEL: literal:debug\n")
	box := &fakeStagingBox{}

	if err := box.stage(stagedOrFatal(t, dir, "acme"), io.Discard); err != nil {
		t.Fatalf("stageConfig() err = %v, want nil", err)
	}

	staged, ok := box.staged(staging.EnvPath)
	if !ok {
		t.Fatalf("stageConfig() ran %q, want the resolved env staged at %s", box.commands, staging.EnvPath)
	}
	for _, want := range []string{"ghp_fromtheoperator", "debug"} {
		if !strings.Contains(staged, want) {
			t.Errorf("staged env = %q, want the resolved value %q", staged, want)
		}
	}
	if strings.Contains(staged, "env:GH_TOKEN") {
		t.Errorf("staged env = %q, want the value rather than the reference the document keeps", staged)
	}
}

func TestSetupStagesTheResolvedConfigurationBesideTheBlueprint(t *testing.T) {
	dir := t.TempDir()
	writePreferences(t, dir, "workspace: ~/code\ngit:\n  user_name: Ada\n  user_email: ada@example.com\nprovider:\n  create: [hcloud, server, create]\n")
	writeBlueprint(t, dir, "acme", "access: public\n")
	ssh := &setupSSH{tailnetIP: "100.92.14.7"}

	args := append(tailscaleKeyRef(t), "--access", "tailscale", "--blueprint", "acme", "root@203.0.113.10")
	_, stderr, code := runSetup(t, dir, ssh, args...)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}

	want := `{
  "access": "tailscale",
  "terminal": "tmux",
  "workspace": "~/code",
  "git": {
    "user_name": "Ada",
    "user_email": "ada@example.com"
  }
}
`
	if got, ok := ssh.stagedAt(staging.ResolutionPath); !ok || got != want {
		t.Errorf("staged resolution =\n%s\nwant\n%s", got, want)
	}
}

func TestSetupRefusesAnInvalidLoopFileBeforeSync(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeBlueprint(t, dir, "acme", "access: public\n")
	if err := os.WriteFile(filepath.Join(dir, "loop.yaml"), []byte("roles: {work: missing}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ssh := &setupSSH{}
	_, stderr, code := runSetup(t, dir, ssh, "--blueprint", "acme", "root@203.0.113.10")
	if _, sent := ssh.stagedAt("/etc/smith/loop.yaml"); code != 2 || sent || !strings.Contains(stderr, "loop.yaml") || !strings.Contains(stderr, "missing") {
		t.Errorf("machine setup exited %d, stderr %q, sent %t, want refusal before sync", code, stderr, sent)
	}
}

func TestSetupRefreshesTheSettingsUsedByDirectRuns(t *testing.T) {
	t.Parallel()
	dir, root := t.TempDir(), t.TempDir()
	writeBlueprint(t, dir, "acme", "access: public\n")
	for _, tt := range []struct {
		agent, model, cap string
	}{
		{"claude", "opus", "2"},
		{"codex", "example", "5"},
	} {
		personal := "presets: {main: {agent: " + tt.agent + ", model: " + tt.model + "}, audit: {agent: claude}}\nroles: {work: main, review: audit}\nlimits: {agent_runs: " + tt.cap + ", task_attempts: 1}\n"
		if err := os.WriteFile(filepath.Join(dir, "loop.yaml"), []byte(personal), 0o600); err != nil {
			t.Fatal(err)
		}
		ssh := &setupSSH{}
		if _, stderr, code := runSetup(t, dir, ssh, "--blueprint", "acme", "root@203.0.113.10"); code != 0 {
			t.Fatalf("machine setup exited %d, stderr %q, want success", code, stderr)
		}
		for i, cmd := range ssh.commands {
			if !strings.Contains(cmd, "stage-config") {
				continue
			}
			bundle, err := staging.Decode(strings.NewReader(ssh.inputs[i]))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := staging.Apply(root, bundle, func(*os.File, string) error { return nil }, io.Discard); err != nil {
				t.Fatal(err)
			}
		}
		gh := readySpec()
		launcher := &recordingAgent{fakeAgent: fakeAgent{gh: gh}}
		w := loopWith(t, gh, launcher, "roles: {work: missing}\n")
		w.root = root
		w.box = func(inv hint.Invocation) (boxConfig, error) { return stagedBoxConfigIn(root, inv) }
		stdout, stderr, code := runLoopRun(t, w, "42", "--interactive")
		if code != 0 || !strings.Contains(stdout, "model:  "+tt.model+" (loop file)") || !strings.Contains(stdout, "cap:    "+tt.cap+" agent runs (loop file)") || len(launcher.commands) != 1 {
			t.Errorf("direct loop run after setup exited %d, stdout %q, stderr %q, want %s and cap %s", code, stdout, stderr, tt.model, tt.cap)
		}
	}
}

func TestSetupNamesTheOperatorsLoopFileWhenStagingItAloneFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "loop.yaml")
	if err := os.WriteFile(path, []byte(opusLoopFile), 0o600); err != nil {
		t.Fatal(err)
	}
	ssh := &setupSSH{stageErr: errors.New("permission denied")}
	_, stderr, code := runSetup(t, dir, ssh, "root@203.0.113.10")
	want := "stage loop file " + path + ":"
	if code != 1 || !strings.Contains(stderr, want) {
		t.Errorf("machine setup exited %d, stderr %q, want exit 1 and %q", code, stderr, want)
	}
}

func TestSetupWithoutABlueprintStillSyncsTheLoopFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "loop.yaml"), []byte(opusLoopFile), 0o600); err != nil {
		t.Fatal(err)
	}
	ssh := &setupSSH{}
	_, stderr, code := runSetup(t, dir, ssh, "root@203.0.113.10")
	if got, ok := ssh.stagedAt("/etc/smith/loop.yaml"); code != 0 || !ok || got != opusLoopFile {
		t.Errorf("machine setup exited %d, stderr %q, staged %q, want %q", code, stderr, got, opusLoopFile)
	}
}

func TestSetupSyncsTheLoopFileVerbatim(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeBlueprint(t, dir, "acme", "access: public\n")
	const personal = "# settings\n" + opusLoopFile
	if err := os.WriteFile(filepath.Join(dir, "loop.yaml"), []byte(personal), 0o600); err != nil {
		t.Fatal(err)
	}
	ssh := &setupSSH{}
	_, stderr, code := runSetup(t, dir, ssh, "--blueprint", "acme", "root@203.0.113.10")
	if got, ok := ssh.stagedAt("/etc/smith/loop.yaml"); code != 0 || !ok || got != personal {
		t.Errorf("machine setup exited %d, stderr %q, staged %q, want %q", code, stderr, got, personal)
	}
}

func TestSetupStillStagesTheBlueprintByteForByte(t *testing.T) {
	dir := t.TempDir()
	document := "# acme\nworkspace: ~/code\n"
	writeBlueprint(t, dir, "acme", document)
	ssh := &setupSSH{}

	_, stderr, code := runSetup(t, dir, ssh, "--blueprint", "acme", "root@203.0.113.10")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}

	if got, ok := ssh.stagedAt(staging.DocumentPath); !ok || got != document {
		t.Errorf("staged blueprint = %q, want %q", got, document)
	}
}

func TestStageConfigVerbIsHiddenAndRefusesAStreamThatReachesOutsideTheStateDirectory(t *testing.T) {
	cmd := newStageConfigCmd()
	if !cmd.Hidden {
		t.Error("stage-config is visible, want it hidden: it is the two smiths talking")
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "/etc/passwd", Mode: 0o644, Size: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd.SetIn(&buf)
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)

	if err := cmd.Execute(); err == nil {
		t.Fatal("stage-config succeeded, want a path outside /etc/smith refused")
	}
	if out.Len() != 0 {
		t.Errorf("stage-config reported %q before refusing, want nothing", out.String())
	}
}

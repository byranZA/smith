package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/config"
)

// toplevelGit answers `git rev-parse --show-toplevel` with root, failing when root is empty.
type toplevelGit struct {
	root string
}

func (g toplevelGit) Run(_ context.Context, _ string, args []string, _ io.Reader, stdout, stderr io.Writer) error {
	if g.root == "" {
		_, _ = io.WriteString(stderr, "fatal: not a git repository")
		return exitStatus(128)
	}
	if len(args) != 4 || args[2] != "rev-parse" {
		_, _ = io.WriteString(stderr, "error: No such remote 'origin'")
		return exitStatus(2)
	}
	_, err := fmt.Fprintln(stdout, g.root)
	return err
}

// runRepoInit runs `smith repo init` from workdir in a repo rooted at root.
func runRepoInit(t *testing.T, root, workdir, home string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	return runRepoInitAt(t, nil, root, workdir, home, args...)
}

// runRepoInitAt is runRepoInit with term as the terminal; nil is nobody there.
func runRepoInitAt(t *testing.T, term terminal, root, workdir, home string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := newRepoCmd(func() (config.Home, error) { return config.NewHome(home), nil }, toplevelGit{root: root}, func() (string, error) { return workdir, nil }, term)
	cmd.SetArgs(append([]string{"init"}, args...))
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	code = codeFromError(cmd.Execute())
	return out.String(), errBuf.String(), code
}

func TestRepoInitCreatesSharedSettingsWithoutChangingTheLoopFile(t *testing.T) {
	t.Parallel()
	root, home := t.TempDir(), t.TempDir()
	path := filepath.Join(home, "loop.yaml")
	const personal = "presets: {main: {agent: codex}}\nroles: {work: main}\n"
	writeFile(t, path, personal)

	_, stderr, code := runRepoInit(t, root, root, home)
	if code != 0 {
		t.Fatalf("repo init exited %d, stderr %q, want success without flags", code, stderr)
	}
	starter := readFile(t, filepath.Join(root, ".smith", "repo.yaml"))
	for _, key := range []string{"presets:", "roles:", "limits:"} {
		if strings.Contains(starter, key) {
			t.Errorf("repo init wrote %q, want shared settings only", starter)
		}
	}
	if got := readFile(t, path); got != personal {
		t.Errorf("repo init left loop.yaml = %q, want %q", got, personal)
	}
}

func TestRepoInitReportsTheRepoFileCreatedAtTheRepoRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "AGENTS.md"), "see .smith/README.md\n")

	stdout, stderr, code := runRepoInit(t, root, filepath.Join(root, "internal"), t.TempDir())

	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	want := "created " + filepath.Join(root, ".smith", "repo.yaml") + "\ncreated " + filepath.Join(root, ".smith", "README.md") + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestRepoInitReportsAnExistingRepoFileAsLeftAlone(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".smith", "repo.yaml")
	writeFile(t, filepath.Join(root, "AGENTS.md"), "see .smith/README.md\n")
	writeFile(t, path, "push: false\n")

	stdout, stderr, code := runRepoInit(t, root, root, t.TempDir())
	if code != 0 {
		t.Fatalf("repeat repo init exited %d, stderr %q, want exit code 0", code, stderr)
	}
	if got := readFile(t, path); got != "push: false\n" {
		t.Errorf("repeat repo init left %s = %q, want %q", path, got, "push: false\n")
	}

	want := "left alone " + path + "\ncreated " + filepath.Join(root, ".smith", "README.md") + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestRepoInitRejectsRetiredAgentFlags(t *testing.T) {
	t.Parallel()
	for _, flag := range []string{"--agent", "--model", "--effort"} {
		t.Run(flag, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			home := config.NewHome(t.TempDir())
			cmd := newRepoCmd(func() (config.Home, error) { return home, nil }, toplevelGit{root: root}, func() (string, error) { return root, nil }, nil)
			cmd.SetArgs([]string{"init", flag, "codex"})
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "unknown flag: "+flag) {
				t.Errorf("repo init %s error = %v, want unknown flag", flag, err)
			}
			if _, err := os.Stat(filepath.Join(root, ".smith")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("repo init %s left .smith (stat error %v), want no directory", flag, err)
			}
		})
	}
}

func TestRepoInitRefusesOutsideAGitRepo(t *testing.T) {
	workdir := t.TempDir()

	_, stderr, code := runRepoInit(t, "", workdir, t.TempDir())

	if code == 0 || !strings.Contains(stderr, "must be run inside a git repo") {
		t.Errorf("exit code = %d, stderr = %q, want a refusal saying it must run inside a git repo", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(workdir, ".smith")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat .smith = %v, want nothing written", err)
	}
}

func TestRepoInitRefusesWhenTheReposSmithIsTheConfigHome(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, ".smith")
	writeFile(t, filepath.Join(home, "preferences.yaml"), "access: tailscale\n")

	_, stderr, code := runRepoInit(t, root, root, home)

	if code == 0 || !strings.Contains(stderr, home) {
		t.Errorf("exit code = %d, stderr = %q, want a refusal naming the config home %s", code, stderr, home)
	}
	if _, err := os.Stat(filepath.Join(home, "repo.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat repo.yaml = %v, want the config home unchanged", err)
	}
}

func TestRepoInitRefusesWhenTheReposSmithSymlinksToTheConfigHome(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(t.TempDir(), ".smith")
	writeFile(t, filepath.Join(home, "preferences.yaml"), "access: tailscale\n")
	if err := os.Symlink(home, filepath.Join(root, ".smith")); err != nil {
		t.Fatal(err)
	}

	_, stderr, code := runRepoInit(t, root, root, home)

	if code == 0 || !strings.Contains(stderr, home) {
		t.Errorf("exit code = %d, stderr = %q, want a refusal naming the config home %s", code, stderr, home)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "preferences.yaml" {
		t.Errorf("config home holds %v, want it unchanged", entries)
	}
}

func TestRepoInitHelpNamesSharedSettings(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	out, stderr, code := runRepoInit(t, root, root, t.TempDir(), "--help")
	if code != 0 || !strings.Contains(out, "preparation, stack, triage labels and push") || strings.Contains(out, "--agent") {
		t.Errorf("repo init --help = %q, %q, exit %d, want shared settings without agent flags", out, stderr, code)
	}
}

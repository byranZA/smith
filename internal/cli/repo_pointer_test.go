package cli

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/config"
)

const pointerLine = "This repo's tasks are driven by smith: read `.smith/README.md` before running smith.\n"

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRepoInitAnsweringYesAppendsTheLineToThePlannedFiles(t *testing.T) {
	t.Parallel()
	const nested = ".claude/CLAUDE.md"
	tests := []struct {
		name    string
		files   map[string]string
		targets string
		want    map[string]string
	}{
		{
			"all three in order",
			map[string]string{"AGENTS.md": "a\n", "CLAUDE.md": "c", nested: "n\r\n"},
			"AGENTS.md and CLAUDE.md and .claude/CLAUDE.md",
			map[string]string{"AGENTS.md": "a\n" + pointerLine, "CLAUDE.md": "c\n" + pointerLine, nested: "n\r\n" + pointerLine},
		},
		{
			"root CLAUDE.md only",
			map[string]string{"CLAUDE.md": "c"},
			"CLAUDE.md",
			map[string]string{"CLAUDE.md": "c\n" + pointerLine},
		},
		{
			"nested CLAUDE.md only",
			map[string]string{nested: "n"},
			nested,
			map[string]string{nested: "n\n" + pointerLine},
		},
		{
			"imports without AGENTS.md",
			map[string]string{"CLAUDE.md": "@AGENTS.md", nested: "@./AGENTS.md\n"},
			"CLAUDE.md and .claude/CLAUDE.md",
			map[string]string{"CLAUDE.md": "@AGENTS.md\n" + pointerLine, nested: "@./AGENTS.md\n" + pointerLine},
		},
		{
			"root imports with CRLF",
			map[string]string{"AGENTS.md": "a", "CLAUDE.md": "c\r\n@AGENTS.md\r\n", nested: "see @./AGENTS.md"},
			"AGENTS.md and .claude/CLAUDE.md",
			map[string]string{"AGENTS.md": "a\n" + pointerLine, "CLAUDE.md": "c\r\n@AGENTS.md\r\n", nested: "see @./AGENTS.md\n" + pointerLine},
		},
		{
			"nested imports with CRLF",
			map[string]string{"AGENTS.md": "a", "CLAUDE.md": "@AGENTS.md here", nested: "@./AGENTS.md\r\n"},
			"AGENTS.md and CLAUDE.md",
			map[string]string{"AGENTS.md": "a\n" + pointerLine, "CLAUDE.md": "@AGENTS.md here\n" + pointerLine, nested: "@./AGENTS.md\r\n"},
		},
		{
			"existing guide mentions",
			map[string]string{"AGENTS.md": "see .smith/README.md", "CLAUDE.md": "see .smith/README.md", nested: "n"},
			".claude/CLAUDE.md",
			map[string]string{"AGENTS.md": "see .smith/README.md", "CLAUDE.md": "see .smith/README.md", nested: "n\n" + pointerLine},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for path, content := range tt.files {
				writeFile(t, filepath.Join(root, path), content)
			}
			term := &scriptedTerminal{attended: true, answer: "y"}
			stdout, stderr, code := runRepoInitAt(t, term, root, root, t.TempDir(), "--agent", "codex")
			if code != 0 {
				t.Fatalf("repo init exit code = %d, want 0 (stderr: %s)", code, stderr)
			}
			question := "Point " + tt.targets + " at the repo guide, .smith/README.md? [y/N] "
			if term.question != question || term.asks != 1 {
				t.Errorf("repo init asked %q %d times, want %q once", term.question, term.asks, question)
			}
			report := "pointed " + tt.targets + " at the repo guide\n"
			if !strings.HasSuffix(stdout, report) {
				t.Errorf("repo init stdout = %q, want suffix %q", stdout, report)
			}
			got := make(map[string]string)
			for _, path := range []string{"AGENTS.md", "CLAUDE.md", nested} {
				b, err := os.ReadFile(filepath.Join(root, path))
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				got[path] = string(b)
			}
			if !maps.Equal(got, tt.want) {
				t.Errorf("repo init with %q left instruction files %q, want %q", tt.files, got, tt.want)
			}
		})
	}
}

func TestRepoInitWithNoInstructionFileCreatesAgentsMD(t *testing.T) {
	root := t.TempDir()

	_, _, code := runRepoInitAt(t, &scriptedTerminal{attended: true, answer: "yes"}, root, root, t.TempDir(), "--agent", "codex")

	if code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	if got := readFile(t, filepath.Join(root, "AGENTS.md")); got != pointerLine {
		t.Errorf("AGENTS.md = %q, want %q", got, pointerLine)
	}
	for _, path := range []string{"CLAUDE.md", ".claude/CLAUDE.md"} {
		if _, err := os.Stat(filepath.Join(root, path)); !os.IsNotExist(err) {
			t.Errorf("repo init stat %s = %v, want missing", path, err)
		}
	}
}

func TestRepoInitAnsweringNoChangesNothingAndPrintsTheLine(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "AGENTS.md"), "a\n")

	stdout, _, code := runRepoInitAt(t, &scriptedTerminal{attended: true, answer: ""}, root, root, t.TempDir(), "--agent", "codex")

	if code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	if got := readFile(t, filepath.Join(root, "AGENTS.md")); got != "a\n" {
		t.Errorf("AGENTS.md = %q, want unchanged", got)
	}
	if !strings.Contains(stdout, pointerLine) || !strings.Contains(stdout, "smith repo init --yes") {
		t.Errorf("stdout = %q, want the line and the command", stdout)
	}
}

func TestRepoInitWithNobodyAtTheTerminalPrintsTheLineAndTheCommand(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "AGENTS.md"), "a\n")
	term := &scriptedTerminal{attended: false}

	stdout, _, _ := runRepoInitAt(t, term, root, root, t.TempDir(), "--agent", "codex")

	if term.asked {
		t.Error("asked with nobody at the terminal")
	}
	if got := readFile(t, filepath.Join(root, "AGENTS.md")); got != "a\n" {
		t.Errorf("AGENTS.md = %q, want unchanged", got)
	}
	if !strings.Contains(stdout, pointerLine) || !strings.Contains(stdout, "smith repo init --yes") {
		t.Errorf("stdout = %q, want the line and the command", stdout)
	}
}

func TestRepoInitYesAddsTheLineUnattended(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "AGENTS.md"), "a\n")
	term := &scriptedTerminal{attended: false}
	cmd := newRepoCmd(func() (config.Home, error) { return config.NewHome(t.TempDir()), nil }, toplevelGit{root: root}, func() (string, error) { return root, nil }, term)

	_, stderr, code := underRootWith(t, cmd, "--yes", "repo", "init", "--agent", "codex")

	if code != 0 {
		t.Fatalf("exit code = %d (stderr: %s)", code, stderr)
	}
	if term.asked {
		t.Error("asked despite --yes")
	}
	if got := readFile(t, filepath.Join(root, "AGENTS.md")); got != "a\n"+pointerLine {
		t.Errorf("AGENTS.md = %q, want the line added", got)
	}
}

func TestRepoInitAgainOnAPointedRepoAsksNothing(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{"AGENTS.md": "a\n", "CLAUDE.md": "c\n", ".claude/CLAUDE.md": "n\n"}
	for path, content := range files {
		writeFile(t, filepath.Join(root, path), content)
	}
	if _, stderr, code := runRepoInitAt(t, &scriptedTerminal{attended: true, answer: "y"}, root, root, t.TempDir(), "--agent", "codex"); code != 0 {
		t.Fatalf("first repo init exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	term := &scriptedTerminal{attended: true, answer: "y"}

	stdout, stderr, code := runRepoInitAt(t, term, root, root, t.TempDir())

	if code != 0 {
		t.Fatalf("second repo init exit code = %d, want 0 (stderr: %s)", code, stderr)
	}
	if term.asked {
		t.Error("asked on a repo already pointed")
	}
	for path, content := range files {
		if got, want := readFile(t, filepath.Join(root, path)), content+pointerLine; got != want {
			t.Errorf("second repo init %s = %q, want %q", path, got, want)
		}
	}
	if strings.Contains(stdout, "repo guide") || strings.Contains(stdout, pointerLine) {
		t.Errorf("stdout = %q, want no pointer report", stdout)
	}
}

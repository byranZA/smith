package repofile_test

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/repofile"
)

func locate(t *testing.T, root string) repofile.Repo {
	t.Helper()
	home := t.TempDir()
	repo, err := repofile.Locate(t.Context(), fakeGit{root: root}, root, config.NewHome(home))
	if err != nil {
		t.Fatalf("Locate(%q, home %q) error = %v", root, home, err)
	}
	return repo
}

func scaffold(t *testing.T, repo repofile.Repo) []repofile.Outcome {
	t.Helper()
	outcomes, err := repofile.Scaffold(repo)
	if err != nil {
		t.Fatalf("Scaffold(%q) error = %v", repo.Path(), err)
	}
	return outcomes
}

func TestScaffoldWritesTheStarterAtTheRepoRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	repo := locate(t, root)

	outcomes := scaffold(t, repo)

	want := []repofile.Outcome{
		{Path: filepath.Join(root, ".smith", "repo.yaml"), Created: true},
		{Path: filepath.Join(root, ".smith", "README.md"), Created: true},
	}
	if !reflect.DeepEqual(outcomes, want) {
		t.Errorf("Scaffold(%q) = %+v, want %+v", repo.Path(), outcomes, want)
	}
}

func TestScaffoldWritesOnlyTheRepoGuideBesideAnExistingRepoFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	repo := locate(t, root)
	writeSmithFile(t, repo.Path(), "push: false\n")

	outcomes := scaffold(t, repo)

	want := []repofile.Outcome{
		{Path: filepath.Join(root, ".smith", "repo.yaml"), Created: false},
		{Path: filepath.Join(root, ".smith", "README.md"), Created: true},
	}
	if !reflect.DeepEqual(outcomes, want) {
		t.Errorf("Scaffold() = %+v, want %+v", outcomes, want)
	}
	if data, err := os.ReadFile(repo.Path()); err != nil || string(data) != "push: false\n" {
		t.Errorf("repo file = %q (%v), want it unchanged", data, err)
	}
}

func TestScaffoldNeverOverwritesAnExistingRepoGuide(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	repo := locate(t, root)
	guide := filepath.Join(root, ".smith", "README.md")
	writeSmithFile(t, guide, "my own notes\n")

	outcomes := scaffold(t, repo)

	if got := outcomes[1]; got.Path != guide || got.Created {
		t.Errorf("guide outcome = %+v, want %s left alone", got, guide)
	}
	if data, err := os.ReadFile(guide); err != nil || string(data) != "my own notes\n" {
		t.Errorf("repo guide = %q (%v), want it unchanged", data, err)
	}
}

func TestTheRepoGuidePointsAtTheAgentGuideAndTheWorkBranch(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scaffold(t, locate(t, root))

	data, err := os.ReadFile(filepath.Join(root, ".smith", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"smith help agents", "smith <verb> --help", "smith loop list <n>", ".smith/repo.yaml", ".smith/prompt.md", "runs smith only through the smith tools its prompt lists (`smith tool …`)"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("repo guide lacks %q:\n%s", want, data)
		}
	}
}

func TestTheRepoGuideQualifiesTheStackGuaranteeOffABox(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scaffold(t, locate(t, root))

	data, err := os.ReadFile(filepath.Join(root, ".smith", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"`--stack`", "Off a box", "when smith is managing the stack"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("repo guide lacks %q:\n%s", want, data)
		}
	}
}

func writeSmithFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStarterExamplesLoadAsSharedSettings(t *testing.T) {
	t.Parallel()
	repo := locate(t, t.TempDir())
	scaffold(t, repo)
	data, err := os.ReadFile(repo.Path())
	if err != nil {
		t.Fatal(err)
	}
	example := regexp.MustCompile(`(?m)^( *)# ((?:  )*[a-z_]+:(?: |$))`).ReplaceAll(data, []byte("$1$2"))

	got, err := repofile.Parse(example)

	off := false
	want := repofile.File{
		Push: &off, Prepare: "uv sync",
		Labels: repofile.Labels{Agent: "ready-for-agent", Human: "ready-for-human", Spec: "spec"},
		Stack:  repofile.Stack{Up: "docker compose up -d --wait", Down: "docker compose down"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Parse(starter with its examples uncommented) = %+v, %v; want %+v", got, err, want)
	}
}

func TestScaffoldLeavesAnExistingRepoFileAlone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	repo := locate(t, root)
	existing := "push: false\n"
	if err := os.MkdirAll(filepath.Dir(repo.Path()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repo.Path(), []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}

	outcomes := scaffold(t, repo)

	if want := (repofile.Outcome{Path: repo.Path(), Created: false}); outcomes[0] != want {
		t.Errorf("Scaffold(%q)[0] = %+v, want %+v", repo.Path(), outcomes[0], want)
	}
	if data, err := os.ReadFile(repo.Path()); err != nil || string(data) != existing {
		t.Errorf("repo file = %q (%v), want it unchanged as %q", data, err, existing)
	}
}

func TestScaffoldWritesNoPrompt(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scaffold(t, locate(t, root))

	entries, err := os.ReadDir(filepath.Join(root, ".smith"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if want := []string{"README.md", "repo.yaml"}; !reflect.DeepEqual(names, want) {
		t.Errorf(".smith holds %v, want %v", names, want)
	}
}

func TestScaffoldStarterShowsACommentedStackBlockBesidePrepare(t *testing.T) {
	t.Parallel()
	repo := locate(t, t.TempDir())
	scaffold(t, repo)

	data, err := os.ReadFile(repo.Path())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# prepare: uv sync\n", "# stack:\n#   up: docker compose up -d --wait\n#   down: docker compose down\n"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("starter lacks %q:\n%s", want, data)
		}
	}
}

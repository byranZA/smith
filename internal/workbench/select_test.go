package workbench_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/workbench"
)

func TestPlanNamesTheDefaultWorkBranchAndBaseWithoutCreatingAnything(t *testing.T) {
	t.Parallel()
	clone, remote := cloned(t)

	branch, base, err := workbench.Plan(t.Context(), connection.System(), clone, spec430)

	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if branch != "smith/430-loop-works-in-task-worktrees" || base != "main" {
		t.Errorf("Plan() = %q, %q, want smith/430-loop-works-in-task-worktrees, main", branch, base)
	}
	if got := git(t, clone, "for-each-ref", "refs/heads/smith"); got != "" {
		t.Errorf("local smith branches = %q, want none", got)
	}
	if got := git(t, remote, "for-each-ref", "refs/heads/smith"); got != "" {
		t.Errorf("origin smith branches = %q, want none", got)
	}
}

func TestPlanHonoursTheNamedBranchAndBase(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	req := workbench.Request{Number: 430, Title: "x", Branch: "feature/mine", Base: "develop"}

	branch, base, err := workbench.Plan(t.Context(), connection.System(), clone, req)

	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if branch != "feature/mine" || base != "develop" {
		t.Errorf("Plan() = %q, %q, want feature/mine, develop", branch, base)
	}
}

func TestPlanNamesAnExistingWorkBranchOfTheIssueUnderItsOwnSlug(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "branch", "smith/430-older-title")

	branch, _, err := workbench.Plan(t.Context(), connection.System(), clone, spec430)

	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if branch != "smith/430-older-title" {
		t.Errorf("Plan() branch = %q, want smith/430-older-title", branch)
	}
}

// noDefaultBranch returns a clone of a bare remote whose origin names no
// default branch.
func noDefaultBranch(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	remote, clone := filepath.Join(root, "remote.git"), filepath.Join(root, "clone")
	git(t, root, "init", "--bare", "-b", "main", remote)
	git(t, root, "clone", remote, clone)
	return clone
}

func TestPlanNamesAnExistingWorkBranchWhenOriginNamesNoDefaultBranch(t *testing.T) {
	t.Parallel()
	clone := noDefaultBranch(t)
	git(t, clone, "commit", "--allow-empty", "-m", "start")
	git(t, clone, "branch", "smith/430-older-title")

	branch, base, err := workbench.Plan(t.Context(), connection.System(), clone, spec430)

	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if branch != "smith/430-older-title" || base != "" {
		t.Errorf("Plan() = %q, %q, want smith/430-older-title and no base", branch, base)
	}
}

func TestSetupAdoptsAnExistingWorkBranchWhenOriginNamesNoDefaultBranch(t *testing.T) {
	t.Parallel()
	clone := noDefaultBranch(t)
	git(t, clone, "commit", "--allow-empty", "-m", "start")
	git(t, clone, "branch", "smith/430-older-title")

	bench, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), spec430)

	if err != nil {
		t.Fatalf("Setup() error = %v", err)
	}
	if bench.WorkBranch() != "smith/430-older-title" {
		t.Errorf("WorkBranch() = %q, want smith/430-older-title", bench.WorkBranch())
	}
}

func TestPlanRefusesAMissingWorkBranchWhenOriginNamesNoDefaultBranch(t *testing.T) {
	t.Parallel()
	clone := noDefaultBranch(t)

	_, _, err := workbench.Plan(t.Context(), connection.System(), clone, spec430)

	if err == nil || !strings.Contains(err.Error(), "git ls-remote --symref origin HEAD") {
		t.Errorf("Plan() error = %v; want it to name the missing default branch and its fix", err)
	}
}

func TestSelectPinsTheOriginTipWithoutCreatingTheWorkBranch(t *testing.T) {
	t.Parallel()
	clone, remote := cloned(t)
	git(t, clone, "switch", "-c", "team/docs")
	tip := commitIn(t, clone, "docs")
	git(t, clone, "push", "origin", "HEAD")
	git(t, clone, "switch", "main")
	git(t, clone, "branch", "-D", "team/docs")
	req := workbench.Request{Number: 430, Branch: "team/docs"}

	selection, err := workbench.Select(t.Context(), connection.System(), clone, req)
	if err != nil {
		t.Fatal(err)
	}
	if got := git(t, clone, "branch", "--list", "team/docs"); got != "" {
		t.Fatalf("Select created %q", got)
	}
	git(t, clone, "switch", "--detach", tip)
	commitIn(t, clone, "later")
	git(t, clone, "push", "origin", "HEAD:team/docs")
	if got := git(t, remote, "rev-parse", "team/docs"); got == tip {
		t.Fatal("origin did not move")
	}
	bench, err := selection.Apply(t.Context(), stateOf(clone))
	if err != nil {
		t.Fatal(err)
	}
	if got := git(t, clone, "rev-parse", bench.WorkBranch()); got != tip || selection.Commit() != tip {
		t.Errorf("selected %s, applied %s, want %s", selection.Commit(), got, tip)
	}
}

func TestSelectUsesTheIncomingCommitForAWorkBranchBehindOrigin(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "branch", "smith/430-old")
	tip := commitIn(t, clone, "incoming")
	git(t, clone, "push", "origin", "HEAD:smith/430-old")

	selection, err := workbench.Select(t.Context(), connection.System(), clone, spec430)
	if err != nil {
		t.Fatal(err)
	}
	if got := selection.Commit(); got != tip {
		t.Fatalf("Select() chose %s, want %s", got, tip)
	}
	bench, err := selection.Apply(t.Context(), stateOf(clone))
	if err != nil {
		t.Fatal(err)
	}
	if got := git(t, clone, "rev-parse", bench.WorkBranch()); got != tip {
		t.Errorf("work branch = %s, want %s", got, tip)
	}
}

func TestApplyRefusesUntrackedWorkEvenWhenStatusHidesIt(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "switch", "-c", "smith/430-old")
	before := git(t, clone, "rev-parse", "HEAD")
	commitIn(t, clone, "incoming")
	git(t, clone, "push", "origin", "HEAD")
	git(t, clone, "reset", "--hard", before)
	git(t, clone, "config", "status.showUntrackedFiles", "no")
	if err := os.WriteFile(filepath.Join(clone, "draft"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	selection, err := workbench.Select(t.Context(), connection.System(), clone, spec430)
	if err != nil {
		t.Fatal(err)
	}

	_, err = selection.Apply(t.Context(), stateOf(clone))

	if err == nil || !strings.Contains(err.Error(), "uncommitted changes") {
		t.Errorf("Apply() error = %v, want a dirty checkout refusal", err)
	}
	if got := git(t, clone, "rev-parse", "HEAD"); got != before {
		t.Errorf("checkout = %s, want %s", got, before)
	}
}

func TestApplyPreservesAnIgnoredFileThatIncomingWorkWouldOverwrite(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "switch", "-c", "smith/430-old")
	before := git(t, clone, "rev-parse", "HEAD")
	commitIn(t, clone, "settings")
	git(t, clone, "push", "origin", "HEAD")
	git(t, clone, "reset", "--hard", before)
	if err := os.WriteFile(filepath.Join(clone, ".git", "info", "exclude"), []byte("settings\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(clone, "settings")
	if err := os.WriteFile(path, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), spec430)

	if err == nil || !strings.Contains(err.Error(), "settings") {
		t.Errorf("Setup() error = %v, want refusal naming settings", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "mine" {
		t.Errorf("settings = %q, %v, want mine", got, err)
	}
	if got := git(t, clone, "rev-parse", "HEAD"); got != before {
		t.Errorf("checkout = %s, want %s", got, before)
	}
}

type moveBeforeMerge struct {
	t *testing.T
}

func (m moveBeforeMerge) Run(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if slices.Contains(args, "merge") {
		dir := args[slices.Index(args, "-C")+1]
		git(m.t, dir, "reset", "--hard", "origin/smith/430-old")
		commitIn(m.t, dir, "another-writer")
	}
	return connection.System().Run(ctx, name, args, stdin, stdout, stderr)
}

func TestApplyRefusesAWriterAheadOfTheValidatedTipAtMerge(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "switch", "-c", "smith/430-old")
	commitIn(t, clone, "incoming")
	git(t, clone, "push", "origin", "HEAD")
	git(t, clone, "reset", "--hard", "HEAD^")
	selection, err := workbench.Select(t.Context(), moveBeforeMerge{t}, clone, spec430)
	if err != nil {
		t.Fatal(err)
	}

	_, err = selection.Apply(t.Context(), stateOf(clone))

	if err == nil || !strings.Contains(err.Error(), "smith/430-old") {
		t.Errorf("Apply() error = %v, want refusal naming smith/430-old", err)
	}
	if got := git(t, clone, "log", "-1", "--format=%s"); got != "another-writer" {
		t.Errorf("checkout = %s, want another-writer", got)
	}
}

func TestApplyRefusesAChangeInLocalBranchExistence(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"created", "removed"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			clone, _ := cloned(t)
			const branch = "team/docs"
			if change == "removed" {
				git(t, clone, "branch", branch)
			}
			selection, err := workbench.Select(t.Context(), connection.System(), clone, workbench.Request{Branch: branch})
			if err != nil {
				t.Fatal(err)
			}
			if change == "removed" {
				git(t, clone, "branch", "-D", branch)
			} else {
				git(t, clone, "branch", branch)
			}
			before := git(t, clone, "for-each-ref", "refs/heads")

			_, err = selection.Apply(t.Context(), stateOf(clone))

			if err == nil || !strings.Contains(err.Error(), branch) {
				t.Errorf("Apply() error = %v, want refusal naming %s", err, branch)
			}
			if got := git(t, clone, "for-each-ref", "refs/heads"); got != before {
				t.Errorf("branches = %q, want %q", got, before)
			}
		})
	}
}

func TestApplyRefusesAWorkBranchThatMovedAfterSelection(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "switch", "-c", "smith/430-old")
	selection, err := workbench.Select(t.Context(), connection.System(), clone, spec430)
	if err != nil {
		t.Fatal(err)
	}
	tip := commitIn(t, clone, "another-writer")

	_, err = selection.Apply(t.Context(), stateOf(clone))

	if err == nil || !strings.Contains(err.Error(), "smith/430-old") {
		t.Errorf("Apply() error = %v, want a refusal naming smith/430-old", err)
	}
	if got := git(t, clone, "rev-parse", "HEAD"); got != tip {
		t.Errorf("work branch = %s, want %s", got, tip)
	}
}

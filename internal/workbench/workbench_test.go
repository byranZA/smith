package workbench_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/workbench"
)

// git runs git with args in dir, failing the test on error, and returns its trimmed output.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=smith", "-c", "user.email=smith@example.com"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// cloned returns a clone of a fresh bare remote whose default branch main holds one commit, and the remote.
func cloned(t *testing.T) (clone, remote string) {
	t.Helper()
	root := t.TempDir()
	remote, seed, clone := filepath.Join(root, "remote.git"), filepath.Join(root, "seed"), filepath.Join(root, "clone")
	git(t, root, "init", "--bare", "-b", "main", remote)
	git(t, root, "clone", remote, seed)
	git(t, seed, "commit", "--allow-empty", "-m", "seed")
	git(t, seed, "push", "origin", "main")
	git(t, root, "clone", remote, clone)
	return clone, remote
}

// stateOf returns the state home for clone, beside it so each test's runs share one.
func stateOf(clone string) string { return filepath.Join(filepath.Dir(clone), "state") }

// spec430 is the request for spec #430, whose work branch is smith/430-loop-works-in-task-worktrees.
var spec430 = workbench.Request{Number: 430, Title: "Spec: Loop works in task worktrees"}

func setup(t *testing.T, clone string) workbench.Workbench {
	t.Helper()
	bench, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), spec430)
	if err != nil {
		t.Fatalf("Setup() error = %v", err)
	}
	return bench
}

// commitIn commits a file named name in dir and returns the commit.
func commitIn(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", name)
	git(t, dir, "commit", "-m", name)
	return git(t, dir, "rev-parse", "HEAD")
}

func TestSetupCutsANewWorkBranchFromOriginsDefaultBranch(t *testing.T) {
	t.Parallel()
	clone, remote := cloned(t)
	later := filepath.Join(t.TempDir(), "later")
	git(t, filepath.Dir(later), "clone", remote, later)
	git(t, later, "commit", "--allow-empty", "-m", "since the clone")
	git(t, later, "push", "origin", "main")

	bench := setup(t, clone)

	want := "smith/430-loop-works-in-task-worktrees"
	if got := bench.WorkBranch(); got != want {
		t.Fatalf("WorkBranch() = %q, want %q", got, want)
	}
	if got, tip := git(t, clone, "rev-parse", "refs/heads/"+want), git(t, remote, "rev-parse", "main"); got != tip {
		t.Errorf("%s = %s, want origin's main %s", want, got, tip)
	}
}

func TestSetupCutsANewWorkBranchFromTheNamedBase(t *testing.T) {
	t.Parallel()
	clone, remote := cloned(t)
	later := filepath.Join(t.TempDir(), "later")
	git(t, filepath.Dir(later), "clone", remote, later)
	git(t, later, "commit", "--allow-empty", "-m", "on release-2")
	git(t, later, "push", "origin", "HEAD:refs/heads/release-2")
	req := spec430
	req.Base = "release-2"

	bench, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), req)
	if err != nil {
		t.Fatalf("Setup() error = %v", err)
	}

	if got, tip := git(t, clone, "rev-parse", "refs/heads/"+bench.WorkBranch()), git(t, remote, "rev-parse", "release-2"); got != tip {
		t.Errorf("%s = %s, want origin's release-2 %s", bench.WorkBranch(), got, tip)
	}
}

func TestSetupCutsFromTheNamedBaseWhenOriginNamesNoDefaultBranch(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	remote, clone := filepath.Join(root, "remote.git"), filepath.Join(root, "clone")
	git(t, root, "init", "--bare", "-b", "main", remote)
	git(t, root, "clone", remote, clone)
	git(t, clone, "commit", "--allow-empty", "-m", "on release-2")
	git(t, clone, "push", "origin", "HEAD:refs/heads/release-2")
	req := spec430
	req.Base = "release-2"

	bench, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), req)
	if err != nil {
		t.Fatalf("Setup() error = %v", err)
	}

	if got, tip := git(t, clone, "rev-parse", "refs/heads/"+bench.WorkBranch()), git(t, remote, "rev-parse", "release-2"); got != tip {
		t.Errorf("%s = %s, want origin's release-2 %s", bench.WorkBranch(), got, tip)
	}
}

func TestSetupKeepsAWorkBranchItAlreadyCut(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)
	dir, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	landed := commitIn(t, dir, "431.txt")
	if err := bench.Land(t.Context(), 431); err != nil {
		t.Fatalf("Land() error = %v", err)
	}

	again := setup(t, clone)

	if got := git(t, clone, "rev-parse", "refs/heads/"+again.WorkBranch()); got != landed {
		t.Errorf("work branch after a second Setup() = %s, want the landed %s", got, landed)
	}
}

func TestSetupRefusesWhenOriginNamesNoDefaultBranch(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	remote, clone := filepath.Join(root, "remote.git"), filepath.Join(root, "clone")
	git(t, root, "init", "--bare", "-b", "main", remote)
	git(t, root, "clone", remote, clone)

	_, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), spec430)

	if err == nil || !strings.Contains(err.Error(), "origin names no default branch") || !strings.Contains(err.Error(), "git ls-remote --symref origin HEAD") {
		t.Errorf("Setup() error = %v; want it to name the missing default branch and its fix", err)
	}
}

func TestOpenGivesTheTaskAWorktreeOnABranchFromTheWorkBranchTip(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)

	dir, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	got := []string{git(t, dir, "rev-parse", "HEAD"), git(t, dir, "symbolic-ref", "--short", "HEAD")}
	want := []string{git(t, clone, "rev-parse", bench.WorkBranch()), "smith/tasks/smith/430-loop-works-in-task-worktrees/431"}
	if !slices.Equal(got, want) {
		t.Errorf("Open(431) worktree HEAD and branch = %q, want %q", got, want)
	}
}

func TestOpenLeavesTheOperatorsDirtyCheckoutAlone(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	if err := os.WriteFile(filepath.Join(clone, "wip.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := []string{git(t, clone, "symbolic-ref", "HEAD"), git(t, clone, "rev-parse", "HEAD"), git(t, clone, "status", "--porcelain")}
	bench := setup(t, clone)

	if _, err := bench.Open(t.Context(), 431); err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	after := []string{git(t, clone, "symbolic-ref", "HEAD"), git(t, clone, "rev-parse", "HEAD"), git(t, clone, "status", "--porcelain")}
	if !slices.Equal(after, before) {
		t.Errorf("operator's checkout branch, HEAD and status = %q, want them unchanged as %q", after, before)
	}
}

func TestOpenAgainReturnsTheSameWorktreeWithItsChanges(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)
	first, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("first Open() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(first, "half.txt"), []byte("half done\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	second, err := bench.Open(t.Context(), 431)

	if err != nil || second != first || git(t, second, "status", "--porcelain") != "?? half.txt" {
		t.Errorf("second Open() = %q, %v; want %q still holding half.txt", second, err, first)
	}
}

func TestLandFastForwardsTheWorkBranchToTheTasksCommits(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)
	dir, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	commitIn(t, dir, "a.txt")
	last := commitIn(t, dir, "b.txt")

	if err := bench.Land(t.Context(), 431); err != nil {
		t.Fatalf("Land() error = %v", err)
	}

	if got := git(t, clone, "rev-parse", bench.WorkBranch()); got != last {
		t.Errorf("work branch after Land() = %s, want the task's last commit %s", got, last)
	}
}

func TestLandRemovesTheTaskBranchButKeepsItsWorktree(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)
	dir, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	commitIn(t, dir, "a.txt")

	if err := bench.Land(t.Context(), 431); err != nil {
		t.Fatalf("Land() error = %v", err)
	}

	_, statErr := os.Stat(dir)
	if branches := git(t, clone, "branch", "--list", "smith/tasks/*"); statErr != nil || branches != "" {
		t.Errorf("after Land() worktree stat = %v, task branches %q; want the worktree kept and the branch gone", statErr, branches)
	}
}

func TestLandWithNoCommitsLeavesTheWorkBranchWhereItWas(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)
	before := git(t, clone, "rev-parse", bench.WorkBranch())
	if _, err := bench.Open(t.Context(), 431); err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	err := bench.Land(t.Context(), 431)

	if got := git(t, clone, "rev-parse", bench.WorkBranch()); err != nil || got != before {
		t.Errorf("Land() = %v, work branch %s; want no error and the work branch still %s", err, got, before)
	}
}

func TestLandWithNoCommitsRemovesTheTaskBranchButKeepsItsWorktree(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)
	dir, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	if err := bench.Land(t.Context(), 431); err != nil {
		t.Fatalf("Land() error = %v", err)
	}

	_, statErr := os.Stat(dir)
	if branches := git(t, clone, "branch", "--list", "smith/tasks/*"); statErr != nil || branches != "" {
		t.Errorf("after Land() worktree stat = %v, task branches %q; want the worktree kept and the branch gone", statErr, branches)
	}
}

func TestTheNextTaskStartsFromTheLandedWork(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)
	first, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("Open(431) error = %v", err)
	}
	landed := commitIn(t, first, "431.txt")
	if err := bench.Land(t.Context(), 431); err != nil {
		t.Fatalf("Land(431) error = %v", err)
	}

	next, err := bench.Open(t.Context(), 432)
	if err != nil {
		t.Fatalf("Open(432) error = %v", err)
	}

	if got := git(t, next, "rev-parse", "HEAD"); got != landed {
		t.Errorf("#432's task branch starts at %s, want #431's landed %s", got, landed)
	}
}

func TestLandRefusesADirtyTaskWorktree(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)
	before := git(t, clone, "rev-parse", bench.WorkBranch())
	dir, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	commitIn(t, dir, "a.txt")
	if err := os.WriteFile(filepath.Join(dir, "left.txt"), []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	err = bench.Land(t.Context(), 431)

	_, statErr := os.Stat(dir)
	if got := git(t, clone, "rev-parse", bench.WorkBranch()); err == nil || !strings.Contains(err.Error(), dir) || got != before || statErr != nil {
		t.Errorf("Land() = %v, work branch %s, worktree stat %v; want an error naming %s, the work branch still %s and the worktree kept", err, got, statErr, dir, before)
	}
}

func TestLandRefusesATaskBranchThatCannotFastForward(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)
	dir, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	commitIn(t, dir, "a.txt")
	moved := git(t, clone, "commit-tree", "-p", bench.WorkBranch(), "-m", "elsewhere", bench.WorkBranch()+"^{tree}")
	git(t, clone, "update-ref", "refs/heads/"+bench.WorkBranch(), moved)

	err = bench.Land(t.Context(), 431)

	if got := git(t, clone, "rev-parse", bench.WorkBranch()); err == nil || !strings.Contains(err.Error(), bench.WorkBranch()) || got != moved {
		t.Errorf("Land() = %v, work branch %s; want an error naming %s and the work branch still %s", err, got, bench.WorkBranch(), moved)
	}
}

// resolved returns path with its symlinks evaluated, so a temp dir compares equal however it was reached.
func resolved(t *testing.T, path string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSetupAdoptsALocalWorkBranchByNumberAfterTheSpecIsRenamed(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "switch", "-c", "smith/430-old-title")
	docs := commitIn(t, clone, "docs.md")
	git(t, clone, "switch", "main")

	bench := setup(t, clone)
	dir, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	got := []string{bench.WorkBranch(), git(t, dir, "rev-parse", "HEAD")}
	want := []string{"smith/430-old-title", docs}
	if !slices.Equal(got, want) {
		t.Errorf("work branch and #431's start = %q, want %q", got, want)
	}
}

func TestSetupAdoptsAWorkBranchOnlyOnOrigin(t *testing.T) {
	t.Parallel()
	clone, remote := cloned(t)
	other := filepath.Join(t.TempDir(), "other")
	git(t, filepath.Dir(other), "clone", remote, other)
	docs := commitIn(t, other, "docs.md")
	git(t, other, "push", "origin", "HEAD:refs/heads/smith/430-old-title")

	bench := setup(t, clone)

	got := []string{bench.WorkBranch(), git(t, clone, "rev-parse", "refs/heads/smith/430-old-title")}
	want := []string{"smith/430-old-title", docs}
	if !slices.Equal(got, want) {
		t.Errorf("work branch and its local tip = %q, want %q", got, want)
	}
}

func TestSetupRefusesAWorkBranchThatHasDivergedFromOrigin(t *testing.T) {
	t.Parallel()
	clone, remote := cloned(t)
	git(t, clone, "branch", "smith/430-x", "main")
	git(t, clone, "push", "origin", "smith/430-x")
	other := filepath.Join(t.TempDir(), "other")
	git(t, filepath.Dir(other), "clone", "-b", "smith/430-x", remote, other)
	commitIn(t, other, "theirs.txt")
	git(t, other, "push", "origin", "smith/430-x")
	git(t, clone, "switch", "smith/430-x")
	ours := commitIn(t, clone, "ours.txt")
	git(t, clone, "switch", "main")

	_, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), spec430)

	if got := git(t, clone, "rev-parse", "refs/heads/smith/430-x"); err == nil || !strings.Contains(err.Error(), "smith/430-x") || got != ours {
		t.Errorf("Setup() = %v, smith/430-x at %s; want an error naming smith/430-x and the branch still %s", err, got, ours)
	}
}

func TestSetupRefusesMoreThanOneBranchMatchingTheNumber(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "branch", "smith/430-a", "main")
	git(t, clone, "push", "origin", "main:refs/heads/smith/430-b")

	_, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), spec430)

	if err == nil || !strings.Contains(err.Error(), "smith/430-a") || !strings.Contains(err.Error(), "smith/430-b") {
		t.Errorf("Setup() error = %v; want it to name smith/430-a and smith/430-b", err)
	}
}

func TestSetupIgnoresBranchesOfOtherNumbers(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "branch", "smith/4301-other", "main")
	git(t, clone, "branch", "smith/43-other", "main")

	bench := setup(t, clone)

	if got, want := bench.WorkBranch(), "smith/430-loop-works-in-task-worktrees"; got != want {
		t.Errorf("WorkBranch() = %q, want %q", got, want)
	}
}

func TestSetupAdoptsALocalWorkBranchAheadOfOrigin(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "push", "origin", "main:refs/heads/smith/430-x")
	git(t, clone, "switch", "-c", "smith/430-x", "main")
	ahead := commitIn(t, clone, "ahead.txt")
	git(t, clone, "switch", "main")

	bench := setup(t, clone)

	got := []string{bench.WorkBranch(), git(t, clone, "rev-parse", "refs/heads/smith/430-x")}
	want := []string{"smith/430-x", ahead}
	if !slices.Equal(got, want) {
		t.Errorf("work branch and its tip = %q, want %q", got, want)
	}
}

func TestSetupUsesTheNamedWorkBranchExactlyAsNamed(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "switch", "-c", "worktree-loop")
	docs := commitIn(t, clone, "docs.md")
	git(t, clone, "switch", "main")
	req := spec430
	req.Branch = "worktree-loop"

	bench, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), req)
	if err != nil {
		t.Fatalf("Setup() error = %v", err)
	}
	dir, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	got := []string{bench.WorkBranch(), git(t, dir, "rev-parse", "HEAD")}
	want := []string{"worktree-loop", docs}
	if !slices.Equal(got, want) {
		t.Errorf("work branch and #431's start = %q, want %q", got, want)
	}
}

func TestSetupWithANamedWorkBranchLooksNoBranchUpByNumber(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "branch", "smith/430-a", "main")
	git(t, clone, "branch", "smith/430-b", "main")
	req := spec430
	req.Branch = "worktree-loop"

	bench, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), req)
	if err != nil {
		t.Fatalf("Setup() error = %v", err)
	}

	if got, tip := git(t, clone, "rev-parse", "refs/heads/worktree-loop"), git(t, clone, "rev-parse", "main"); bench.WorkBranch() != "worktree-loop" || got != tip {
		t.Errorf("work branch %q at %s; want worktree-loop cut at main's %s", bench.WorkBranch(), got, tip)
	}
}

func TestSetupAdoptsANamedWorkBranchOnlyOnOrigin(t *testing.T) {
	t.Parallel()
	clone, remote := cloned(t)
	other := filepath.Join(t.TempDir(), "other")
	git(t, filepath.Dir(other), "clone", remote, other)
	docs := commitIn(t, other, "docs.md")
	git(t, other, "push", "origin", "HEAD:refs/heads/worktree-loop")
	req := spec430
	req.Branch = "worktree-loop"

	if _, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), req); err != nil {
		t.Fatalf("Setup() error = %v", err)
	}

	if got := git(t, clone, "rev-parse", "refs/heads/worktree-loop"); got != docs {
		t.Errorf("worktree-loop = %s, want origin's %s", got, docs)
	}
}

func TestSetupRefusesAWorkBranchThatIsTheDefaultOrTheBaseBranch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ branch, base string }{
		{"main", ""},
		{"main", "main"},
		{"release-2", "release-2"},
		{"main", "release-2"},
	} {
		t.Run(tc.branch+" on "+tc.base, func(t *testing.T) {
			t.Parallel()
			clone, remote := cloned(t)
			git(t, clone, "push", "origin", "main:refs/heads/release-2")
			before := git(t, remote, "for-each-ref")
			req := spec430
			req.Branch, req.Base = tc.branch, tc.base

			_, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), req)

			if after := git(t, remote, "for-each-ref"); err == nil || !strings.Contains(err.Error(), tc.branch) || after != before {
				t.Errorf("Setup(branch %q, base %q) error = %v, origin's refs %q; want an error naming %s and origin's refs still %q", tc.branch, tc.base, err, after, tc.branch, before)
			}
		})
	}
}

func TestLandBringsTheTasksCommitsIntoACleanCheckoutOfTheWorkBranch(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "switch", "-c", "smith/430-loop-works-in-task-worktrees")
	bench := setup(t, clone)
	dir, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	landed := commitIn(t, dir, "431.txt")

	if err := bench.Land(t.Context(), 431); err != nil {
		t.Fatalf("Land() error = %v", err)
	}

	_, statErr := os.Stat(filepath.Join(clone, "431.txt"))
	head, status := git(t, clone, "rev-parse", "HEAD"), git(t, clone, "status", "--porcelain")
	if head != landed || status != "" || statErr != nil {
		t.Errorf("checkout after Land() is at %s with status %q and 431.txt stat %v; want it clean at %s holding 431.txt", head, status, statErr, landed)
	}
}

func TestSetupRefusesAWorkBranchCheckedOutInADirtyWorktree(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "switch", "-c", "smith/430-loop-works-in-task-worktrees")
	if err := os.WriteFile(filepath.Join(clone, "wip.txt"), []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), spec430)

	if err == nil || !strings.Contains(err.Error(), resolved(t, clone)) {
		t.Errorf("Setup() error = %v, want one naming the checkout %s", err, resolved(t, clone))
	}
}

func TestLandRefusesACheckoutOfTheWorkBranchDirtiedAfterSetup(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]string{"tracked": "notes.txt", "untracked": "wip.txt"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clone, _ := cloned(t)
			git(t, clone, "switch", "-c", "smith/430-loop-works-in-task-worktrees")
			before := commitIn(t, clone, "notes.txt")
			bench := setup(t, clone)
			dir, err := bench.Open(t.Context(), 431)
			if err != nil {
				t.Fatalf("Open() error = %v", err)
			}
			commitIn(t, dir, "431.txt")
			if err := os.WriteFile(filepath.Join(clone, edit), []byte("operator's edit\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			err = bench.Land(t.Context(), 431)

			if err == nil || !strings.Contains(err.Error(), resolved(t, clone)) {
				t.Errorf("Land() error = %v, want one naming the checkout %s", err, resolved(t, clone))
			}
			if got := git(t, clone, "rev-parse", bench.WorkBranch()); got != before {
				t.Errorf("work branch is at %s after Land(), want it still at %s", got, before)
			}
			if _, err := os.Stat(dir); err != nil {
				t.Errorf("task worktree stat after Land() = %v, want it kept", err)
			}
			git(t, clone, "rev-parse", "--verify", "refs/heads/smith/tasks/smith/430-loop-works-in-task-worktrees/431")
			if got, err := os.ReadFile(filepath.Join(clone, edit)); err != nil || string(got) != "operator's edit\n" {
				t.Errorf("operator's %s after Land() = %q, %v; want it untouched", edit, got, err)
			}
		})
	}
}

// ancestryFails runs git for real, except that a merge-base ancestry check fails with err.
type ancestryFails struct {
	err error
}

func (f ancestryFails) Run(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if slices.Contains(args, "--is-ancestor") {
		return f.err
	}
	return connection.System().Run(ctx, name, args, stdin, stdout, stderr)
}

func TestSetupKeepsTheCauseOfAFailedAncestryCheck(t *testing.T) {
	t.Parallel()
	errBroken := errors.New("repository is corrupt")
	for name, cause := range map[string]error{"operational": errBroken, "cancelled": context.Canceled} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clone, _ := cloned(t)
			git(t, clone, "branch", "smith/430-x", "main")
			git(t, clone, "push", "origin", "smith/430-x")
			git(t, clone, "switch", "smith/430-x")
			commitIn(t, clone, "ours.txt")
			git(t, clone, "switch", "main")

			_, err := workbench.Setup(t.Context(), ancestryFails{err: cause}, clone, stateOf(clone), spec430)

			if !errors.Is(err, cause) || !strings.Contains(err.Error(), "smith/430-x") || strings.Contains(err.Error(), "diverged") {
				t.Errorf("Setup() error = %v, want one naming smith/430-x and wrapping %v, not a divergence", err, cause)
			}
		})
	}
}

// behindMain returns a clone whose work branch smith/430-x sits at the seed, kept as where says (local, origin or both), and the seed, while origin's main has moved two commits past it.
func behindMain(t *testing.T, where string) (clone, seed string) {
	t.Helper()
	clone, remote := cloned(t)
	seed = git(t, clone, "rev-parse", "main")
	if where != "origin" {
		git(t, clone, "branch", "smith/430-x", "main")
	}
	if where != "local" {
		git(t, clone, "push", "origin", "main:refs/heads/smith/430-x")
	}
	other := filepath.Join(t.TempDir(), "other")
	git(t, filepath.Dir(other), "clone", remote, other)
	commitIn(t, other, "one.txt")
	commitIn(t, other, "two.txt")
	git(t, other, "push", "origin", "main")
	return clone, seed
}

func TestSetupFindsAnAdoptedWorkBranchBehindItsBase(t *testing.T) {
	t.Parallel()
	for _, where := range []string{"local", "origin", "both"} {
		t.Run(where, func(t *testing.T) {
			t.Parallel()
			clone, _ := behindMain(t, where)

			bench := setup(t, clone)

			if got, want := bench.Lag(), (workbench.Lag{Base: "main", Commits: 2}); got != want {
				t.Errorf("Lag() = %+v, want %+v", got, want)
			}
		})
	}
}

func TestSetupFindsAnAdoptedWorkBranchLevelWithOrAheadOfItsBaseNotBehind(t *testing.T) {
	t.Parallel()
	for _, ahead := range []bool{false, true} {
		t.Run(map[bool]string{false: "level", true: "ahead"}[ahead], func(t *testing.T) {
			t.Parallel()
			clone, _ := cloned(t)
			git(t, clone, "switch", "-c", "smith/430-x")
			if ahead {
				commitIn(t, clone, "ahead.txt")
			}
			git(t, clone, "switch", "main")

			bench := setup(t, clone)

			if got, want := bench.Lag(), (workbench.Lag{Base: "main"}); got != want {
				t.Errorf("Lag() = %+v, want %+v", got, want)
			}
		})
	}
}

func TestSetupComparesAFreshlyCutWorkBranchWithNothing(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)

	bench := setup(t, clone)

	if got := bench.Lag(); got != (workbench.Lag{}) {
		t.Errorf("Lag() = %+v, want the zero Lag", got)
	}
}

func TestSetupWithNoBaseComparesAnAdoptedWorkBranchWithNothing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	remote, clone := filepath.Join(root, "remote.git"), filepath.Join(root, "clone")
	git(t, root, "init", "--bare", "-b", "main", remote)
	git(t, root, "clone", remote, clone)
	git(t, clone, "commit", "--allow-empty", "-m", "seed")
	git(t, clone, "branch", "smith/430-x")

	bench := setup(t, clone)

	if got := bench.Lag(); got != (workbench.Lag{}) {
		t.Errorf("Lag() = %+v, want the zero Lag", got)
	}
}

func TestSetupReportsABaseItCannotFetch(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	git(t, clone, "branch", "smith/430-x", "main")
	req := spec430
	req.Base = "no-such-branch"

	bench, err := workbench.Setup(t.Context(), connection.System(), clone, stateOf(clone), req)
	if err != nil {
		t.Fatalf("Setup() error = %v", err)
	}

	if got := bench.Lag(); got.Base != "no-such-branch" || got.Commits != 0 || got.Err == nil || !strings.Contains(got.Err.Error(), "no-such-branch") {
		t.Errorf("Lag() = %+v, want base no-such-branch, no commits and an error naming it", got)
	}
}

func TestSetupLeavesTheWorkBranchWhereItWasWhenComparingIt(t *testing.T) {
	t.Parallel()
	for _, where := range []string{"local", "origin", "both"} {
		t.Run(where, func(t *testing.T) {
			t.Parallel()
			clone, seed := behindMain(t, where)

			setup(t, clone)

			if got := git(t, clone, "rev-parse", "refs/heads/smith/430-x"); got != seed {
				t.Errorf("smith/430-x after Setup() = %s, want it still at %s", got, seed)
			}
		})
	}
}

func TestTaskBranchNamesTheBranchOpenChecksOut(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)
	dir, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	if got, want := bench.TaskBranch(431), git(t, dir, "symbolic-ref", "--short", "HEAD"); got != want {
		t.Errorf("TaskBranch(431) = %q, want %q", got, want)
	}
}

func TestAheadCountsTheTaskBranchsCommitsBeyondTheWorkBranch(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)
	dir, err := bench.Open(t.Context(), 431)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	commitIn(t, dir, "one.txt")
	commitIn(t, dir, "two.txt")

	if got, err := bench.Ahead(t.Context(), 431); err != nil || got != 2 {
		t.Errorf("Ahead(431) = %d, %v, want 2", got, err)
	}
}

func TestAheadOfAFreshTaskBranchIsZero(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)
	if _, err := bench.Open(t.Context(), 431); err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	if got, err := bench.Ahead(t.Context(), 431); err != nil || got != 0 {
		t.Errorf("Ahead(431) = %d, %v, want 0", got, err)
	}
}

func TestAheadOfATaskWithNoBranchIsAnError(t *testing.T) {
	t.Parallel()
	clone, _ := cloned(t)
	bench := setup(t, clone)

	if got, err := bench.Ahead(t.Context(), 431); err == nil {
		t.Errorf("Ahead(431) = %d, nil, want an error for a task branch that does not exist", got)
	}
}

func TestSetupsStartedTogetherInOneCloneEachCutTheirWorkBranch(t *testing.T) {
	t.Parallel()
	clone, remote := cloned(t)
	later := filepath.Join(t.TempDir(), "later")
	git(t, filepath.Dir(later), "clone", remote, later)
	trees := make([]string, 8)
	for i := range trees {
		trees[i] = filepath.Join(t.TempDir(), "tree")
		git(t, clone, "worktree", "add", "--detach", trees[i])
	}

	for round := range 5 {
		tip := commitIn(t, later, fmt.Sprintf("round-%d.txt", round))
		git(t, later, "push", "origin", "main")
		errs := make([]error, len(trees))
		var wg sync.WaitGroup
		for i, tree := range trees {
			wg.Go(func() {
				req := workbench.Request{Number: 100*round + i + 1, Title: "together"}
				_, errs[i] = workbench.Setup(t.Context(), connection.System(), tree, t.TempDir(), req)
			})
		}
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d: Setup(#%d in %s) error = %v, want nil", round, 100*round+i+1, trees[i], err)
			}
			branch := fmt.Sprintf("refs/heads/smith/%d-together", 100*round+i+1)
			if got := git(t, clone, "rev-parse", branch); got != tip {
				t.Errorf("round %d: %s = %s, want origin's main %s", round, branch, got, tip)
			}
		}
	}
}

// fetchedBetween runs git for real, and after each fetch runs another of origin's other in the same directory.
type fetchedBetween struct {
	other string
}

func (f fetchedBetween) Run(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if err := connection.System().Run(ctx, name, args, stdin, stdout, stderr); err != nil || !slices.Contains(args, "fetch") {
		return err
	}
	dir := args[slices.Index(args, "-C")+1]
	return connection.System().Run(ctx, "git", []string{"-C", dir, "fetch", "--quiet", "origin", "refs/heads/" + f.other}, nil, io.Discard, io.Discard)
}

func TestSetupCutsAtItsBaseWhenAnotherFetchInTheCloneLandsBeforeItReadsTheTip(t *testing.T) {
	t.Parallel()
	_, remote := cloned(t)
	bare := filepath.Join(t.TempDir(), "repo.git")
	git(t, filepath.Dir(bare), "clone", "--bare", remote, bare)
	later := filepath.Join(t.TempDir(), "later")
	git(t, filepath.Dir(later), "clone", remote, later)
	git(t, later, "commit", "--allow-empty", "-m", "on release-2")
	git(t, later, "push", "origin", "HEAD:refs/heads/release-2")

	bench, err := workbench.Setup(t.Context(), fetchedBetween{other: "release-2"}, bare, t.TempDir(), spec430)
	if err != nil {
		t.Fatalf("Setup(%+v in %s) error = %v, want nil", spec430, bare, err)
	}

	if got, tip := git(t, bare, "rev-parse", "refs/heads/"+bench.WorkBranch()), git(t, remote, "rev-parse", "main"); got != tip {
		t.Errorf("%s = %s, want origin's main %s", bench.WorkBranch(), got, tip)
	}
}

func TestSetupsStartedTogetherInABareCloneEachCutAtTheirBase(t *testing.T) {
	t.Parallel()
	_, remote := cloned(t)
	bare := filepath.Join(t.TempDir(), "repo.git")
	git(t, filepath.Dir(bare), "clone", "--bare", remote, bare)
	later := filepath.Join(t.TempDir(), "later")
	git(t, filepath.Dir(later), "clone", remote, later)
	bases := []string{"main", "release-2"}

	for round := range 5 {
		tips := map[string]string{}
		for _, base := range bases {
			git(t, later, "commit", "--allow-empty", "-m", fmt.Sprintf("round %d on %s", round, base))
			git(t, later, "push", "--force", "origin", "HEAD:refs/heads/"+base)
			tips[base] = git(t, later, "rev-parse", "HEAD")
		}
		reqs := make([]workbench.Request, 8)
		for i := range reqs {
			reqs[i] = workbench.Request{Number: 100*round + i + 1, Title: "together", Base: bases[i%len(bases)]}
		}
		errs := make([]error, len(reqs))
		var wg sync.WaitGroup
		for i, req := range reqs {
			wg.Go(func() { _, errs[i] = workbench.Setup(t.Context(), connection.System(), bare, t.TempDir(), req) })
		}
		wg.Wait()

		for i, req := range reqs {
			if errs[i] != nil {
				t.Fatalf("round %d: Setup(#%d on %s) error = %v, want nil", round, req.Number, req.Base, errs[i])
			}
			branch := fmt.Sprintf("refs/heads/smith/%d-together", req.Number)
			if got := git(t, bare, "rev-parse", branch); got != tips[req.Base] {
				t.Errorf("round %d: %s = %s, want origin's %s %s", round, branch, got, req.Base, tips[req.Base])
			}
		}
	}
}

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

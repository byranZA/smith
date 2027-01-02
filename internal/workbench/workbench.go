// Package workbench owns the git a loop's execution works in: the work branch
// its tasks land on, and the task worktree and task branch each task is worked
// in, away from the operator's checkout.
package workbench

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/byranZA/smith/internal/gitlock"
	"github.com/byranZA/smith/internal/loop"
)

// errNoDefaultBranch is why Select cannot cut a work branch when origin names
// no default branch, with what fixes it.
var errNoDefaultBranch = errors.New("origin names no default branch to cut the work branch from: " +
	"give origin one (push its default branch, or point its HEAD at a branch), then check with `git ls-remote --symref origin HEAD`")

// branchRefPrefix is the namespace every branch's full ref lives in.
const branchRefPrefix = "refs/heads/"

// Runner launches a command on the machine the loop runs on. It is the system
// boundary git is reached through.
type Runner interface {
	// Run launches name with args, wiring the given stdin/stdout/stderr, and
	// returns the process error.
	Run(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error
}

// Request is what an execution's work branch is named and found by, the issue
// the execution is derived from, and the base a missing one is cut from.
type Request struct {
	Number int
	Title  string
	// Branch names the work branch exactly; empty means the one found by
	// Number, or else smith/<n>-<slug>.
	Branch string
	// Base names the branch on origin a missing work branch is cut from;
	// empty means origin's default branch.
	Base string
}

// Workbench is an execution's work branch in one repo, with the task
// worktrees its tasks are worked in.
type Workbench struct {
	git    Runner
	dir    string
	root   string
	branch string
	// baseBranch is the branch on origin the work branch was cut from, or is
	// compared with; empty when origin names no default branch.
	baseBranch string
	// common is the repo's git common directory, absolute.
	common string
	lag    Lag
}

// Lag is how far an adopted work branch was behind the tip of its base on
// origin when Setup adopted it. Its zero value is no check run: the work
// branch was freshly cut, or there was no base to compare it with.
type Lag struct {
	// Base names the branch on origin the work branch was compared with.
	Base string
	// Commits counts the base's commits the work branch lacks.
	Commits int
	// Err is why the comparison could not run; nil when it ran.
	Err error
}

// Selection identifies the work branch, its base and the commit to start from.
type Selection struct {
	workbench Workbench
	adopted   bool
	previous  string
	commit    string
}

// Commit returns the selected starting commit.
func (s Selection) Commit() string { return s.commit }

// WorkBranch returns the selected work branch name.
func (s Selection) WorkBranch() string { return s.workbench.branch }

// Base returns the branch on origin used for comparison or creation.
func (s Selection) Base() string { return s.workbench.baseBranch }

// Select resolves the work branch and fetches its starting commit without
// changing local branches or checkouts.
func Select(ctx context.Context, git Runner, dir string, req Request) (Selection, error) {
	w := Workbench{git: git, dir: dir, branch: cmp.Or(req.Branch, Branch(req.Number, req.Title))}
	w, found, err := w.resolve(ctx, req)
	if err != nil {
		return Selection{}, err
	}
	s := Selection{workbench: w}
	if found == nil {
		s.commit, err = w.fetch(ctx, w.baseBranch)
	} else {
		s.adopted = true
		s.previous, s.commit, err = w.tip(ctx, *found)
	}
	if err != nil {
		return Selection{}, err
	}
	return s, nil
}

// Apply readies the work branch at the selected commit and refuses a dirty
// checkout or a changed local tip.
func (s Selection) Apply(ctx context.Context, state string) (Workbench, error) {
	w, err := s.workbench.initialize(ctx, state)
	if err != nil {
		return Workbench{}, err
	}
	checkout, err := w.cleanCheckout(ctx)
	if err != nil {
		return Workbench{}, err
	}
	if s.previous != "" {
		if err := w.requireTip(ctx, s.previous); err != nil {
			return Workbench{}, err
		}
	}
	if s.previous != s.commit {
		if err := w.advance(ctx, checkout, s.previous, s.commit); err != nil {
			return Workbench{}, err
		}
	}
	if s.adopted {
		w.lag = w.behind(ctx, w.baseBranch)
	}
	if err := w.requireTip(ctx, s.commit); err != nil {
		return Workbench{}, err
	}
	return w, nil
}

// initialize locates the workbench's task worktrees and shared files.
func (w Workbench) initialize(ctx context.Context, state string) (Workbench, error) {
	root, err := w.worktreeRoot(ctx, state)
	if err != nil {
		return Workbench{}, err
	}
	w.root = root
	if w.common, err = w.run(ctx, w.dir, "rev-parse", "--path-format=absolute", "--git-common-dir"); err != nil {
		return Workbench{}, fmt.Errorf("find the repo's git directory: %w", err)
	}
	return w, nil
}

// requireTip refuses a work branch that no longer points at the expected commit.
func (w Workbench) requireTip(ctx context.Context, expected string) error {
	current, err := w.localTip(ctx)
	if err != nil {
		return err
	}
	if current != expected {
		return fmt.Errorf("work branch %s moved since selection: expected %s, found %s: run again", w.branch, expected, current)
	}
	return nil
}

// Resume opens the session's workbench at its validated commit without adopting new work.
func Resume(ctx context.Context, git Runner, dir, branch, base, commit string) (Workbench, error) {
	w, err := (Workbench{git: git, dir: dir, branch: branch, baseBranch: base}).initialize(ctx, "")
	if err != nil {
		return Workbench{}, err
	}
	checkout, err := w.cleanCheckout(ctx)
	if err != nil {
		return Workbench{}, err
	}
	if checkout == "" || resolved(dir) != resolved(checkout) {
		return Workbench{}, fmt.Errorf("session at %s is no longer on work branch %s", dir, branch)
	}
	if err := w.requireTip(ctx, commit); err != nil {
		return Workbench{}, err
	}
	return w, nil
}

// Setup selects and readies the work branch for req in the repo dir is inside.
func Setup(ctx context.Context, git Runner, dir, state string, req Request) (Workbench, error) {
	s, err := Select(ctx, git, dir, req)
	if err != nil {
		return Workbench{}, err
	}
	return s.Apply(ctx, state)
}

// Plan returns the work branch and base Setup would use for req, deciding them
// the same way and refusing what Setup refuses about them, but only reading:
// no branch is created or fetched, and no checkout is touched. The base is
// origin's default branch when req names none, which is an error when origin
// names no default branch.
func Plan(ctx context.Context, git Runner, dir string, req Request) (branch, base string, err error) {
	w := Workbench{git: git, dir: dir, branch: cmp.Or(req.Branch, Branch(req.Number, req.Title))}
	w, _, err = w.resolve(ctx, req)
	if err != nil {
		return "", "", err
	}
	return w.branch, w.baseBranch, nil
}

// resolve names the work branch and base and reports where the work branch exists.
func (w Workbench) resolve(ctx context.Context, req Request) (Workbench, *match, error) {
	found, err := w.find(ctx, req)
	if err != nil {
		return Workbench{}, nil, err
	}
	if found != nil {
		w.branch = found.name
	}
	w.baseBranch, err = w.base(ctx, req.Base)
	if err != nil {
		return Workbench{}, nil, err
	}
	if found == nil && w.baseBranch == "" {
		return Workbench{}, nil, errNoDefaultBranch
	}
	return w, found, nil
}

// base returns the branch a missing work branch is cut from: named, or
// origin's default branch when named is empty, which is empty itself when
// origin names none. It refuses a work branch that is origin's default branch
// or that base.
func (w Workbench) base(ctx context.Context, named string) (string, error) {
	def, err := w.defaultBranch(ctx)
	if err != nil && !errors.Is(err, errNoDefaultBranch) {
		return "", err
	}
	base := cmp.Or(named, def)
	switch w.branch {
	case def:
		return "", fmt.Errorf("work branch %s is origin's default branch: name another work branch", w.branch)
	case base:
		return "", fmt.Errorf("work branch %s is the base it is cut from: name another work branch or base", w.branch)
	}
	return base, nil
}

// WorkBranch names the work branch.
func (w Workbench) WorkBranch() string { return w.branch }

// Lag reports how far the work branch was behind its base when Setup adopted
// it.
func (w Workbench) Lag() Lag { return w.lag }

// Open returns the directory of task's worktree: the one that already has
// task's branch checked out, as an earlier attempt left it; else a landed
// task's recycled worktree, switched to a new task branch cut from the work
// branch's tip; else a new worktree on that branch. It refuses, leaving it in
// place, anything at a new worktree's path.
func (w Workbench) Open(ctx context.Context, task int) (string, error) {
	trees, err := w.worktrees(ctx)
	if err != nil {
		return "", err
	}
	if dir, ok := w.holder(trees, task); ok {
		return dir, nil
	}
	if i := slices.IndexFunc(trees, w.recycled); i >= 0 {
		dir := trees[i].dir
		if _, err := w.run(ctx, dir, "switch", "--quiet", "-c", w.TaskBranch(task), branchRefPrefix+w.branch); err != nil {
			return "", fmt.Errorf("switch worktree %s to task branch %s: %w", dir, w.TaskBranch(task), err)
		}
		return dir, nil
	}
	return w.add(ctx, task, trees)
}

// recycled reports whether t is a worktree of the execution's that a landed
// task left with no branch checked out, for the next task to reuse.
func (w Workbench) recycled(t tree) bool {
	return t.ref == "" && filepath.Dir(t.dir) == w.executionDir()
}

// add creates task's worktree on a new task branch cut from the work branch's
// tip, refusing anything already at its path, which trees, the worktrees git
// registers, says whether it is this repo's.
func (w Workbench) add(ctx context.Context, task int, trees []tree) (string, error) {
	dir := w.worktree(task)
	_, err := os.Lstat(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("look for worktree %s: %w", dir, err)
	}
	if err == nil {
		return "", w.occupied(task, dir, trees)
	}
	if _, err := w.run(ctx, w.dir, "worktree", "add", "-b", w.TaskBranch(task), dir, branchRefPrefix+w.branch); err != nil {
		return "", fmt.Errorf("add worktree %s: %w", dir, err)
	}
	return dir, nil
}

// occupied is why task's new worktree cannot be added at dir, where trees,
// the worktrees git registers, already holds something that is not task's.
func (w Workbench) occupied(task int, dir string, trees []tree) error {
	i := slices.IndexFunc(trees, func(t tree) bool { return t.dir == dir })
	if i < 0 {
		return fmt.Errorf("%s is not a worktree of this repo, so cannot hold task branch %s: move it aside, then run again", dir, w.TaskBranch(task))
	}
	return fmt.Errorf("worktree %s has %s checked out, not task branch %s: another execution left it, so finish or remove it there, then run again",
		dir, cmp.Or(strings.TrimPrefix(trees[i].ref, branchRefPrefix), "a detached HEAD"), w.TaskBranch(task))
}

// Land fast-forwards the work branch to task's branch, in the worktree that has
// it checked out when there is one, then removes task's branch, keeping its
// worktree, detached at the landed commit, for the next task to recycle. It
// refuses, changing nothing, a task worktree or work-branch checkout with
// uncommitted changes and a task branch the work branch cannot fast-forward to.
func (w Workbench) Land(ctx context.Context, task int) error {
	dir, err := w.taskTree(ctx, task)
	if err != nil {
		return err
	}
	status, err := w.run(ctx, dir, "status", "--porcelain")
	if err != nil {
		return fmt.Errorf("read the status of worktree %s: %w", dir, err)
	}
	if status != "" {
		return fmt.Errorf("worktree %s has uncommitted changes", dir)
	}
	if err := w.fastForward(ctx, task); err != nil {
		return err
	}
	if _, err := w.run(ctx, dir, "switch", "--quiet", "--detach"); err != nil {
		return fmt.Errorf("detach worktree %s from task branch %s: %w", dir, w.TaskBranch(task), err)
	}
	if _, err := w.run(ctx, w.dir, "branch", "-D", w.TaskBranch(task)); err != nil {
		return fmt.Errorf("remove task branch %s: %w", w.TaskBranch(task), err)
	}
	return nil
}

// OpenReview returns the directory of the worktree the review of the work
// branch is run in: a landed task's recycled worktree, or a new one, either
// way detached at the work branch's tip with no branch of its own, so the
// review has nothing to land. issue names a new worktree's directory.
func (w Workbench) OpenReview(ctx context.Context, issue int) (string, error) {
	trees, err := w.worktrees(ctx)
	if err != nil {
		return "", err
	}
	if i := slices.IndexFunc(trees, w.recycled); i >= 0 {
		dir := trees[i].dir
		if _, err := w.run(ctx, dir, "switch", "--quiet", "--detach", branchRefPrefix+w.branch); err != nil {
			return "", fmt.Errorf("detach worktree %s at work branch %s: %w", dir, w.branch, err)
		}
		return dir, nil
	}
	dir := w.worktree(issue)
	if _, err := os.Lstat(dir); err == nil {
		return "", fmt.Errorf("%s is not a worktree of this execution, so cannot hold the review: move it aside, then run again", dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("look for worktree %s: %w", dir, err)
	}
	if _, err := w.run(ctx, w.dir, "worktree", "add", "--detach", dir, branchRefPrefix+w.branch); err != nil {
		return "", fmt.Errorf("add worktree %s: %w", dir, err)
	}
	return dir, nil
}

// ReviewBase returns where the work branch left its base, as a commit, and
// the work branch's tip: the range the review reads. The base is fetched
// first, so a base that moved on does not count as work under review.
func (w Workbench) ReviewBase(ctx context.Context) (mergeBase, tip string, err error) {
	if w.baseBranch == "" {
		return "", "", errNoDefaultBranch
	}
	base, err := w.fetch(ctx, w.baseBranch)
	if err != nil {
		return "", "", err
	}
	if tip, err = w.run(ctx, w.dir, "rev-parse", "--verify", branchRefPrefix+w.branch+"^{commit}"); err != nil {
		return "", "", fmt.Errorf("read work branch %s: %w", w.branch, err)
	}
	if mergeBase, err = w.run(ctx, w.dir, "merge-base", tip, base); err != nil {
		return "", "", fmt.Errorf("find where work branch %s left %s: %w", w.branch, w.baseBranch, err)
	}
	return mergeBase, tip, nil
}

// ReviewStrays reports what the review left in its worktree dir, which it must
// not change: the commits HEAD carries beyond tip, or HEAD having moved off it
// without any, and the files changed.
func (w Workbench) ReviewStrays(ctx context.Context, dir, tip string) (loop.Strays, error) {
	var strays loop.Strays
	log, err := w.run(ctx, dir, "log", "--oneline", tip+"..HEAD")
	if err != nil {
		return strays, fmt.Errorf("read commits made in %s: %w", dir, err)
	}
	strays.Commits = lines(log)
	head, err := w.run(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return strays, fmt.Errorf("read HEAD of %s: %w", dir, err)
	}
	if head != tip && len(strays.Commits) == 0 {
		strays.Commits = []string{"HEAD moved to " + head + ", off the work branch tip " + tip}
	}
	status, err := w.run(ctx, dir, "status", "--porcelain")
	if err != nil {
		return strays, fmt.Errorf("read changes in %s: %w", dir, err)
	}
	strays.Changed = lines(status)
	return strays, nil
}

// lines splits out into its non-empty lines.
func lines(out string) []string {
	var got []string
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			got = append(got, line)
		}
	}
	return got
}

// FindingsFile is where the review of issue writes its findings: an absolute
// path in the repo's git common directory, so a run on a box and a run here
// agree on it.
func (w Workbench) FindingsFile(issue int) string {
	return filepath.Join(w.common, "smith", "review-"+strconv.Itoa(issue)+".json")
}

// ReportFile is where the agent working task writes its attempt report: an
// absolute path beside the findings file in the repo's git common directory.
func (w Workbench) ReportFile(task int) string {
	return filepath.Join(w.common, "smith", "report-"+strconv.Itoa(task)+".md")
}

// TaskTip returns the short sha of the commit task's branch is at, and is an
// error when the branch cannot be read.
func (w Workbench) TaskTip(ctx context.Context, task int) (string, error) {
	out, err := w.run(ctx, w.dir, "rev-parse", "--short", "--verify", branchRefPrefix+w.TaskBranch(task))
	if err != nil {
		return "", fmt.Errorf("read task branch %s: %w", w.TaskBranch(task), err)
	}
	return out, nil
}

// Finish removes the execution's recycled worktrees, those landed tasks left,
// once a run has landed every task. It leaves any worktree with a task branch
// checked out, such as a skipped task's, and refuses one holding changes.
func (w Workbench) Finish(ctx context.Context) error {
	trees, err := w.worktrees(ctx)
	if err != nil {
		return err
	}
	for _, t := range trees {
		if !w.recycled(t) {
			continue
		}
		if _, err := w.run(ctx, w.dir, "worktree", "remove", t.dir); err != nil {
			return fmt.Errorf("remove recycled worktree %s: %w", t.dir, err)
		}
	}
	return nil
}

// taskTree returns the directory of the worktree that has task's branch
// checked out, and is an error when none has.
func (w Workbench) taskTree(ctx context.Context, task int) (string, error) {
	trees, err := w.worktrees(ctx)
	if err != nil {
		return "", err
	}
	dir, ok := w.holder(trees, task)
	if !ok {
		return "", fmt.Errorf("no worktree has task branch %s checked out", w.TaskBranch(task))
	}
	return dir, nil
}

// holder returns the directory of the worktree among trees that has task's
// branch checked out, and reports whether one has.
func (w Workbench) holder(trees []tree, task int) (string, bool) {
	i := slices.IndexFunc(trees, func(t tree) bool { return t.ref == branchRefPrefix+w.TaskBranch(task) })
	if i < 0 {
		return "", false
	}
	return trees[i].dir, true
}

// Ahead counts the commits task's branch has that the work branch does not,
// and is an error when either branch cannot be read.
func (w Workbench) Ahead(ctx context.Context, task int) (int, error) {
	out, err := w.run(ctx, w.dir, "rev-list", "--count", branchRefPrefix+w.branch+".."+branchRefPrefix+w.TaskBranch(task))
	if err != nil {
		return 0, fmt.Errorf("count the commits of task branch %s: %w", w.TaskBranch(task), err)
	}
	n, err := strconv.Atoi(out)
	if err != nil {
		return 0, fmt.Errorf("count the commits of task branch %s: %w", w.TaskBranch(task), err)
	}
	return n, nil
}

// fastForward moves the work branch to task's branch tip, guarded on the
// value it was read at, and refuses when that is not a fast-forward.
func (w Workbench) fastForward(ctx context.Context, task int) error {
	old, err := w.localTip(ctx)
	if err != nil {
		return err
	}
	tip, err := w.run(ctx, w.dir, "rev-parse", "--verify", branchRefPrefix+w.TaskBranch(task))
	if err != nil {
		return fmt.Errorf("read task branch %s: %w", w.TaskBranch(task), err)
	}
	if old == tip {
		return nil
	}
	if _, err := w.run(ctx, w.dir, "merge-base", "--is-ancestor", old, tip); err != nil {
		return fmt.Errorf("work branch %s cannot fast-forward to %s: %w", w.branch, w.TaskBranch(task), err)
	}
	checkout, err := w.cleanCheckout(ctx)
	if err != nil {
		return err
	}
	return w.advance(ctx, checkout, old, tip)
}

// advance moves the work branch from old to tip, including its clean checkout.
func (w Workbench) advance(ctx context.Context, checkout, old, tip string) error {
	if checkout != "" && old != "" {
		if _, err := w.run(ctx, checkout, "merge", "--ff-only", "--no-overwrite-ignore", "--no-autostash", "--quiet", tip); err != nil {
			return fmt.Errorf("fast-forward work branch %s in %s: %w", w.branch, checkout, err)
		}
		return nil
	}
	if _, err := w.run(ctx, w.dir, "update-ref", branchRefPrefix+w.branch, tip, old); err != nil {
		return fmt.Errorf("update work branch %s: %w", w.branch, err)
	}
	return nil
}

// cleanCheckout returns the directory of the worktree that has the work branch
// checked out, or empty when none has, and refuses one with uncommitted
// changes, which landing a task would have to move.
func (w Workbench) cleanCheckout(ctx context.Context) (string, error) {
	checkout, err := w.checkout(ctx)
	if err != nil || checkout == "" {
		return "", err
	}
	status, err := w.run(ctx, checkout, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return "", fmt.Errorf("read the status of %s: %w", checkout, err)
	}
	if status != "" {
		return "", fmt.Errorf("work branch %s is checked out in %s, which has uncommitted changes: commit or stash them, then run again", w.branch, checkout)
	}
	return checkout, nil
}

// checkout returns the directory of the worktree that has the work branch
// checked out, or empty when none has.
func (w Workbench) checkout(ctx context.Context) (string, error) {
	trees, err := w.worktrees(ctx)
	if err != nil {
		return "", err
	}
	for _, t := range trees {
		if t.ref == branchRefPrefix+w.branch {
			return t.dir, nil
		}
	}
	return "", nil
}

// tree is a worktree git registers for the repo, the full ref of the branch
// it has checked out, empty when none is, and whether it is a bare repo, as
// git marks the main one of a bare repo from any of its worktrees.
type tree struct {
	dir, ref string
	bare     bool
}

// worktrees returns every worktree git registers for the repo.
func (w Workbench) worktrees(ctx context.Context) ([]tree, error) {
	out, err := w.run(ctx, w.dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("list worktrees: %w", err)
	}
	var trees []tree
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if dir, ok := strings.CutPrefix(line, "worktree "); ok {
			trees = append(trees, tree{dir: dir})
		}
		if ref, ok := strings.CutPrefix(line, "branch "); ok && len(trees) > 0 {
			trees[len(trees)-1].ref = ref
		}
		if line == "bare" && len(trees) > 0 {
			trees[len(trees)-1].bare = true
		}
	}
	return trees, nil
}

// match is a branch that is a work branch by name, and where it exists.
type match struct {
	name            string
	local, onOrigin bool
}

// find returns the one branch, local or on origin, that req's work branch can
// be: the one req.Branch names or, when it names none, a work branch of req's
// number by name. It returns nil when there is none, and more than one is an
// error naming each.
func (w Workbench) find(ctx context.Context, req Request) (*match, error) {
	prefix, owns := "smith/", func(name string) bool { return belongs(name, req.Number) }
	if req.Branch != "" {
		prefix, owns = req.Branch, func(name string) bool { return name == req.Branch }
	}
	local, err := w.run(ctx, w.dir, "for-each-ref", "--format=%(refname)", branchRefPrefix+prefix)
	if err != nil {
		return nil, fmt.Errorf("list local branches under %s: %w", prefix, err)
	}
	remote, err := w.run(ctx, w.dir, "ls-remote", "origin", branchRefPrefix+prefix+"*")
	if err != nil {
		return nil, fmt.Errorf("list origin's branches under %s: %w", prefix, err)
	}
	found := map[string]*match{}
	note := func(name string) *match {
		if found[name] == nil {
			found[name] = &match{name: name}
		}
		return found[name]
	}
	for _, name := range owned(strings.Lines(local), owns) {
		note(name).local = true
	}
	for _, name := range owned(lsRemoteRefs(remote), owns) {
		note(name).onOrigin = true
	}
	names := slices.Sorted(maps.Keys(found))
	switch len(names) {
	case 0:
		return nil, nil
	case 1:
		return found[names[0]], nil
	default:
		return nil, fmt.Errorf("more than one branch is a work branch of #%d: %s", req.Number, strings.Join(names, ", "))
	}
}

// owned returns the names of the branches among refs that owns accepts.
func owned(refs iter.Seq[string], owns func(name string) bool) []string {
	var mine []string
	for ref := range refs {
		name, ok := strings.CutPrefix(strings.TrimSpace(ref), branchRefPrefix)
		if ok && owns(name) {
			mine = append(mine, name)
		}
	}
	return mine
}

// lsRemoteRefs yields the ref of each line of git ls-remote's output.
func lsRemoteRefs(out string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for line := range strings.Lines(out) {
			_, ref, _ := strings.Cut(line, "\t")
			if !yield(ref) {
				return
			}
		}
	}
}

// localTip reads the work branch's current local commit.
func (w Workbench) localTip(ctx context.Context) (string, error) {
	tip, err := w.run(ctx, w.dir, "rev-parse", "--verify", branchRefPrefix+w.branch)
	if err != nil {
		return "", fmt.Errorf("read work branch %s: %w", w.branch, err)
	}
	return tip, nil
}

// tip returns the local tip, if any, and the commit to adopt for m.
func (w Workbench) tip(ctx context.Context, m match) (string, string, error) {
	var ours string
	if m.local {
		var err error
		ours, err = w.localTip(ctx)
		if err != nil {
			return "", "", err
		}
	}
	if !m.onOrigin {
		return ours, ours, nil
	}
	theirs, err := w.fetch(ctx, m.name)
	if err != nil {
		return "", "", err
	}
	if !m.local {
		return "", theirs, nil
	}
	for _, pair := range [][2]string{{ours, theirs}, {theirs, ours}} {
		behind, err := w.isAncestor(ctx, pair[0], pair[1])
		if err != nil {
			return "", "", fmt.Errorf("compare work branch %s with origin's copy: %w", m.name, err)
		}
		if behind {
			return ours, pair[1], nil
		}
	}
	return "", "", fmt.Errorf("work branch %s has diverged from origin's copy: reconcile the two, then run again", m.name)
}

// behind compares the work branch with the tip of base on origin, fetched for
// the purpose, without moving it. An empty base is no check run.
func (w Workbench) behind(ctx context.Context, base string) Lag {
	if base == "" {
		return Lag{}
	}
	lag := Lag{Base: base}
	tip, err := w.fetch(ctx, base)
	if err != nil {
		lag.Err = err
		return lag
	}
	out, err := w.run(ctx, w.dir, "rev-list", "--count", branchRefPrefix+w.branch+".."+tip)
	if err != nil {
		lag.Err = fmt.Errorf("count origin's %s commits work branch %s lacks: %w", base, w.branch, err)
		return lag
	}
	if lag.Commits, err = strconv.Atoi(out); err != nil {
		lag.Err = fmt.Errorf("count origin's %s commits work branch %s lacks: %w", base, w.branch, err)
	}
	return lag
}

// isAncestor reports whether commit a is an ancestor of, or the same as,
// commit b. Only git's exit status 1 is a no; any other failure is an error.
func (w Workbench) isAncestor(ctx context.Context, a, b string) (bool, error) {
	_, err := w.run(ctx, w.dir, "merge-base", "--is-ancestor", a, b)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, nil
	default:
		return false, err
	}
}

// fetch fetches branch from origin into origin/<branch> and returns its tip
// there, reading neither FETCH_HEAD nor anything else a concurrent fetch in the
// clone could replace with another branch. It reruns a fetch that lost the race
// to update origin/<branch> to a concurrent one.
func (w Workbench) fetch(ctx context.Context, branch string) (string, error) {
	tracking := "refs/remotes/origin/" + branch
	if err := gitlock.Retry(ctx, func() error {
		_, err := w.run(ctx, w.dir, "fetch", "--quiet", "--no-write-fetch-head", "origin", "+"+branchRefPrefix+branch+":"+tracking)
		return err
	}); err != nil {
		return "", fmt.Errorf("fetch origin's %s: %w", branch, err)
	}
	tip, err := w.run(ctx, w.dir, "rev-parse", "--verify", tracking+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("read origin's %s: %w", branch, err)
	}
	return tip, nil
}

// defaultBranch asks origin, over git alone, which branch its HEAD names. A
// clone's own origin/HEAD is not consulted: a bare clone never sets it.
func (w Workbench) defaultBranch(ctx context.Context) (string, error) {
	out, err := w.run(ctx, w.dir, "ls-remote", "--symref", "origin", "HEAD")
	if err != nil {
		return "", fmt.Errorf("find origin's default branch: %w", err)
	}
	for line := range strings.Lines(out) {
		ref, ok := strings.CutPrefix(strings.TrimSpace(line), "ref: "+branchRefPrefix)
		if name, isHead := strings.CutSuffix(ref, "\tHEAD"); ok && isHead {
			return name, nil
		}
	}
	return "", errNoDefaultBranch
}

// worktreeRoot returns the directory the repo's task worktrees live in: under
// the git common directory when git marks the repo bare, whichever of its
// worktrees dir is, and otherwise under state, in a directory named for the
// checkout and its git common directory, so no checkout encloses one.
func (w Workbench) worktreeRoot(ctx context.Context, state string) (string, error) {
	common, err := w.run(ctx, w.dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("find the repo's git directory: %w", err)
	}
	trees, err := w.worktrees(ctx)
	if err != nil {
		return "", err
	}
	if trees[0].bare {
		return filepath.Join(common, "smith", "worktrees"), nil
	}
	sum := sha256.Sum256([]byte(common))
	return resolved(filepath.Join(state, "worktrees", filepath.Base(trees[0].dir)+"-"+hex.EncodeToString(sum[:4]))), nil
}

// resolved returns path with the symbolic links in its deepest existing
// ancestor evaluated, as git records a worktree's path, creating nothing.
func resolved(path string) string {
	real, err := filepath.EvalSymlinks(path)
	if err == nil {
		return real
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(resolved(parent), filepath.Base(path))
}

// executionDir returns the directory the execution's task worktrees live in,
// at the work branch's own path under the repo's worktree root. Git refuses a
// branch name that is not a path of plain segments, or that nests in another
// branch, so no two work branches share a directory.
func (w Workbench) executionDir() string {
	return filepath.Join(w.root, filepath.FromSlash(w.branch))
}

// worktree returns where a new worktree cut for task lives, in the
// execution's directory.
func (w Workbench) worktree(task int) string {
	return filepath.Join(w.executionDir(), strconv.Itoa(task))
}

// TaskBranch names task's branch, in a namespace of smith's own beside the
// work branch it is cut from.
func (w Workbench) TaskBranch(task int) string {
	return "smith/tasks/" + w.branch + "/" + strconv.Itoa(task)
}

// run runs git in dir with args and returns its trimmed output, or an error
// carrying what git said on stderr.
func (w Workbench) run(ctx context.Context, dir string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	if err := w.git.Run(ctx, "git", append([]string{"-C", dir}, args...), nil, &stdout, &stderr); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/agent"
	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/repofile"
	"github.com/byranZA/smith/internal/workbench"
)

// fakeTracker answers `gh` from recorded JSON keyed by issue number.
type fakeTracker struct {
	partOf map[string]string
	issues map[string]string
	stderr string
	// labels are the labels the repo has, as gh's label list gives them.
	labels []string
	// labelErr fails gh's label list with what gh said, when set.
	labelErr string
	ran      []string
}

func (f *fakeTracker) Run(_ context.Context, name string, args []string, _ io.Reader, stdout, stderr io.Writer) error {
	f.ran = append(f.ran, name+" "+strings.Join(args, " "))
	if f.stderr != "" {
		if _, err := io.WriteString(stderr, f.stderr); err != nil {
			return err
		}
		return errors.New("exit status 4")
	}
	if name == "gh" && len(args) > 1 && args[0] == "repo" && args[1] == "view" {
		_, err := io.WriteString(stdout, `{"nameWithOwner":"byranZA/smith"}`)
		return err
	}
	if name == "gh" && len(args) > 1 && args[0] == "label" && args[1] == "list" {
		return f.labelList(stdout, stderr)
	}
	if name == "gh" && len(args) > 1 && args[0] == "issue" && args[1] == "comment" {
		_, err := io.WriteString(stdout, "https://github.com/byranZA/smith/issues/42#issuecomment-1")
		return err
	}
	if name == "gh" && len(args) > 1 && (args[0] == "api" && args[1] == "-X" || args[0] == "issue" && args[1] == "edit") {
		return nil
	}
	if name == "gh" && len(args) > 1 && args[0] == "issue" && args[1] == "list" {
		if reply, ok := f.partOf[strings.Join(args, " ")]; ok {
			_, err := io.WriteString(stdout, reply)
			return err
		}
		_, err := io.WriteString(stdout, "[]")
		return err
	}
	if name != "gh" || len(args) < 3 || args[0] != "issue" || args[1] != "view" {
		return fmt.Errorf("unexpected command %s %v", name, args)
	}
	reply, ok := f.issues[args[2]]
	if !ok {
		if _, err := io.WriteString(stderr, "GraphQL: Could not resolve to an issue or pull request with the number of "+args[2]+". (repository.issue)\n"); err != nil {
			return err
		}
		return errors.New("exit status 1")
	}
	_, err := io.WriteString(stdout, reply)
	return err
}

// onlyDiscovered reports whether the tracker was only asked to identify the work branch.
func (f *fakeTracker) onlyDiscovered(number string) bool {
	return len(f.ran) == 2 && strings.HasPrefix(f.ran[0], "gh issue view "+number+" ") &&
		strings.HasPrefix(f.ran[1], "gh issue list ") && strings.Contains(f.ran[1], `"Part of #`+number+`"`)
}

// labelList answers gh's label list with the repo's labels, or fails it with labelErr.
func (f *fakeTracker) labelList(stdout, stderr io.Writer) error {
	if f.labelErr != "" {
		if _, err := io.WriteString(stderr, f.labelErr); err != nil {
			return err
		}
		return errors.New("exit status 1")
	}
	names := make([]string, 0, len(f.labels))
	for _, l := range f.labels {
		names = append(names, fmt.Sprintf(`{"name":%q}`, l))
	}
	_, err := io.WriteString(stdout, "["+strings.Join(names, ",")+"]")
	return err
}

func specJSON(children ...int) string {
	var nodes []string
	for _, n := range children {
		nodes = append(nodes, fmt.Sprintf(`{"number":%d,"state":"OPEN","title":"t"}`, n))
	}
	return `{"number":42,"title":"Spec: the loop","state":"OPEN","body":"","labels":[{"name":"spec"}],"subIssues":{"nodes":[` + strings.Join(nodes, ",") + `]}}`
}

func taskJSON(n int, state, label string, blockedBy ...int) string {
	var nodes []string
	for _, b := range blockedBy {
		nodes = append(nodes, fmt.Sprintf(`{"number":%d,"state":"OPEN"}`, b))
	}
	return fmt.Sprintf(`{"number":%d,"title":"Task %d","state":%q,"body":"","labels":[{"name":%q}],"blockedBy":{"nodes":[%s]}}`, n, n, state, label, strings.Join(nodes, ","))
}

// inRepo gives w a fresh git repo with no repo file when the test left its repo out.
func inRepo(t *testing.T, w loopWiring) loopWiring {
	t.Helper()
	if w.git == nil {
		root := t.TempDir()
		w.git = toplevelGit{root: root}
		w.workdir = func() (string, error) { return root, nil }
	}
	if w.home == nil {
		w = withLoopFile(t, w, "")
	}
	if w.pusher == nil {
		w.pusher = (&fakeOrigin{}).at
	}
	if w.source == nil {
		w.source = fakeSource(fakeBench)
	}
	if w.term == nil {
		w.term = &scriptedTerminal{attended: true}
	}
	return w
}

// fakeOrigin stands in for origin, recording each push as the branch and the directory it was pushed from, and failing each with err when set.
type fakeOrigin struct {
	pushed []string
	err    error
}

func (f *fakeOrigin) at(dir string) loop.Pusher { return originAt{origin: f, dir: dir} }

// originAt is a push to a fakeOrigin from dir.
type originAt struct {
	origin *fakeOrigin
	dir    string
}

func (o originAt) Push(_ context.Context, branch string) error {
	o.origin.pushed = append(o.origin.pushed, branch+" from "+o.dir)
	return o.origin.err
}

// fakeSource supplies the fixture's instructions and defers the fake bench until setup.
func fakeSource(bench func(context.Context, string, workbench.Request) (loop.Bench, workbench.Lag, error)) func(context.Context, string, workbench.Request) (runSource, error) {
	return func(ctx context.Context, dir string, req workbench.Request) (runSource, error) {
		repo := repofile.At(dir)
		file, err := repofile.Load(repo)
		if err != nil {
			return runSource{}, fmt.Errorf("resolve loop settings: %w", err)
		}
		prompt, err := promptIn(repo)
		if err != nil {
			return runSource{}, err
		}
		review, ejected, err := reviewPromptIn(repo)
		if err != nil {
			return runSource{}, err
		}
		return runSource{
			branch:       cmp.Or(req.Branch, workbench.Branch(req.Number, req.Title)),
			base:         cmp.Or(req.Base, "main"),
			instructions: instructions{file: file, prompt: prompt, review: review, ejected: ejected},
			apply: func(ctx context.Context) (loop.Bench, workbench.Lag, error) {
				return bench(ctx, dir, req)
			},
		}, nil
	}
}

// fakeBench sets up a bench of benchAt for req, refusing to when the request names no spec.
func fakeBench(_ context.Context, _ string, req workbench.Request) (loop.Bench, workbench.Lag, error) {
	if req.Number == 0 {
		return nil, workbench.Lag{}, errors.New("no spec to name a work branch after")
	}
	return benchAt{branch: workbench.Branch(req.Number, req.Title)}, workbench.Lag{}, nil
}

// benchAt is a bench on branch whose task worktrees sit under /bench and land without fault.
type benchAt struct {
	noReview
	branch string
}

func (b benchAt) WorkBranch() string { return b.branch }

func (benchAt) Open(_ context.Context, task int) (string, error) {
	return fmt.Sprintf("/bench/%d", task), nil
}

func (benchAt) Land(context.Context, int) error { return nil }

func (benchAt) Finish(context.Context) error { return nil }

func (b benchAt) TaskBranch(task int) string { return fmt.Sprintf("smith/tasks/%s/%d", b.branch, task) }

func (benchAt) Ahead(context.Context, int) (int, error) { return 0, nil }

func (benchAt) ReportFile(task int) string {
	return filepath.Join(os.TempDir(), "smith-fake", fmt.Sprintf("report-%d.md", task))
}

func (benchAt) TaskTip(context.Context, int) (string, error) { return "abc1234", nil }

// onPath finds every program, as a machine with all agents installed would.
func onPath(name string) (string, error) { return "/usr/local/bin/" + name, nil }

// offPath finds no program, as a relayed smith's stripped PATH finds no agent.
func offPath(name string) (string, error) { return "", fmt.Errorf("%s: not found", name) }

// fakeAgent is a launcher whose agent closes the task its prompt names.
type fakeAgent struct {
	gh     *fakeTracker
	handed []string
}

func (f *fakeAgent) Launch(_ context.Context, cmd agent.Command) error {
	prompt := cmd.Args[len(cmd.Args)-1]
	for n, issue := range f.gh.issues {
		if n != "42" && strings.Contains(prompt, "issue **#"+n+" ") {
			f.handed = append(f.handed, n)
			f.gh.issues[n] = strings.Replace(issue, `"state":"OPEN"`, `"state":"CLOSED"`, 1)
		}
	}
	return nil
}

// idleAgent is a launcher whose agent finishes without closing its task, counting its runs.
type idleAgent struct{ runs int }

func (i *idleAgent) Launch(context.Context, agent.Command) error {
	i.runs++
	return nil
}

// recordingAgent is a fakeAgent that also records every command it was handed.
type recordingAgent struct {
	fakeAgent
	commands []agent.Command
}

func (r *recordingAgent) Launch(ctx context.Context, cmd agent.Command) error {
	r.commands = append(r.commands, cmd)
	return r.fakeAgent.Launch(ctx, cmd)
}

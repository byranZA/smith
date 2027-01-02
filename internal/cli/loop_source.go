package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/preset"
	"github.com/byranZA/smith/internal/repofile"
	"github.com/byranZA/smith/internal/session"
	"github.com/byranZA/smith/internal/tracker"
	"github.com/byranZA/smith/internal/workbench"
)

// instructions holds the repo settings and prompts for one run.
type instructions struct {
	file    repofile.File
	prompt  loop.Prompt
	review  loop.ReviewPrompt
	ejected bool
}

// runSource pairs the instructions with the workbench they were read from.
type runSource struct {
	instructions
	selection workbench.Selection
	discovery tracker.Discovery
	branch    string
	base      string
	apply     func(context.Context) (loop.Bench, workbench.Lag, error)
}

// committedInstructions reads and validates the repo file and both prompts at ref.
func committedInstructions(ctx context.Context, git repofile.Runner, dir, ref string) (instructions, error) {
	commit, err := repofile.Committed(ctx, git, dir, ref)
	if err != nil {
		return instructions{}, fmt.Errorf("resolve loop settings: %w", err)
	}
	result := instructions{file: commit.File, prompt: loop.BuiltinPrompt(), review: loop.BuiltinReviewPrompt(), ejected: commit.ReviewEjected}
	if commit.Ejected {
		result.prompt, err = loop.ParsePrompt(ref+":.smith/prompt.md", commit.Prompt)
		if err != nil {
			return instructions{}, fmt.Errorf("load loop prompt: %w", err)
		}
	}
	if commit.ReviewEjected {
		result.review, err = loop.ParseReviewPrompt(ref+":.smith/review.md", commit.ReviewPrompt)
		if err != nil {
			return instructions{}, fmt.Errorf("load review prompt: %w", err)
		}
	}
	return result, nil
}

// runTarget supplies the repo and agent environment for a foreground run or a box session.
type runTarget struct {
	gh          tracker.Runner
	workdir     func(context.Context) (string, error)
	source      func(context.Context, string, workbench.Request) (runSource, error)
	lookPath    func(branch, name string) (string, error)
	refuseStack func(*cobra.Command, loop.Settings) error
	configure   func(checkedRun) error
}

// localTarget locates the repo and agents where the loop runs.
func (w loopWiring) localTarget() runTarget {
	return runTarget{
		gh: w.gh,
		workdir: func(ctx context.Context) (string, error) {
			if _, err := w.repo(ctx); err != nil {
				return "", fmt.Errorf("resolve loop settings: %w", err)
			}
			dir, err := w.workdir()
			if err != nil {
				return "", fmt.Errorf("find the repo to work in: %w", err)
			}
			return dir, nil
		},
		source:      w.source,
		lookPath:    func(_, name string) (string, error) { return w.lookPath(name) },
		refuseStack: w.refuseHeldStack,
	}
}

// selectSource finds the execution's work branch before admitting tasks under its labels.
func (t runTarget) selectSource(ctx context.Context, ref tracker.Ref, branch, base string) (runSource, error) {
	dir, err := t.workdir(ctx)
	if err != nil {
		return runSource{}, err
	}
	discovery, err := discover(ctx, t.gh, ref)
	if err != nil {
		return runSource{}, fmt.Errorf("find the work branch issue: %w", err)
	}
	number, title := discovery.WorkBranchIssue()
	source, err := t.source(ctx, dir, workbench.Request{Number: number, Title: title, Branch: branch, Base: base})
	source.discovery = discovery
	return source, err
}

// checkedRun holds the validated source and the execution to start.
type checkedRun struct {
	admission
	source   runSource
	settings loop.Settings
	presets  preset.Choice
	noReview bool
}

// preflight validates a run before moving the work branch. A refusal after admission
// retains the execution so the foreground loop can report the abort.
func (t runTarget) preflight(cmd *cobra.Command, ref tracker.Ref, flags loop.Flags, branch, base string, interactive bool, personal loopfile.File) (checkedRun, error) {
	settings, presets, err := loop.ResolvePersonal(flags, personal)
	if err != nil {
		return checkedRun{}, fmt.Errorf("resolve loop settings: %w", err)
	}
	source, err := t.selectSource(cmd.Context(), ref, branch, base)
	if err != nil {
		return checkedRun{}, err
	}
	settings, err = settings.WithRepo(flags, source.file)
	if err != nil {
		return checkedRun{}, fmt.Errorf("resolve loop settings: %w", err)
	}
	if err := t.refuseStack(cmd, settings); err != nil {
		return checkedRun{}, err
	}
	admitted, err := admit(cmd, source.discovery, settings, t.gh, interactive)
	if err != nil {
		return checkedRun{}, err
	}
	run := checkedRun{admission: admitted, source: source, settings: settings, presets: presets}
	if flags.NoReview {
		_, run.noReview = presets.Review()
		run.presets = presets.WithoutReview()
	}
	lookPath := func(name string) (string, error) { return t.lookPath(source.branch, name) }
	if err := checkAgents(cmd, run.presets, run.execution, interactive, source.ejected, lookPath); err != nil {
		return run, err
	}
	if t.configure != nil {
		if err := t.configure(run); err != nil {
			return run, err
		}
	}
	if err := run.recheck(cmd.Context(), settings.Labels(), interactive); err != nil {
		return run, err
	}
	return run, nil
}

// discover resolves a local issue and its relationships before applying triage labels.
func discover(ctx context.Context, gh tracker.Runner, ref tracker.Ref) (tracker.Discovery, error) {
	github := tracker.NewGitHub(gh, tracker.Labels{})
	number, err := github.Local(ctx, ref)
	if err != nil {
		return tracker.Discovery{}, fmt.Errorf("find the issue to work: %w", err)
	}
	discovery, err := github.Discover(ctx, number)
	if err != nil {
		return tracker.Discovery{}, fmt.Errorf("read relationships of #%d: %w", number, err)
	}
	return discovery, nil
}

// sessionSource reads the validated commit and guards the handoff without selecting again.
func (w loopWiring) sessionSource(snapshot session.Snapshot) func(context.Context, string, workbench.Request) (runSource, error) {
	return func(ctx context.Context, dir string, req workbench.Request) (runSource, error) {
		if snapshot.Commit == "" || req.Branch == "" {
			return runSource{}, fmt.Errorf("missing session work branch or starting commit")
		}
		files, err := committedInstructions(ctx, w.git, dir, snapshot.Commit)
		if err != nil {
			return runSource{}, err
		}
		apply := func(ctx context.Context) (loop.Bench, workbench.Lag, error) {
			bench, err := workbench.Resume(ctx, w.git, dir, req.Branch, snapshot.Base, snapshot.Commit)
			if err != nil {
				return nil, workbench.Lag{}, fmt.Errorf("resume session: %w", err)
			}
			return bench, bench.Lag(), nil
		}
		return runSource{instructions: files, branch: req.Branch, base: snapshot.Base, apply: apply}, nil
	}
}

// selectCommit reads the instructions at the chosen tip and retains the selection for startup.
func selectCommit(ctx context.Context, git workbench.Runner, reader repofile.Runner, dir string, req workbench.Request) (runSource, error) {
	selection, err := workbench.Select(ctx, git, dir, req)
	if err != nil {
		return runSource{}, fmt.Errorf("select the work branch for #%d: %w", req.Number, err)
	}
	files, err := committedInstructions(ctx, reader, dir, selection.Commit())
	if err != nil {
		return runSource{}, err
	}
	return runSource{instructions: files, selection: selection, branch: selection.WorkBranch(), base: selection.Base()}, nil
}

// systemSource reads the selected commit and defers workbench setup until after preflight.
func systemSource(getenv func(string) string) func(context.Context, string, workbench.Request) (runSource, error) {
	return func(ctx context.Context, dir string, req workbench.Request) (runSource, error) {
		git := connection.System()
		source, err := selectCommit(ctx, git, git, dir, req)
		if err != nil {
			return runSource{}, err
		}
		selection := source.selection
		source.apply = func(ctx context.Context) (loop.Bench, workbench.Lag, error) {
			state, err := workbench.StateHome(getenv)
			if err != nil {
				return nil, workbench.Lag{}, fmt.Errorf("set up the work branch for #%d: %w", req.Number, err)
			}
			bench, err := selection.Apply(ctx, state)
			if err != nil {
				return nil, workbench.Lag{}, fmt.Errorf("set up the work branch for #%d: %w", req.Number, err)
			}
			return bench, bench.Lag(), nil
		}
		return source, nil
	}
}

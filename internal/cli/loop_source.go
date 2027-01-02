package cli

import (
	"context"
	"fmt"

	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/loop"
	"github.com/byranZA/smith/internal/repofile"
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
	apply func(context.Context) (loop.Bench, workbench.Lag, error)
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

// selectSource finds the execution's work branch before admitting tasks under its labels.
func (w loopWiring) selectSource(ctx context.Context, ref tracker.Ref, branch, base string) (runSource, error) {
	if _, err := w.repo(ctx); err != nil {
		return runSource{}, fmt.Errorf("resolve loop settings: %w", err)
	}
	dir, err := w.workdir()
	if err != nil {
		return runSource{}, fmt.Errorf("find the repo to work in: %w", err)
	}
	github := tracker.NewGitHub(w.gh, tracker.Labels{})
	number, err := github.Local(ctx, ref)
	if err != nil {
		return runSource{}, fmt.Errorf("find the issue to work: %w", err)
	}
	number, title, err := github.WorkBranchIssue(ctx, number)
	if err != nil {
		return runSource{}, fmt.Errorf("find the work branch issue: %w", err)
	}
	return w.source(ctx, dir, workbench.Request{Number: number, Title: title, Branch: branch, Base: base})
}

// systemSource reads the selected commit and defers workbench setup until after preflight.
func systemSource(getenv func(string) string) func(context.Context, string, workbench.Request) (runSource, error) {
	return func(ctx context.Context, dir string, req workbench.Request) (runSource, error) {
		git := connection.System()
		selection, err := workbench.Select(ctx, git, dir, req)
		if err != nil {
			return runSource{}, fmt.Errorf("select the work branch for #%d: %w", req.Number, err)
		}
		instructions, err := committedInstructions(ctx, git, dir, selection.Commit())
		if err != nil {
			return runSource{}, err
		}
		apply := func(ctx context.Context) (loop.Bench, workbench.Lag, error) {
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
		return runSource{instructions: instructions, apply: apply}, nil
	}
}

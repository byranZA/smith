package session_test

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/session"
)

func TestStartAppliesTheSelectionBeforeCreatingTheCheckout(t *testing.T) {
	t.Parallel()
	tmux := &tmuxServer{}
	env := smithEnv(t, tmux)
	bare := filepath.Join(env.Workspace, "smith", "repo.git")
	req := session.StartRequest{
		Repo: "smith", Branch: "spec-42", Command: loopCommand,

		Apply: func(ctx context.Context, dir string) error {
			if dir != "" {
				t.Errorf("Start(new) passed Apply %q, want empty path", dir)
			}
			return env.Git.Run(ctx, "git", []string{"-C", bare, "branch", "spec-42", "main"}, nil, io.Discard, io.Discard)
		},
	}
	if _, err := session.Start(t.Context(), env, req); err != nil {
		t.Fatalf("Start(new spec-42) error = %v", err)
	}
	dir := filepath.Join(env.Workspace, "smith", "worktrees", "spec-42")
	if got := gitOut(t, dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "spec-42" {
		t.Errorf("Start(new spec-42) checked out %q, want spec-42", got)
	}
}

func TestStartCutsTheBranchWhenApplyLeavesItAbsent(t *testing.T) {
	t.Parallel()
	env := smithEnv(t, &tmuxServer{})
	req := session.StartRequest{
		Repo: "smith", Branch: "spec-42", Command: loopCommand,
		Apply: func(context.Context, string) error { return nil },
	}
	if _, err := session.Start(t.Context(), env, req); err != nil {
		t.Fatalf("Start(new spec-42) error = %v", err)
	}
	dir := filepath.Join(env.Workspace, "smith", "worktrees", "spec-42")
	if got := gitOut(t, dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "spec-42" {
		t.Errorf("Start(new spec-42) checked out %q, want spec-42", got)
	}
}

func TestSnapshotReturnsTheValidatedInputsOfTheLaunchingSession(t *testing.T) {
	t.Parallel()
	env := smithEnv(t, &tmuxServer{})
	bare := filepath.Join(env.Workspace, "smith", "repo.git")
	commit := gitOut(t, bare, "rev-parse", "main")
	req := session.StartRequest{
		Repo: "smith", Branch: "spec-42", Command: loopCommand,
		Snapshot: session.Snapshot{Commit: commit, Base: "main", LoopFile: []byte("limits: {agent_runs: 3}")},
	}
	if _, err := session.Start(t.Context(), env, req); err != nil {
		t.Fatalf("Start(spec-42) error = %v", err)
	}
	dir := filepath.Join(env.Workspace, "smith", "worktrees", "spec-42")
	got, err := openRecord(t, dir).Snapshot()
	want := session.Snapshot{Commit: commit, Base: "main", LoopFile: []byte("limits: {agent_runs: 3}")}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Snapshot(%q) = %+v, %v, want %+v, nil", dir, got, err, want)
	}
}

func TestStartRefusesALoopOnALiveBranchWithoutApply(t *testing.T) {
	t.Parallel()
	env := smithEnv(t, &tmuxServer{})
	startLoop(t, env)
	req := session.StartRequest{Repo: "smith", Branch: "spec-42", Command: loopCommand}
	_, err := session.Start(t.Context(), env, req)
	if err == nil || !strings.Contains(err.Error(), "session smith-spec-42 is live on branch spec-42") {
		t.Errorf("Start(live spec-42) error = %v, want live branch refusal", err)
	}
}

func TestStartRefusesASelectionOnALiveBranchBeforeApply(t *testing.T) {
	t.Parallel()
	tmux := &tmuxServer{}
	env := smithEnv(t, tmux)
	dir := startLoop(t, env)
	req := session.StartRequest{
		Repo: "smith", Branch: "spec-42", Command: loopCommand,
		Snapshot: session.Snapshot{Commit: "incoming"},
		Apply: func(context.Context, string) error {
			t.Error("Start(live spec-42) called Apply, want refusal before applying")
			return nil
		},
	}
	_, err := session.Start(t.Context(), env, req)
	if err == nil || !strings.Contains(err.Error(), "session smith-spec-42 is live on branch spec-42") {
		t.Errorf("Start(live spec-42) error = %v, want live branch refusal", err)
	}
	if n := tmux.ran("new-session"); n != 1 {
		t.Errorf("Start(live spec-42) launched %d sessions, want only the original", n)
	}
	got, err := openRecord(t, dir).Snapshot()
	if err != nil || !reflect.DeepEqual(got, session.Snapshot{}) {
		t.Errorf("Snapshot(%q) after refusal = %+v, %v, want original empty snapshot", dir, got, err)
	}
}

func TestStartPassesTheStoppedCheckoutToApply(t *testing.T) {
	t.Parallel()
	tmux := &tmuxServer{}
	env := smithEnv(t, tmux)
	dir, err := filepath.EvalSymlinks(startLoop(t, env))
	if err != nil {
		t.Fatal(err)
	}
	tmux.kill(session.TmuxSession("smith-spec-42"))
	var applied []string
	req := session.StartRequest{
		Repo: "smith", Branch: "spec-42", Command: loopCommand,
		Apply: func(_ context.Context, path string) error {
			applied = append(applied, path)
			return nil
		},
	}
	if _, err := session.Start(t.Context(), env, req); err != nil {
		t.Fatalf("Start(stopped spec-42) error = %v", err)
	}
	if want := []string{dir}; !reflect.DeepEqual(applied, want) {
		t.Errorf("Start(stopped spec-42) passed Apply %q, want %q", applied, want)
	}
	if n := tmux.ran("new-session"); n != 2 {
		t.Errorf("Start(stopped spec-42) launched %d sessions in total, want 2", n)
	}
}

func TestStartStopsBeforeCheckoutWhenApplyFails(t *testing.T) {
	t.Parallel()
	tmux := &tmuxServer{}
	env := smithEnv(t, tmux)
	bare := filepath.Join(env.Workspace, "smith", "repo.git")
	git(t, bare, "branch", "spec-42", "main")
	moved := errors.New("branch moved")
	req := session.StartRequest{
		Repo: "smith", Branch: "spec-42", Command: loopCommand,
		Apply: func(context.Context, string) error { return moved },
	}
	_, err := session.Start(t.Context(), env, req)
	if !errors.Is(err, moved) {
		t.Errorf("Start(spec-42) error = %v, want %v", err, moved)
	}
	if n := worktreeCount(t, bare); n != 0 {
		t.Errorf("Start(spec-42) left %d worktrees, want 0", n)
	}
	if n := tmux.ran("new-session"); n != 0 {
		t.Errorf("Start(spec-42) launched %d sessions, want 0", n)
	}
}

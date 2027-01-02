package stack_test

import (
	"io"
	"reflect"
	"testing"

	"github.com/byranZA/smith/internal/repofile"
	"github.com/byranZA/smith/internal/stack"
)

func TestEnsureUsesTheSelectedStackAcrossTaskWorktrees(t *testing.T) {
	t.Parallel()
	first := worktree(t, declared)
	second := worktree(t, "push: false\n")
	run := &fakeCommander{}
	s := stack.Stack{Command: run, Source: repofile.Fixed(repofile.File{Stack: repofile.Stack{Up: "start", Down: "stop"}})}
	for _, dir := range []string{first, second} {
		if err := s.Ensure(t.Context(), dir, io.Discard); err != nil {
			t.Fatalf("Ensure(%q) error = %v", dir, err)
		}
	}
	if err := s.Release(t.Context(), io.Discard); err != nil {
		t.Fatalf("Release() error = %v", err)
	}
	want := []call{
		{"stack up", first, "start"},
		{"stack down", first, "stop"},
		{"stack up", second, "start"},
		{"stack down", second, "stop"},
	}
	if !reflect.DeepEqual(run.calls, want) {
		t.Errorf("Ensure(%q), Ensure(%q), Release() ran %v, want %v", first, second, run.calls, want)
	}
}

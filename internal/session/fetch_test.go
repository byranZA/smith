package session_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/byranZA/smith/internal/connection"
	"github.com/byranZA/smith/internal/session"
	"github.com/byranZA/smith/internal/workbench"
)

func TestLoopSelectionKeepsItsBaseDuringConcurrentSessionStarts(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	remote := writeBareRepoWithRemote(t, workspace, "smith", "main")
	bare := filepath.Join(workspace, "smith", "repo.git")
	env := session.Env{
		Workspace: workspace,
		Repos:     []session.Repo{{Name: "smith"}},
		Git:       connection.System(),
		Tmux:      &tmuxServer{},
	}
	teammate := t.TempDir()
	git(t, teammate, "clone", remote, teammate)

	for round := range 5 {
		commit(t, teammate, fmt.Sprintf("release-%d", round))
		git(t, teammate, "push", "origin", "HEAD:refs/heads/release-2")
		tip := gitOut(t, teammate, "rev-parse", "HEAD")
		commit(t, teammate, fmt.Sprintf("main-%d", round))
		git(t, teammate, "push", "origin", "main")

		req := session.StartRequest{Repo: "smith", Branch: fmt.Sprintf("human-%d", round)}
		started := make(chan error, 1)
		go func() {
			_, err := session.Start(t.Context(), env, req)
			started <- err
		}()
		loop := workbench.Request{Number: 1, Title: "loop", Base: "release-2"}
		selection, err := workbench.Select(t.Context(), env.Git, bare, loop)
		if startErr := <-started; startErr != nil {
			t.Fatalf("Start(%q) err = %v, want nil", req.Branch, startErr)
		}
		if err != nil || selection.Commit() != tip {
			t.Errorf("round %d: Select(release-2) commit = %s, err = %v, want %s, nil", round, selection.Commit(), err, tip)
		}
	}
}

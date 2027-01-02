package prepare_test

import (
	"io"
	"reflect"
	"testing"

	"github.com/byranZA/smith/internal/prepare"
	"github.com/byranZA/smith/internal/repofile"
)

func TestPrepareRunsTheSelectedCommandInTheTaskWorktree(t *testing.T) {
	t.Parallel()
	dir := worktree(t, "prepare: make changed\n")
	run := &fakeRunner{}
	p := prepare.Preparer{Command: run, Source: repofile.Fixed(repofile.File{Prepare: "make setup"})}
	if err := p.Prepare(t.Context(), dir, io.Discard); err != nil {
		t.Fatalf("Prepare(%q) error = %v", dir, err)
	}
	want := [][]string{{"sh", "-c", `cd -- "$1" && exec sh -c "$2"`, "sh", dir, "make setup"}}
	if !reflect.DeepEqual(run.calls, want) {
		t.Errorf("Prepare(%q) ran %v, want %v", dir, run.calls, want)
	}
}

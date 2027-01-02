package repofile_test

import (
	"reflect"
	"testing"

	"github.com/byranZA/smith/internal/repofile"
)

func TestFixedEmptyFileOverridesEveryWorktree(t *testing.T) {
	t.Parallel()
	source := repofile.Fixed(repofile.File{})
	for _, content := range []string{"prepare: make setup\n", "unknown: true\n"} {
		dir := t.TempDir()
		writeRepoFile(t, repofile.At(dir), content)
		got, err := source.Load(dir)
		if err != nil || !reflect.DeepEqual(got, repofile.File{}) {
			t.Errorf("Fixed(empty).Load(%q) = %+v, %v, want empty file and nil", dir, got, err)
		}
	}
}

func TestZeroSourceReadsEachWorktreesSettings(t *testing.T) {
	t.Parallel()
	var source repofile.Source
	for _, command := range []string{"make setup", "uv sync"} {
		dir := t.TempDir()
		writeRepoFile(t, repofile.At(dir), "prepare: "+command+"\n")
		got, err := source.Load(dir)
		want := repofile.File{Prepare: command}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("Source{}.Load(%q) = %+v, %v, want %+v, nil", dir, got, err, want)
		}
	}
}

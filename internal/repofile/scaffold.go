package repofile

import (
	_ "embed"
	"fmt"
	"io/fs"

	"github.com/byranZA/smith/internal/starter"
)

// dirMode and fileMode are the permissions the repo file and its directory are
// written with: both are committed with the repo, so both are readable to all.
const (
	dirMode  fs.FileMode = 0o755
	fileMode fs.FileMode = 0o644
)

//go:embed starter.yaml
var starterFile []byte

//go:embed guide.md
var guideFile []byte

// Outcome is what Scaffold did with one file: its path and whether it was
// written there or an existing file was left alone.
type Outcome struct {
	// Path is where the file is.
	Path string
	// Created reports whether the file was written. False means one was
	// already there and was left untouched.
	Created bool
}

// Scaffold writes missing files and returns outcomes for the repo file then the guide.
func Scaffold(repo Repo) ([]Outcome, error) {
	file := Outcome{Path: repo.Path()}
	created, err := starter.WriteAbsent(file.Path, starterFile, dirMode, fileMode)
	if err != nil {
		return nil, fmt.Errorf("scaffold repo file: %w", err)
	}
	file.Created = created
	guide := Outcome{Path: repo.GuidePath()}
	created, err = starter.WriteAbsent(guide.Path, guideFile, dirMode, fileMode)
	if err != nil {
		return nil, fmt.Errorf("scaffold repo guide: %w", err)
	}
	guide.Created = created
	return []Outcome{file, guide}, nil
}

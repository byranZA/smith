package staging

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/marker"
)

// LoopPath is where setup saves the operator's loop file for direct runs.
const LoopPath = Root + "/loop.yaml"

// Provisioned reports whether the bootstrap marker identifies a box without a blueprint.
func Provisioned(root string) (bool, error) {
	path := filepath.Join(root, filepath.Base(marker.Path))
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat box marker %s: %w", path, err)
	}
	return true, nil
}

// LoadLoop reads the last synced loop file from the box state directory.
func LoadLoop(root string) (loopfile.File, []byte, error) {
	path := filepath.Join(root, filepath.Base(LoopPath))
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return loopfile.File{}, nil, fmt.Errorf("read %s: %w, run smith machine setup from the operator's machine to sync the loop file", path, err)
	}
	if err != nil {
		return loopfile.File{}, nil, fmt.Errorf("read synced loop file %s: %w", path, err)
	}
	file, err := parseLoop(path, data)
	return file, data, err
}

// parseLoop validates the exact bytes that will be staged or run.
func parseLoop(path string, data []byte) (loopfile.File, error) {
	file, err := loopfile.Parse(data)
	if err != nil {
		return loopfile.File{}, fmt.Errorf("%s: %w", path, err)
	}
	return file, nil
}

// OperatorLoop returns the validated loop file verbatim, or no file when absent.
func OperatorLoop(home config.Home) (File, error) {
	path := loopfile.Path(home)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return File{}, nil
	}
	if err != nil {
		return File{}, fmt.Errorf("read loop file %s: %w", path, err)
	}
	if _, err := parseLoop(path, data); err != nil {
		return File{}, err
	}
	return File{Path: LoopPath, Bytes: data, Mode: defaultPerms, Owner: smithOwner}, nil
}

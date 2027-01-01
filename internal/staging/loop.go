package staging

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/loopfile"
	"github.com/byranZA/smith/internal/marker"
)

// LoopPath is where setup and relay save the operator's loop file for direct runs.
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
	return loopEntry(data), nil
}

// loopEntry gives a loop file the same destination and ownership for setup and relay.
func loopEntry(data []byte) File {
	return File{Path: LoopPath, Bytes: data, Mode: defaultPerms, Owner: smithOwner}
}

// EncodeLoop frames the required operator file so a truncated transfer cannot look like valid YAML.
func EncodeLoop(home config.Home) ([]byte, error) {
	file, err := OperatorLoop(home)
	if err != nil {
		return nil, err
	}
	if file.Path == "" {
		return nil, fmt.Errorf("missing loop file %s, run smith init to create it", loopfile.Path(home))
	}
	stream, err := json.Marshal(file.Bytes)
	if err != nil {
		return nil, fmt.Errorf("encode loop file: %w", err)
	}
	return stream, nil
}

// ReceiveLoop validates the complete JSON byte string from EncodeLoop and returns its settings and staging entry.
func ReceiveLoop(in io.Reader) (loopfile.File, File, error) {
	stream, err := io.ReadAll(in)
	if err != nil {
		return loopfile.File{}, File{}, fmt.Errorf("receive loop file: %w", err)
	}
	var data []byte
	if err := json.Unmarshal(stream, &data); err != nil {
		return loopfile.File{}, File{}, fmt.Errorf("receive loop file: %w", err)
	}
	if data == nil {
		return loopfile.File{}, File{}, errors.New("receive loop file: missing snapshot")
	}
	file, err := parseLoop(LoopPath, data)
	if err != nil {
		return loopfile.File{}, File{}, err
	}
	return file, loopEntry(data), nil
}

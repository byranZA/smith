package staging

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/byranZA/smith/internal/blueprint"
	"github.com/byranZA/smith/internal/config"
	"github.com/byranZA/smith/internal/loopfile"
)

func TestProvisionedRecognizesBootstrapMarkerWithoutBlueprint(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		marker bool
	}{
		{"fresh box", false},
		{"bootstrap marker alone", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			if tt.marker {
				writeFile(t, filepath.Join(root, "bootstrap.json"), "{}")
			}
			got, err := Provisioned(root)
			if err != nil || got != tt.marker {
				t.Errorf("Provisioned(%q) = %v, %v, want %v, nil", root, got, err, tt.marker)
			}
		})
	}
}

func TestLoadLoopReturnsSyncedSettingsWithOriginalBytes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const raw = "# synced\npresets: {fast: {agent: codex}}\nroles: {work: fast}\n"
	writeFile(t, filepath.Join(root, "loop.yaml"), raw)
	got, data, err := LoadLoop(root)
	want := loopfile.File{
		Presets: map[string]loopfile.Preset{"fast": {Agent: "codex"}},
		Roles:   map[string]string{"work": "fast"},
	}
	if err != nil || !reflect.DeepEqual(got, want) || string(data) != raw {
		t.Errorf("LoadLoop(%q) = %+v, %q, %v, want %+v, %q, nil", root, got, data, err, want, raw)
	}
}

func TestLoadLoopMissingFileSuggestsSync(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	_, _, err := LoadLoop(root)
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "smith machine setup") {
		t.Errorf("LoadLoop(%q) err = %v, want missing file with machine setup guidance", root, err)
	}
}

func TestLoadLoopRejectsMalformedYAML(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "loop.yaml"), "roles: [")
	_, _, err := LoadLoop(root)
	var invalid *blueprint.ValidationError
	if !errors.As(err, &invalid) || !invalid.Malformed {
		t.Errorf("LoadLoop(%q) err = %v, want malformed YAML", root, err)
	}
}

func TestOperatorLoopSkipsMissingFile(t *testing.T) {
	t.Parallel()
	home := config.NewHome(t.TempDir())
	got, err := OperatorLoop(home)
	if err != nil || !reflect.DeepEqual(got, File{}) {
		t.Errorf("OperatorLoop(%q) = %+v, %v, want empty file, nil", home.Path(), got, err)
	}
}

func TestOperatorLoopStagesVerbatimFileForSmith(t *testing.T) {
	t.Parallel()
	home := config.NewHome(t.TempDir())
	const raw = "# personal\nroles: {}\n"
	writeFile(t, filepath.Join(home.Path(), "loop.yaml"), raw)
	got, err := OperatorLoop(home)
	want := File{Path: "/etc/smith/loop.yaml", Bytes: []byte(raw), Mode: "0600", Owner: "smith:smith"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("OperatorLoop(%q) = %+v, %v, want %+v, nil", home.Path(), got, err, want)
	}
}

func TestOperatorLoopRejectsMalformedYAML(t *testing.T) {
	t.Parallel()
	home := config.NewHome(t.TempDir())
	writeFile(t, filepath.Join(home.Path(), "loop.yaml"), "presets: [")
	_, err := OperatorLoop(home)
	var invalid *blueprint.ValidationError
	if !errors.As(err, &invalid) || !invalid.Malformed {
		t.Errorf("OperatorLoop(%q) err = %v, want malformed YAML", home.Path(), err)
	}
}

func TestEncodeLoopRequiresOperatorFile(t *testing.T) {
	t.Parallel()
	home := config.NewHome(t.TempDir())
	got, err := EncodeLoop(home)
	if got != nil || err == nil || !strings.Contains(err.Error(), "smith init") {
		t.Errorf("EncodeLoop(%q) = %q, %v, want nil, missing file with smith init guidance", home.Path(), got, err)
	}
}

func TestEncodeLoopRejectsMalformedYAML(t *testing.T) {
	t.Parallel()
	home := config.NewHome(t.TempDir())
	writeFile(t, filepath.Join(home.Path(), "loop.yaml"), "limits: [")
	_, err := EncodeLoop(home)
	var invalid *blueprint.ValidationError
	if !errors.As(err, &invalid) || !invalid.Malformed {
		t.Errorf("EncodeLoop(%q) err = %v, want malformed YAML", home.Path(), err)
	}
}

func TestEncodeLoopFramesBytesAsJSONString(t *testing.T) {
	t.Parallel()
	home := config.NewHome(t.TempDir())
	writeFile(t, filepath.Join(home.Path(), "loop.yaml"), "# abc\n")
	got, err := EncodeLoop(home)
	const want = `"IyBhYmMK"`
	if err != nil || string(got) != want {
		t.Errorf("EncodeLoop(%q) = %q, %v, want %q, nil", home.Path(), got, err, want)
	}
}

func TestReceiveLoopRejectsTruncatedFrame(t *testing.T) {
	t.Parallel()
	const frame = `"IyBhYmMK`
	_, _, err := ReceiveLoop(strings.NewReader(frame))
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		t.Errorf("ReceiveLoop(%q) err = %v, want JSON syntax error", frame, err)
	}
}

func TestReceiveLoopRejectsNullSnapshot(t *testing.T) {
	t.Parallel()
	_, _, err := ReceiveLoop(strings.NewReader("null"))
	if err == nil {
		t.Error("ReceiveLoop(null) err = nil, want missing snapshot error")
	}
}

func TestReceiveLoopRejectsMalformedYAML(t *testing.T) {
	t.Parallel()
	const frame = `"Ww=="`
	_, _, err := ReceiveLoop(strings.NewReader(frame))
	var invalid *blueprint.ValidationError
	if !errors.As(err, &invalid) || !invalid.Malformed {
		t.Errorf("ReceiveLoop(%q) err = %v, want malformed YAML", frame, err)
	}
}

func TestReceiveLoopRejectsTransferErrorAfterCompleteFrame(t *testing.T) {
	t.Parallel()
	in := io.MultiReader(strings.NewReader(`"IyBhYmMK"`), iotest.ErrReader(io.ErrUnexpectedEOF))
	_, _, err := ReceiveLoop(in)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("ReceiveLoop(frame followed by unexpected EOF) err = %v, want unexpected EOF", err)
	}
}

func TestLoopRoundTripPreservesOperatorSnapshot(t *testing.T) {
	t.Parallel()
	home := config.NewHome(t.TempDir())
	const raw = "# équipe\r\npresets:\r\n  daily: {agent: codex, effort: high}\r\nroles: {work: daily}"
	writeFile(t, filepath.Join(home.Path(), "loop.yaml"), raw)
	frame, err := EncodeLoop(home)
	if err != nil {
		t.Fatalf("EncodeLoop(%q) err = %v, want nil", home.Path(), err)
	}
	got, entry, err := ReceiveLoop(bytes.NewReader(frame))
	want := loopfile.File{
		Presets: map[string]loopfile.Preset{"daily": {Agent: "codex", Effort: "high"}},
		Roles:   map[string]string{"work": "daily"},
	}
	wantEntry := File{Path: "/etc/smith/loop.yaml", Bytes: []byte(raw), Mode: "0600", Owner: "smith:smith"}
	if err != nil || !reflect.DeepEqual(got, want) || !reflect.DeepEqual(entry, wantEntry) {
		t.Errorf("ReceiveLoop(%q) = %+v, %+v, %v, want %+v, %+v, nil", frame, got, entry, err, want, wantEntry)
	}
}

package cli

import (
	"slices"
	"testing"

	"github.com/byranZA/smith/internal/agent"
)

func TestAgentArgvRunsUnderMiseExecInTheCommandDir(t *testing.T) {
	got := agentArgv("/h/.local/bin/mise", "/h", agent.Command{Name: "claude", Args: []string{"auth", "status"}, Dir: "/r"})
	want := []string{"sh", "-c", `export MISE_TRUSTED_CONFIG_PATHS="${MISE_TRUSTED_CONFIG_PATHS:+$MISE_TRUSTED_CONFIG_PATHS:}$0" && exec "$@"`,
		"/r", "/h/.local/bin/mise", "--cd", "/r", "exec", "--", "claude", "auth", "status"}
	if !slices.Equal(got, want) {
		t.Fatalf("argv = %q, want %q", got, want)
	}
}

func TestAgentArgvWithNoDirRunsInHome(t *testing.T) {
	got := agentArgv("mise", "/h", agent.Command{Name: "codex", Args: []string{"login", "status"}})
	if !slices.Contains(got, "/h") || got[len(got)-3] != "codex" {
		t.Fatalf("argv = %q, want mise exec in /h", got)
	}
}

func TestAgentArgvWithNoMiseRunsTheAgentItself(t *testing.T) {
	got := agentArgv("", "/h", agent.Command{Name: "claude", Args: []string{"auth", "status"}})
	if !slices.Equal(got, []string{"claude", "auth", "status"}) {
		t.Fatalf("argv = %q", got)
	}
}

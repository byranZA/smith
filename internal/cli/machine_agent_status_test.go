package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/byranZA/smith/internal/agent"
)

func TestAgentStatusPrintsEachAgentOnTheBoxSignIn(t *testing.T) {
	t.Parallel()
	staged := stagedAgentLogins(stageBox(t, `tools: {claude: latest, gh: latest, pi: latest}
repos:
  - url: https://forge.test/project.git
    tools: {claude: latest}
`, nil))
	var ran []string
	run := func(_ context.Context, c agent.Command) (string, int) {
		ran = append(ran, c.Name+" "+strings.Join(c.Args, " "))
		return `{"authMethod":"api_key"}`, 0
	}
	var out bytes.Buffer
	cmd := newAgentStatusCmd(staged, run)
	cmd.SetOut(&out)
	cmd.SetArgs(nil)
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	want := `[{"name":"claude","method":"env_key","env_var":"ANTHROPIC_API_KEY"}]` + "\n"
	if out.String() != want {
		t.Errorf("agent-status = %s, want %s", out.String(), want)
	}
	if len(ran) != 1 || ran[0] != "claude auth status" {
		t.Errorf("ran %v, want only claude auth status", ran)
	}
}

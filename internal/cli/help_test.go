package cli

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestHelpExitCodesExplainsEveryCode(t *testing.T) {
	t.Parallel()
	root := newRootCmd()
	root.SetArgs([]string{"help", "exit-codes"})
	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)

	if err := root.Execute(); err != nil {
		t.Fatalf("Execute() err = %v (stderr: %s)", err, errBuf.String())
	}
	for _, code := range []string{"0", "1", "2", "3", "4", "5", "6", "127"} {
		explained := regexp.MustCompile(`(?m)^\s*` + code + `\s+\S`)
		if !explained.MatchString(out.String()) {
			t.Errorf("smith help exit-codes = %q, want a line explaining exit code %s", out.String(), code)
		}
	}
}

func TestHelpExitCodesExplainsInterruptionsOfAnyVerb(t *testing.T) {
	t.Parallel()
	root := newRootCmd()
	root.SetArgs([]string{"help", "exit-codes"})
	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)

	if err := root.Execute(); err != nil {
		t.Fatalf("Execute() err = %v (stderr: %s)", err, errBuf.String())
	}
	for code, signal := range map[string]string{"129": "SIGHUP", "130": "SIGINT", "143": "SIGTERM"} {
		explained := regexp.MustCompile(`(?m)^\s*` + code + `\s+.*` + signal)
		if !explained.MatchString(out.String()) {
			t.Errorf("smith help exit-codes = %q, want a line explaining exit code %s as %s", out.String(), code, signal)
		}
	}
	if !strings.Contains(out.String(), "any verb") {
		t.Errorf("smith help exit-codes = %q, want it to say an interruption can end any verb", out.String())
	}
}

func TestExitCodesIsAHelpTopic(t *testing.T) {
	t.Parallel()
	topic, _, err := newRootCmd().Find([]string{"exit-codes"})
	if err != nil {
		t.Fatalf("Find(exit-codes) err = %v", err)
	}
	if !topic.IsAdditionalHelpTopicCommand() {
		t.Errorf("exit-codes is not an additional help topic, want a help-only command with no Run")
	}
}

// exampleBox is the box name every relaying verb's Example uses for its with-box form.
const exampleBox = "devbox"

// leaves returns every runnable, visible leaf command under cmd, keyed by its full command path.
func leaves(cmd *cobra.Command) map[string]*cobra.Command {
	found := map[string]*cobra.Command{}
	for _, child := range cmd.Commands() {
		if child.Hidden || child.Name() == "help" || child.Name() == "completion" {
			continue
		}
		if child.HasSubCommands() {
			for path, leaf := range leaves(child) {
				found[path] = leaf
			}
			continue
		}
		if child.Runnable() {
			found[child.CommandPath()] = child
		}
	}
	return found
}

func TestEveryVerbHasLongHelp(t *testing.T) {
	t.Parallel()
	for path, verb := range leaves(newRootCmd()) {
		if strings.TrimSpace(verb.Long) == "" {
			t.Errorf("%s has no Long, want help saying what the verb does", path)
		}
	}
}

func TestEveryVerbHasAnExample(t *testing.T) {
	t.Parallel()
	for path, verb := range leaves(newRootCmd()) {
		if strings.TrimSpace(verb.Example) == "" {
			t.Errorf("%s has no Example, want at least one realistic invocation", path)
		}
	}
}

func TestEveryVerbPointsToTheExitCodesTopic(t *testing.T) {
	t.Parallel()
	for path, verb := range leaves(newRootCmd()) {
		if !strings.Contains(verb.Long, `see "smith help exit-codes"`) {
			t.Errorf("%s Long = %q, want it to name its exit codes and point to smith help exit-codes", path, verb.Long)
		}
	}
}

func TestEveryRelayingVerbExamplesBothForms(t *testing.T) {
	t.Parallel()
	relaying := 0
	for path, verb := range leaves(newRootCmd()) {
		if !strings.Contains(verb.Use, "[<box>]") {
			continue
		}
		relaying++
		var onBox, relayed bool
		for _, line := range strings.Split(verb.Example, "\n") {
			args, ok := strings.CutPrefix(strings.TrimSpace(line), path)
			if !ok {
				continue
			}
			fields := strings.Fields(args)
			if len(fields) > 0 && fields[0] == exampleBox {
				relayed = true
				continue
			}
			onBox = true
		}
		if !onBox || !relayed {
			t.Errorf("%s Example = %q, want an on-box form and a form relayed to box %s", path, verb.Example, exampleBox)
		}
	}
	if relaying == 0 {
		t.Error("found no verb whose Use takes [<box>], want the relaying verbs walked")
	}
}

func TestHelpAgentsPrintsTheGuideAndMapsEveryVerbAndCode(t *testing.T) {
	t.Parallel()
	root := newRootCmd()
	root.SetArgs([]string{"help", "agents"})
	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)

	if err := root.Execute(); err != nil {
		t.Fatalf("Execute() err = %v (stderr: %s)", err, errBuf.String())
	}
	for path := range leaves(newRootCmd()) {
		if !strings.Contains(out.String(), "`"+path+"`") {
			t.Errorf("smith help agents lacks verb %s", path)
		}
	}
	for _, c := range exitCodes {
		if !strings.Contains(out.String(), fmt.Sprintf("- `%d`: %s", c.code, c.meaning)) {
			t.Errorf("smith help agents lacks exit code %d with its meaning", c.code)
		}
	}
	if !strings.Contains(out.String(), "`smith session attach`: ") || !strings.Contains(out.String(), "(relays to a box; needs a terminal)") {
		t.Errorf("smith help agents = %q, want session attach marked as relaying and needing a terminal", out.String())
	}
}

func TestAgentGuideExplainsAgySelectionAndAuthority(t *testing.T) {
	t.Parallel()
	root := newRootCmd()
	root.SetArgs([]string{"help", "agents"})
	var out bytes.Buffer
	root.SetOut(&out)
	if err := root.Execute(); err != nil {
		t.Fatalf("help agents: %v", err)
	}
	for _, want := range []string{"--agent agy", "smith machine auth dev agy", "--dangerously-skip-permissions", "write files", "run shell commands"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("smith help agents lacks %q", want)
		}
	}
}

func TestHelpAgentsShowsHowToChooseTheStarterPresetAgent(t *testing.T) {
	t.Parallel()
	root := newRootCmd()
	root.SetArgs([]string{"help", "agents"})
	var out bytes.Buffer
	root.SetOut(&out)
	if err := root.Execute(); err != nil {
		t.Fatalf("help agents: %v", err)
	}
	for _, want := range []string{
		"Choose the agent for the starter preset with `--agent` when you run `smith init`",
		"`--model` and `--effort` are optional",
		"For example, to use Codex",
		"smith init --agent codex\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("smith help agents output:\n%s\nwant it to contain %q", out.String(), want)
		}
	}
}

func TestAgentsIsAHelpTopic(t *testing.T) {
	t.Parallel()
	topic, _, err := newRootCmd().Find([]string{"agents"})
	if err != nil {
		t.Fatalf("Find(agents) err = %v", err)
	}
	if !topic.IsAdditionalHelpTopicCommand() {
		t.Errorf("agents is not an additional help topic, want a help-only command with no Run")
	}
}

func TestEveryVerbDeclaresItsTraits(t *testing.T) {
	t.Parallel()
	for path, verb := range leaves(newRootCmd()) {
		for _, key := range []string{traitRelays, traitRunsLong, traitNeedsTerminal} {
			if _, ok := verb.Annotations[key]; !ok {
				t.Errorf("%s declares no %s annotation, want verbTraits(...)", path, key)
			}
		}
	}
}

func TestHelpAgentsMarksUpdateAsRunningLong(t *testing.T) {
	t.Parallel()
	root := newRootCmd()
	root.SetArgs([]string{"help", "agents"})
	var out, errBuf bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errBuf)

	if err := root.Execute(); err != nil {
		t.Fatalf("Execute() err = %v (stderr: %s)", err, errBuf.String())
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "- `smith update`") {
			if !strings.Contains(line, "runs long") {
				t.Errorf("smith update guide entry = %q, want it to say it runs long", line)
			}
			return
		}
	}
	t.Errorf("smith help agents = %q, want an entry for smith update", out.String())
}

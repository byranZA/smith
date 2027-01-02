package yamlmap_test

import (
	"slices"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/byranZA/smith/internal/yamlmap"
)

func TestLookupReturnsTheMergedKeyAndResolvedValue(t *testing.T) {
	t.Parallel()
	data := "default: &agent codex\n<<:\n  work: *agent\n"
	key, value := yamlmap.Lookup(yamlmap.Root([]byte(data)), "work")
	if key == nil || value == nil || key.Value != "work" || key.Line != 3 || value.Value != "codex" || value.Line != 1 {
		t.Errorf("Lookup(%q, work) = %+v, %+v, want work on line 3 and codex on line 1", data, key, value)
	}
}

func TestLookupReturnsNoEntryForAnUnsetKey(t *testing.T) {
	t.Parallel()
	data := "work: codex\n"
	key, value := yamlmap.Lookup(yamlmap.Root([]byte(data)), "review")
	if key != nil || value != nil {
		t.Errorf("Lookup(%q, review) = %+v, %+v, want nil, nil", data, key, value)
	}
}

func TestEntriesListEffectiveKeysInPrecedenceOrder(t *testing.T) {
	t.Parallel()
	data := "z: local\n<<:\n" +
		"  - {z: ignored, b: first, <<: {c: nested}}\n" +
		"  - {b: ignored, d: second}\na: local\n"
	var got []string
	for _, entry := range yamlmap.Entries(yamlmap.Root([]byte(data))) {
		got = append(got, entry.Key.Value+"="+entry.Value.Value)
	}
	want := []string{"z=local", "a=local", "b=first", "c=nested", "d=second"}
	if !slices.Equal(got, want) {
		t.Errorf("Entries(%q) = %v, want %v", data, got, want)
	}
}

func TestResolveFollowsAliasChains(t *testing.T) {
	t.Parallel()
	target := &yaml.Node{Kind: yaml.ScalarNode, Value: "codex"}
	alias := &yaml.Node{Kind: yaml.AliasNode, Alias: target}
	chain := &yaml.Node{Kind: yaml.AliasNode, Alias: alias}

	if got := yamlmap.Resolve(chain); got != target {
		t.Errorf("Resolve(two aliases to %q) = %p, want original node %p", target.Value, got, target)
	}
}

func TestEmptyRecognizesOnlyEmptyTextAndNullScalars(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		data string
		want bool
	}{
		{`""`, true},
		{"null", true},
		{`"null"`, false},
		{"{}", false},
		{"[]", false},
	} {
		t.Run(tt.data, func(t *testing.T) {
			t.Parallel()
			if got := yamlmap.Empty(yamlmap.Root([]byte(tt.data))); got != tt.want {
				t.Errorf("Empty(%q) = %v, want %v", tt.data, got, tt.want)
			}
		})
	}
}

func TestRootReturnsTheTopLevelNode(t *testing.T) {
	t.Parallel()
	data := "work: codex\n"
	if got := yamlmap.Root([]byte(data)); got == nil || got.Kind != yaml.MappingNode {
		t.Errorf("Root(%q) = %+v, want a mapping node", data, got)
	}
}

func TestRootReturnsNilWithoutAParsedDocument(t *testing.T) {
	t.Parallel()
	for _, data := range []string{"", "# comment only\n", "broken: ["} {
		t.Run(data, func(t *testing.T) {
			t.Parallel()
			if got := yamlmap.Root([]byte(data)); got != nil {
				t.Errorf("Root(%q) = %+v, want nil", data, got)
			}
		})
	}
}

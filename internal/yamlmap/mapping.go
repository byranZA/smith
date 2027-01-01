// Package yamlmap reads effective YAML mapping entries with aliases and merges resolved.
package yamlmap

import (
	"slices"

	"go.yaml.in/yaml/v3"
)

// Entry is one key a mapping sets and the resolved value it sets it to.
type Entry struct {
	Key, Value *yaml.Node
}

// Lookup returns the key and resolved value that set name in node, as
// Entries finds it. Both are nil when node is no mapping or nothing
// in it sets name.
func Lookup(node *yaml.Node, name string) (key, value *yaml.Node) {
	for _, e := range Entries(node) {
		if e.Key.Value == name {
			return e.Key, e.Value
		}
	}
	return nil, nil
}

// Entries returns each key node sets and the entry that sets it,
// following merge keys with the decoder's precedence: a mapping's own keys
// over the maps it merges, and an earlier merged map over a later one. A
// mapping's own entries come first, in document order, then those it merges.
func Entries(node *yaml.Node) []Entry {
	node = Resolve(node)
	if node.Kind != yaml.MappingNode {
		return nil
	}
	var entries []Entry
	var merge *yaml.Node
	for i := 0; i+1 < len(node.Content); i += 2 {
		switch k := node.Content[i]; {
		case k.ShortTag() == "!!merge":
			merge = Resolve(node.Content[i+1])
		default:
			entries = append(entries, Entry{k, Resolve(node.Content[i+1])})
		}
	}
	if merge == nil {
		return entries
	}
	merged := []*yaml.Node{merge}
	if merge.Kind == yaml.SequenceNode {
		merged = merge.Content
	}
	for _, m := range merged {
		for _, e := range Entries(m) {
			if !slices.ContainsFunc(entries, func(set Entry) bool { return set.Key.Value == e.Key.Value }) {
				entries = append(entries, e)
			}
		}
	}
	return entries
}

// Resolve returns the node an alias stands for, following aliases of
// aliases, and any other node as it is.
func Resolve(node *yaml.Node) *yaml.Node {
	for node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	return node
}

// Empty reports whether value is a scalar naming nothing: empty text, or null.
func Empty(value *yaml.Node) bool {
	return value.Kind == yaml.ScalarNode && (value.Value == "" || value.Tag == "!!null")
}

// Root returns the document's top-level node, or nil when data holds none. A
// document the strict decoder accepted is always YAML, so data parses here.
func Root(data []byte) *yaml.Node {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Content) == 0 {
		return nil
	}
	return doc.Content[0]
}

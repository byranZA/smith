package repofile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const agentsFile = "AGENTS.md"

var claudeFiles = []string{"CLAUDE.md", filepath.Join(".claude", "CLAUDE.md")}

// ReadInstructions reads the agent instruction files in repo, keyed by path relative to its root.
func ReadInstructions(repo Repo) (map[string]string, error) {
	files := map[string]string{}
	for _, p := range append([]string{agentsFile}, claudeFiles...) {
		b, err := os.ReadFile(filepath.Join(repo.root, p))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read instruction file %s: %w", p, err)
		}
		files[p] = string(b)
	}
	return files, nil
}

// instructionTargets lists existing instruction files in reading order, omitting Claude files that import an existing AGENTS.md.
func instructionTargets(files map[string]string) []string {
	var targets []string
	_, hasAgents := files[agentsFile]
	if hasAgents {
		targets = append(targets, agentsFile)
	}
	for _, path := range claudeFiles {
		content, exists := files[path]
		if !exists || (hasAgents && importsAgents(content)) {
			continue
		}
		targets = append(targets, path)
	}
	return targets
}

// importsAgents reports whether a CLAUDE.md imports AGENTS.md on a line of its own.
func importsAgents(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		switch strings.TrimRight(line, "\r") {
		case "@AGENTS.md", "@./AGENTS.md":
			return true
		}
	}
	return false
}

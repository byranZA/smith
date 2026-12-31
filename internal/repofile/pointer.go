package repofile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/byranZA/smith/internal/starter"
)

// PointerLine is the line `repo init` adds to an agent instruction file to
// point it at the repo guide.
const PointerLine = "This repo's tasks are driven by smith: read `.smith/README.md` before running smith."

// guideMention is what marks an instruction file as already pointing at the
// repo guide.
const guideMention = ".smith/README.md"

// PointerPlan is what to do about the pointer line: the existing instruction
// files to append it to and the file to create to hold it. Paths are relative
// to the repo root. A zero plan means nothing needs adding.
type PointerPlan struct {
	// Append names the existing files the line goes at the end of.
	Append []string
	// Create names the file to create holding only the line.
	Create []string
}

// Empty reports whether the plan touches no file.
func (p PointerPlan) Empty() bool { return len(p.Append)+len(p.Create) == 0 }

// Files lists every file the plan touches, appended ones first.
func (p PointerPlan) Files() []string {
	return append(append([]string{}, p.Append...), p.Create...)
}

// PlanPointer selects instruction files that need a pointer to the repo guide.
// If no instruction files exist, it plans to create AGENTS.md.
func PlanPointer(files map[string]string) PointerPlan {
	targets := instructionTargets(files)
	if len(targets) == 0 {
		return PointerPlan{Create: []string{agentsFile}}
	}
	var plan PointerPlan
	for _, path := range targets {
		if !strings.Contains(files[path], guideMention) {
			plan.Append = append(plan.Append, path)
		}
	}
	return plan
}

// ApplyPointer carries out plan: it appends PointerLine to each file in
// plan.Append, on a line of its own, and creates each file in plan.Create.
func ApplyPointer(repo Repo, plan PointerPlan) error {
	for _, p := range plan.Append {
		path := filepath.Join(repo.root, p)
		b, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("point %s at the repo guide: %w", p, err)
		}
		sep := ""
		if len(b) > 0 && !strings.HasSuffix(string(b), "\n") {
			sep = "\n"
		}
		out := append(b, []byte(sep+PointerLine+"\n")...)
		if err := os.WriteFile(path, out, fileMode); err != nil {
			return fmt.Errorf("point %s at the repo guide: %w", p, err)
		}
	}
	for _, p := range plan.Create {
		if _, err := starter.WriteAbsent(filepath.Join(repo.root, p), []byte(PointerLine+"\n"), dirMode, fileMode); err != nil {
			return fmt.Errorf("point %s at the repo guide: %w", p, err)
		}
	}
	return nil
}

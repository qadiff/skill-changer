package cli

import (
	"fmt"
	"path/filepath"
)

// Resolve new instruction sources relative to the library, like skill names.
// Legacy agents_base and role instructions remain relative to the worktree.
func (m *instructionMerge) libraryFile(library string, file *instructionFile) (itemSource, error) {
	if file == nil {
		return itemSource{}, nil
	}
	path, err := libraryPath(library, file.Source)
	if err != nil {
		return itemSource{}, err
	}
	_, err = m.resolvedSource(path, false)
	return itemSource{path, file.Mode}, err
}

func (next *instructionState) place(tx *transaction, path string, input itemSource, old string) error {
	if input.source == "" && old == "" {
		return nil
	}
	p := tx.planner(digestWithPermissions)
	digest, _, err := p.prepareItem(path, plannedItem{itemSource: input, oldDigest: old, managed: old != ""})
	if err != nil {
		return err
	}
	if digest != "" && input.mode != modeImport {
		if next.Files == nil {
			next.Files = make(map[string]string)
		}
		next.Files[path] = digest
	}
	return nil
}

func (next *instructionState) placeClaude(tx *transaction, previous instructionState, input itemSource, line string) error {
	if input.mode == modeImport {
		var err error
		line, err = claudeSourceLine(tx.root.Name(), input.source)
		if err != nil {
			return err
		}
		input.source = ""
	}
	old := previous.Files[claudeFilename]
	if input.source == "" && old == "" {
		var err error
		next.Claude, err = prepareClaudeImport(tx, line, previous.Claude)
		return err
	}
	if previous.Claude != nil {
		// A block in a user's document never grants ownership of that document.
		data, info, err := readWorktreeFile(tx.root, claudeFilename)
		if err != nil {
			return err
		}
		if info != nil {
			start, end, err := findClaudeImport(string(data), previous.Claude.line())
			if err != nil {
				return err
			}
			if !previous.Claude.Created || start != 0 || end != len(data) {
				return fmt.Errorf("cannot replace %s containing personal instructions", claudeFilename)
			}
			old = info.digest
		}
	}
	if line != "" {
		// Switch a managed copy or link to a fresh import in one replacement.
		stage := tx.stagePath()
		if err := tx.root.WriteFile(stage, []byte(importBlock(line, "\n")), 0o644); err != nil {
			return err
		}
		input = itemSource{filepath.Join(tx.root.Name(), stage), modeImport}
		next.Claude = &claudeImportState{Created: true, Line: line}
	}
	return next.place(tx, claudeFilename, input, old)
}

package cli

import "os"

func (file *instructionFile) usesLibrary() bool {
	return file != nil && !isRolePath(file.Source)
}

// Role files live in the worktree. Other sources keep their library-relative meaning.
func (m *instructionMerge) instructionFile(library string, file *instructionFile) (itemSource, string, error) {
	if file == nil {
		return itemSource{}, "", nil
	}
	if !file.usesLibrary() {
		input, err := m.roleSource(file.Source)
		return itemSource{input.path, file.Mode}, input.text, err
	}
	path, err := libraryPath(library, file.Source)
	if err != nil {
		return itemSource{}, "", err
	}
	input, err := m.resolvedSource(path, false)
	return itemSource{path, file.Mode}, input.text, err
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
	if digest != "" {
		if next.Files == nil {
			next.Files = make(map[string]string)
		}
		next.Files[path] = digest
	}
	return nil
}

func (next *instructionState) placeClaude(tx *transaction, previous instructionState, input itemSource, followAgents bool) error {
	old := previous.Files[claudeFilename]
	if input.source != "" && input.mode != modeImport {
		if previous.Claude != nil {
			digest, err := previous.Claude.ownedDigest(tx.root)
			if err != nil {
				return err
			}
			old = digest
		}
		return next.place(tx, claudeFilename, input, old)
	}
	line, err := next.claudeLine(tx.root, previous, input, followAgents)
	if err != nil {
		return err
	}
	if old == "" {
		next.Claude, err = prepareClaudeImport(tx, line, previous.Claude)
		return err
	}

	// Replace a previously managed link or copy in a single transaction step.
	plan := plannedItem{oldDigest: old, managed: true}
	if line != "" {
		plan.content = []byte(importBlock(line, "\n"))
		next.Claude = &claudeImportState{Created: true, Line: line}
	}
	_, _, err = tx.planner(digestWithPermissions).prepareItem(claudeFilename, plan)
	return err
}

func (next instructionState) claudeLine(root *os.Root, previous instructionState, input itemSource, followAgents bool) (string, error) {
	switch {
	case input.mode == modeImport:
		return claudeSourceLine(root.Name(), input.source)
	case !followAgents:
		return "", nil
	case next.OverrideDigest != nil && *next.OverrideDigest != "":
		return claudeImportLine, nil
	case next.Files[folderAgents] != "":
		return "@" + folderAgents, nil
	case previous.Files[folderAgents] != "":
		return "", nil // The managed AGENTS.md is being removed.
	}
	// A project AGENTS.md stays live when there is nothing to compose.
	info, err := inspectPath(root, folderAgents)
	if err != nil || info == nil || !info.Mode().IsRegular() {
		return "", err
	}
	return "@" + folderAgents, nil
}

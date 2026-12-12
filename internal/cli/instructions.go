package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pmezard/go-difflib/difflib"
)

type instructionState struct {
	BaseSource   string                        `json:"base_source,omitempty"`
	FolderAnchor *string                       `json:"folder_anchor,omitempty"`
	Sections     map[string]instructionSection `json:"sections,omitempty"`
	Claude       *claudeImportState            `json:"claude,omitempty"`
}

type instructionSection struct {
	Baseline *string `json:"baseline,omitempty"` // Unknown for sections recovered without state.
	Applied  string  `json:"applied"`
}

type instructionMerge struct {
	root     *os.Root
	reserved []string
	files    map[string]string
	notes    []string
}

type preparedInstructions struct {
	state   instructionState
	sources []string
	outputs []string
	notes   []string
}

type instructionOverride struct {
	text     string
	info     *fileVersion
	owned    bool
	sections map[string]instructionSection
}

func prepareInstructions(tx *transaction, cfg config, previous instructionState, roles, skillTargets []string) (preparedInstructions, error) {
	firstChange := len(tx.changes)
	override, err := readInstructionOverride(tx.root, previous.Sections, false)
	if err != nil {
		return preparedInstructions{}, err
	}

	reserved := slices.Concat(skillTargets, []string{stateDirectory, overrideAgents})
	if cfg.Claude || previous.Claude != nil {
		reserved = append(reserved, claudeFilename)
	}
	merge := instructionMerge{root: tx.root, reserved: reserved, files: make(map[string]string)}
	next, common, err := merge.common(cfg.AgentsBase, previous)
	if err != nil {
		return preparedInstructions{}, err
	}
	// The empty section name holds the common instructions.
	order := append([]string{""}, roles...)
	next.Sections, err = merge.sections(common, cfg.Roles, order, override.sections)
	if err != nil {
		return preparedInstructions{}, err
	}

	generated := renderInstructions(next.Sections, order)
	override.preserveEdits(next.Sections)
	if err := override.stage(tx, generated); err != nil {
		return preparedInstructions{}, err
	}
	claudeActive := cfg.Claude && generated != ""
	if claudeActive || previous.Claude != nil {
		for _, target := range skillTargets {
			if target != "" && pathsOverlap(target, claudeFilename) {
				return preparedInstructions{}, fmt.Errorf("%s overlaps the skill target %q", claudeFilename, target)
			}
		}
	}
	next.Claude, err = prepareClaudeImport(tx, claudeActive, previous.Claude)
	if err != nil {
		return preparedInstructions{}, err
	}
	return preparedInstructions{
		state:   next,
		sources: slices.Collect(maps.Keys(merge.files)),
		outputs: changePaths(tx.changes[firstChange:]),
		notes:   merge.notes,
	}, nil
}

func prepareUnloadInstructions(tx *transaction, previous instructionState) (instructionState, error) {
	override, err := readInstructionOverride(tx.root, previous.Sections, true)
	if err != nil {
		return instructionState{}, err
	}
	if override.owned && len(previous.Sections) == 0 && previous.Claude == nil {
		// An inherited import block does not imply ownership of CLAUDE.md.
		info, err := tx.root.Lstat(claudeFilename)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return instructionState{}, err
		}
		if info != nil && info.Mode().IsRegular() {
			previous.Claude = &claudeImportState{}
		}
	}
	if err := override.stage(tx, ""); err != nil {
		return instructionState{}, err
	}
	if _, err := prepareClaudeImport(tx, false, previous.Claude); err != nil {
		return instructionState{}, err
	}

	preserved := make(map[string]instructionSection)
	override.preserveEdits(preserved)
	if len(preserved) == 0 {
		return instructionState{}, nil
	}
	return instructionState{
		BaseSource:   previous.BaseSource,
		FolderAnchor: previous.FolderAnchor,
		Sections:     preserved,
	}, nil
}

func (o instructionOverride) preserveEdits(next map[string]instructionSection) {
	for name, section := range o.sections {
		if _, exists := next[name]; !exists && (section.Baseline == nil || section.Applied != *section.Baseline) {
			next[name] = section
		}
	}
}

func (o instructionOverride) stage(tx *transaction, generated string) error {
	switch {
	case generated == "" && o.owned:
		tx.stageRemoval(overrideAgents, o.info)
	case generated != "" && o.info != nil && !o.owned:
		return fmt.Errorf("instruction destination is already in use: %s", overrideAgents)
	case generated != "" && generated != o.text:
		return tx.stageFileWithExistingMode(overrideAgents, []byte(generated), 0o644, o.info)
	}
	return nil
}

func readInstructionOverride(root *os.Root, previous map[string]instructionSection, unloading bool) (instructionOverride, error) {
	text, info, err := worktreeMarkdown(root, overrideAgents)
	if err != nil {
		return instructionOverride{}, err
	}
	override := instructionOverride{
		text:     text,
		info:     info,
		owned:    strings.HasPrefix(text, generatedHeader+"\n"),
		sections: previous,
	}
	// A fresh load rebuilds inherited guidance. Unload must save all sections
	// when there is no baseline to distinguish local edits.
	if !override.owned || (!unloading && len(previous) == 0) {
		return override, nil
	}
	sections, err := parseInstructions(text)
	if err != nil {
		return instructionOverride{}, fmt.Errorf("%s: %w", overrideAgents, err)
	}
	override.sections = make(map[string]instructionSection, len(sections))
	maps.Copy(override.sections, previous)
	for name, applied := range sections {
		section, known := previous[name]
		if !known && len(previous) != 0 {
			return instructionOverride{}, fmt.Errorf("%s: unexpected instruction section %q", overrideAgents, name)
		}
		section.Applied = applied
		override.sections[name] = section
	}
	return override, nil
}

func (m *instructionMerge) common(basePath string, previous instructionState) (instructionState, string, error) {
	root := m.root
	var info instructionState
	var base instructionSource
	if basePath != "" {
		var err error
		base, err = m.source(basePath, true)
		if err != nil {
			return info, "", fmt.Errorf("agents_base: %w", err)
		}
		info.BaseSource = base.path
	}
	if !base.directory && base.path == filepath.Join(root.Name(), folderAgents) {
		return info, base.text, nil
	}
	folder, folderInfo, err := worktreeMarkdown(root, folderAgents)
	if err != nil {
		return info, "", err
	}
	if folderInfo == nil {
		return info, base.text, nil
	}
	if strings.Contains(folder, markerPrefix) {
		return info, "", fmt.Errorf("%s contains reserved instruction markers", folderAgents)
	}
	if base.path == "" {
		return info, folder, nil
	}
	if base.directory {
		// A directory contains shared fragments. The project's AGENTS.md
		// provides independent guidance, not an edited copy of the bundle.
		if folder == "" || folder == base.text {
			return info, base.text, nil
		}
		return info, base.text + "\n" + folder, nil
	}

	// Keep the original comparison point for this folder, even when the shared
	// source later changes. The local AGENTS.md is still based on that version.
	anchor := base.text
	if previous.BaseSource == info.BaseSource && previous.FolderAnchor != nil {
		anchor = *previous.FolderAnchor
	}
	info.FolderAnchor = &anchor
	local := overlayFolder(anchor, folder)
	combined, err := m.text("folder AGENTS.md", local, anchor, base.text)
	return info, combined, err
}

// Align the existing folder file with the registered original. Matching lines
// occur once. Folder insertions and replacements take precedence, while
// shared-only lines are carried forward on the first comparison.
func overlayFolder(base, folder string) string {
	original := slices.Collect(strings.Lines(base))
	local := slices.Collect(strings.Lines(folder))
	matcher := difflib.NewMatcherWithJunk(original, local, false, nil)
	var combined strings.Builder
	for _, op := range matcher.GetOpCodes() {
		lines := original[op.I1:op.I2]
		if op.Tag == 'i' || op.Tag == 'r' {
			lines = local[op.J1:op.J2]
		}
		for _, line := range lines {
			combined.WriteString(line)
		}
	}
	return combined.String()
}

func (m *instructionMerge) sections(common string, roles map[string]role, order []string, previous map[string]instructionSection) (map[string]instructionSection, error) {
	sections := make(map[string]instructionSection, len(order))
	for _, name := range order {
		label, desired := "common instructions", common
		if name != "" {
			source := roles[name].Instructions
			if source == "" {
				continue
			}
			input, err := m.source(source, false)
			if err != nil {
				return nil, fmt.Errorf("role %q instructions: %w", name, err)
			}
			label, desired = "role "+name, input.text
		}
		applied := desired
		old, exists := previous[name]
		switch {
		case old.Baseline != nil:
			var err error
			applied, err = m.text(label, old.Applied, *old.Baseline, desired)
			if err != nil {
				return nil, err
			}
		case exists:
			applied = old.Applied
		}
		sections[name] = instructionSection{Baseline: &desired, Applied: applied}
	}
	return sections, nil
}

func (m *instructionMerge) text(label, local, base, desired string) (string, error) {
	if local == base {
		return desired, nil
	}
	if desired == base || local == desired {
		return local, nil
	}
	root := m.root
	directory := filepath.Join(pendingDirectory, "merge")
	if err := root.MkdirAll(directory, 0o700); err != nil {
		return "", err
	}
	var paths []string
	for i, text := range []string{local, base, desired} {
		path := filepath.Join(directory, fmt.Sprintf("%d.md", i))
		if err := root.WriteFile(path, []byte(text), 0o600); err != nil {
			return "", err
		}
		paths = append(paths, filepath.Join(root.Name(), path))
	}
	result, err := gitOutput(root.Name(), append([]string{"merge-file", "-p"}, paths...)...)
	if err == nil {
		return string(result), nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() < 1 || exit.ExitCode() > 127 {
		return "", err
	}
	result, err = gitOutput(root.Name(), append([]string{"merge-file", "-p", "--ours"}, paths...)...)
	if err != nil {
		return "", err
	}
	m.notes = append(m.notes, fmt.Sprintf("Kept worktree changes in %s (%d overlapping edits)", label, exit.ExitCode()))
	return string(result), nil
}

type instructionSource struct {
	path      string
	text      string
	directory bool
}

func (m *instructionMerge) source(path string, allowDirectory bool) (instructionSource, error) {
	root := m.root.Name()
	absolute, err := resolveInput(root, path)
	if err != nil {
		return instructionSource{}, err
	}
	if overlapsAnyPath(root, absolute, m.reserved) {
		return instructionSource{}, fmt.Errorf("instruction source overlaps generated files: %q", path)
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		return instructionSource{}, err
	}
	if info.IsDir() && allowDirectory {
		text, err := m.sharedInstructions(absolute)
		return instructionSource{path: absolute, text: text, directory: true}, err
	}
	text, err := m.readInstructionMarkdown(absolute, info)
	return instructionSource{path: absolute, text: text}, err
}

func (m *instructionMerge) sharedInstructions(path string) (string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", err
	}
	var first string
	var fragments []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".md") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return "", err
		}
		text, err := m.readInstructionMarkdown(filepath.Join(path, entry.Name()), info)
		if err != nil {
			return "", err
		}
		if entry.Name() == folderAgents {
			first = text
		} else {
			fragments = append(fragments, text)
		}
	}
	if first != "" {
		fragments = append([]string{first}, fragments...)
	}
	return strings.Join(fragments, "\n"), nil
}

func (m *instructionMerge) readInstructionMarkdown(path string, info fs.FileInfo) (string, error) {
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("expected a regular instruction file: %q", path)
	}
	if text, read := m.files[path]; read {
		return text, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	text, err := normalizeMarkdown(path, data)
	if err != nil {
		return "", err
	}
	if strings.Contains(text, markerPrefix) {
		return "", fmt.Errorf("%s contains reserved instruction markers", path)
	}
	m.files[path] = text
	return text, nil
}

func worktreeMarkdown(root *os.Root, path string) (string, *fileVersion, error) {
	data, info, err := readWorktreeFile(root, path)
	if err != nil || info == nil {
		return "", nil, err
	}
	text, err := normalizeMarkdown(path, data)
	return text, info, err
}

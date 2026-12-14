package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pmezard/go-difflib/difflib"
)

type instructionMerge struct {
	root     *os.Root
	reserved []string
	files    map[string]string
	notes    []string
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
	if previous.Files[folderAgents] != "" || (!base.directory && base.path == filepath.Join(root.Name(), folderAgents)) {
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
			// With no recorded baseline, keep the recovered section intact.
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
	if isRolePath(path) {
		return m.roleSource(path)
	}
	absolute, err := resolveInput(root, path)
	if err != nil {
		return instructionSource{}, err
	}
	return m.resolvedSource(absolute, allowDirectory)
}

func (m *instructionMerge) resolvedSource(absolute string, allowDirectory bool) (instructionSource, error) {
	if overlapsAnyPath(m.root.Name(), absolute, m.reserved) {
		return instructionSource{}, fmt.Errorf("instruction source overlaps generated files: %q", absolute)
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
	if m.files == nil {
		m.files = make(map[string]string)
	}
	m.files[path] = text
	return text, nil
}

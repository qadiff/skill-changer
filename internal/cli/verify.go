package cli

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type statusVerification struct {
	OK     bool                `json:"ok"`
	Issues []verificationIssue `json:"issues"`
}

type verificationIssue struct {
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

func verifyAppliedState(root *os.Root, state loadState) *statusVerification {
	result := &statusVerification{Issues: []verificationIssue{}}
	managed := state.managedTargets()
	for _, target := range sortedKeys(managed) {
		for _, name := range sortedKeys(managed[target]) {
			result.verifyItem(root, filepath.Join(target, name), managed[target][name], "skill")
		}
	}
	for _, path := range sortedKeys(state.Instructions.Files) {
		result.verifyItem(root, path, state.Instructions.Files[path], "instructions")
	}
	result.verifyOverride(root, state)
	if state.Instructions.Claude != nil {
		result.verifyClaude(root, state.Instructions)
	}
	result.OK = len(result.Issues) == 0
	return result
}

func (v *statusVerification) addError(path, kind, message string) {
	v.Issues = append(v.Issues, verificationIssue{path, kind, "error", message})
}

func (v *statusVerification) verifyItem(root *os.Root, path, expected, kind string) {
	info, err := inspectItemPath(root, path, true)
	target, isLink := strings.CutPrefix(expected, linkStatePrefix)
	switch {
	case err != nil:
		v.addError(path, "unverifiable_"+kind, err.Error())
	case info == nil:
		v.addError(path, "missing_"+kind, "Managed "+kind+" missing")
	case isLink:
		v.verifyLink(root, path, target, info, kind == "instructions")
	case !info.IsDir() && !info.Mode().IsRegular():
		v.addError(path, "changed_"+kind, "Expected a copy")
	default:
		digest, err := itemDigest(filepath.Join(root.Name(), path), digestWithPermissions)
		if err != nil {
			v.addError(path, "unverifiable_"+kind, err.Error())
		} else if digest != expected {
			v.addError(path, "changed_"+kind, "Copied contents or permissions differ from the applied state")
		}
	}
}

func (v *statusVerification) verifyLink(root *os.Root, path, expected string, info fs.FileInfo, fileOnly bool) {
	if info.Mode()&os.ModeSymlink == 0 {
		v.addError(path, "wrong_link", fmt.Sprintf("Expected a symbolic link to %q", expected))
		return
	}
	target, err := root.Readlink(path)
	if err != nil {
		v.addError(path, "unverifiable_link", err.Error())
		return
	}
	if target != expected {
		v.addError(path, "wrong_link", fmt.Sprintf("Symbolic link points to %q. Expected %q", target, expected))
		return
	}
	info, err = inspectRecordedLinkTarget(target)
	switch {
	case err != nil:
		v.addError(path, "unverifiable_link", fmt.Sprintf("Cannot verify target %q. %s", target, err))
	case info == nil:
		v.addError(path, "broken_link", fmt.Sprintf("Symbolic link target %q is missing", target))
	case fileOnly && !info.Mode().IsRegular():
		v.addError(path, "broken_link", fmt.Sprintf("Instruction target %q must be a file", target))
	case !info.IsDir() && !info.Mode().IsRegular():
		v.addError(path, "broken_link", fmt.Sprintf("Symbolic link target %q must be a file or directory", target))
	}
}

// Load records links to resolved absolute sources. Check that same path without
// following any links that may have been introduced since load.
func inspectRecordedLinkTarget(target string) (fs.FileInfo, error) {
	if !filepath.IsAbs(target) || filepath.Clean(target) != target {
		return nil, fmt.Errorf("expected a resolved absolute path")
	}
	base := filepath.VolumeName(target) + string(filepath.Separator)
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	relative, err := filepath.Rel(base, target)
	if err != nil {
		return nil, err
	}
	return inspectPath(root, relative)
}

func (v *statusVerification) verifyOverride(root *os.Root, state loadState) {
	expected := appliedOverrideDigest(state)
	if expected == "" && state.Instructions.Files[folderAgents] == "" {
		return
	}
	data, info, err := readWorktreeFile(root, overrideAgents)
	switch {
	case err != nil:
		v.addError(overrideAgents, "unverifiable_instructions", err.Error())
		return
	case info == nil:
		if expected != "" {
			v.addError(overrideAgents, "missing_instructions", "Generated instructions file is missing")
		}
		return
	}
	text, err := normalizeMarkdown(overrideAgents, data)
	switch {
	case err != nil:
		v.addError(overrideAgents, "invalid_instructions", err.Error())
	case overrideDigest(text) == expected:
		return
	case expected == "":
		v.addError(overrideAgents, "hiding_instructions", "Unexpected AGENTS.override.md hides the managed AGENTS.md")
	default:
		if err := checkOverrideStructure(text, state.Instructions.Sections); err != nil {
			v.addError(overrideAgents, "invalid_instructions", err.Error())
			return
		}
		v.Issues = append(v.Issues, verificationIssue{overrideAgents, "modified_instructions", "advisory",
			"Generated instructions differ from the applied state. Review the local edits"})
	}
}

func appliedOverrideDigest(state loadState) string {
	if digest := state.Instructions.OverrideDigest; digest != nil {
		return *digest
	}
	// Older manifests record sections, including edits retained after unload.
	if len(state.Roles) == 0 {
		return ""
	}
	return overrideDigest(renderInstructions(state.Instructions.Sections, instructionOrder(state.Roles)))
}

func checkOverrideStructure(text string, expected map[string]instructionSection) error {
	sections, err := parseInstructions(text)
	if err != nil {
		return err
	}
	if sections == nil {
		return fmt.Errorf("generated instructions header is missing")
	}
	if name, ok := unexpectedSection(sections, expected); ok {
		return fmt.Errorf("unexpected generated instruction section %q", name)
	}
	return nil
}

func (v *statusVerification) verifyClaude(root *os.Root, instructions instructionState) {
	line := instructions.Claude.line()
	data, info, err := readWorktreeFile(root, claudeFilename)
	if err != nil {
		v.addError(claudeFilename, "unverifiable_claude_import", err.Error())
		return
	}
	if info == nil {
		v.addError(claudeFilename, "missing_claude_import", "CLAUDE.md is missing")
		return
	}
	block, err := findClaudeImport(string(data), line)
	switch {
	case err != nil:
		v.addError(claudeFilename, "invalid_claude_import", err.Error())
	case block.line == "":
		v.addError(claudeFilename, "missing_claude_import", "Managed import "+line+" is missing")
	case line == claudeImportLine || line == "@"+folderAgents && instructions.Files[folderAgents] != "":
		return // Managed files are verified separately.
	default:
		source := strings.ReplaceAll(strings.TrimPrefix(line, "@"), `\ `, " ")
		info, err := os.Lstat(pathFrom(root.Name(), source))
		if err != nil || !info.Mode().IsRegular() {
			v.addError(claudeFilename, "broken_claude_import", "Cannot read imported file "+line)
		}
	}
}

func (v *statusVerification) write(stdout io.Writer, worktree string) error {
	if v.OK {
		_, err := fmt.Fprintln(stdout, "Verification passed for", tableCell(worktree))
		return err
	}
	if _, err := fmt.Fprintln(stdout, "Verification found discrepancies in", tableCell(worktree)); err != nil {
		return err
	}
	for _, issue := range v.Issues {
		if _, err := fmt.Fprintf(stdout, "  [%s] %s — %s\n", issue.Severity, tableCell(issue.Path), tableCell(issue.Message)); err != nil {
			return err
		}
	}
	return nil
}

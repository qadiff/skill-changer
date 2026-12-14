package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	claudeFilename     = "CLAUDE.md"
	claudeImportLine   = "@" + overrideAgents
	claudeImportPrefix = markerPrefix + "claude-import:"
	claudeImportBegin  = claudeImportPrefix + "begin" + markerSuffix
	claudeImportEnd    = claudeImportPrefix + "end" + markerSuffix
)

type claudeImportState struct {
	Line      string `json:"line,omitempty"` // Empty in manifests that used @AGENTS.override.md.
	Created   bool   `json:"created,omitempty"`
	Separator string `json:"separator,omitempty"`
}

func (s *claudeImportState) line() string {
	return cmp.Or(s.Line, claudeImportLine)
}

// An import grants ownership of the whole file only if we created it and
// the original block still accounts for every byte.
func (s *claudeImportState) ownedDigest(root *os.Root) (string, error) {
	data, info, err := readWorktreeFile(root, claudeFilename)
	if err != nil || info == nil {
		return "", err
	}
	start, end, err := findClaudeImport(string(data), s.line())
	if err != nil {
		return "", err
	}
	if !s.Created || start != 0 || end != len(data) {
		return "", fmt.Errorf("cannot replace %s containing personal instructions", claudeFilename)
	}
	return info.digest, nil
}

func claudeSourceLine(root, source string) (string, error) {
	path, err := filepath.Rel(root, source)
	if err != nil {
		return "", err
	}
	path = filepath.ToSlash(path)
	if strings.ContainsAny(path, "\r\n\t\\`") || strings.Contains(path, claudeImportPrefix) {
		return "", fmt.Errorf("unsupported Claude import path %q", path)
	}
	return "@" + strings.ReplaceAll(path, " ", `\ `), nil
}

func importBlock(line, newline string) string {
	return claudeImportBegin + newline + line + newline + claudeImportEnd + newline
}

// An inherited import block can be removed without taking ownership of the file.
// Leave links and other non-regular files alone when no ownership was recorded.
func inheritedClaudeImport(root *os.Root) (*claudeImportState, error) {
	info, err := root.Lstat(claudeFilename)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, err
	}
	return &claudeImportState{}, nil
}

func prepareClaudeImport(tx *transaction, line string, previous *claudeImportState) (*claudeImportState, error) {
	if line == "" && previous == nil {
		return nil, nil
	}
	data, info, err := readWorktreeFile(tx.root, claudeFilename)
	if err != nil {
		return nil, err
	}
	body := string(data)
	updated, next, err := planClaudeImport(body, line, info != nil, previous)
	if err != nil {
		return nil, err
	}
	if updated == body {
		return next, nil
	}
	if updated == "" && previous != nil && previous.Created {
		tx.stageRemoval(claudeFilename, info)
		return next, nil
	}
	return next, tx.stageFileWithExistingMode(claudeFilename, []byte(updated), 0o644, info)
}

func planClaudeImport(body, line string, exists bool, previous *claudeImportState) (string, *claudeImportState, error) {
	expected := line
	if previous != nil {
		expected = previous.line()
	}
	start, end, err := findClaudeImport(body, expected)
	if err != nil {
		return "", nil, err
	}
	if start >= 0 && line == expected {
		if previous == nil {
			previous = &claudeImportState{Line: line}
		}
		return body, previous, nil
	}
	if start >= 0 {
		body = removeImport(body, start, end, previous.Separator)
		exists = !previous.Created || body != ""
	}
	if line == "" {
		return body, nil, nil
	}
	for existing := range strings.SplitSeq(body, "\n") {
		if strings.TrimSuffix(existing, "\r") == line {
			return body, nil, nil
		}
	}
	newline := lineEndingForAppend(body)
	state := &claudeImportState{Created: !exists, Line: line}
	if body != "" && !strings.HasSuffix(body, "\n") {
		state.Separator = newline
	}
	return body + state.Separator + importBlock(line, newline), state, nil
}

func removeImport(body string, start, end int, separator string) string {
	// A newline inserted before the block also separates any later user text.
	if end == len(body) && (separator == "\n" || separator == "\r\n") && strings.HasSuffix(body[:start], separator) {
		start -= len(separator)
	}
	return body[:start] + body[end:]
}

func findClaudeImport(body, line string) (int, int, error) {
	count := strings.Count(body, claudeImportPrefix)
	if count == 0 {
		return -1, 0, nil
	}
	start := strings.Index(body, claudeImportBegin)
	if count == 2 && start >= 0 && (start == 0 || body[start-1] == '\n') {
		rest := body[start:]
		for _, newline := range []string{"\n", "\r\n"} {
			block := importBlock(line, newline)
			if strings.HasPrefix(rest, block) {
				return start, start + len(block), nil
			}
			if rest == strings.TrimRight(block, "\r\n") {
				return start, len(body), nil
			}
		}
	}
	return -1, 0, fmt.Errorf("malformed or colliding skill-changer import markers in %s", claudeFilename)
}

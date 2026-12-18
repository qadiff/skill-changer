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
	claudeFilename         = "CLAUDE.md"
	claudeImportLine       = "@" + overrideAgents
	claudeImportPrefix     = markerPrefix + "claude-import:"
	claudeImportBegin      = claudeImportPrefix + "begin" + markerSuffix
	claudeImportEnd        = claudeImportPrefix + "end" + markerSuffix
	invalidClaudePathChars = "\r\n\t\\`"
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
	block, err := findClaudeImport(string(data), s.line())
	if err != nil {
		return "", err
	}
	if !s.Created || block.line == "" || block.start != 0 || block.end != len(data) {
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
	if strings.ContainsAny(path, invalidClaudePathChars) || strings.Contains(path, claudeImportPrefix) {
		return "", fmt.Errorf("unsupported Claude import path %q", path)
	}
	return "@" + strings.ReplaceAll(path, " ", `\ `), nil
}

func importBlock(line, newline string) string {
	return claudeImportBegin + newline + line + newline + claudeImportEnd + newline
}

func prepareClaudeImport(tx *transaction, line string, previous *claudeImportState) (*claudeImportState, error) {
	if line == "" && previous == nil {
		// A worktree may inherit a block without its state. Inspect only regular files.
		info, err := tx.root.Lstat(claudeFilename)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil || !info.Mode().IsRegular() {
			return nil, err
		}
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
	var expected string
	if previous != nil {
		expected = previous.line()
	}
	block, err := findClaudeImport(body, expected)
	if err != nil {
		return "", nil, err
	}
	if block.line != "" {
		if previous == nil {
			previous = &claudeImportState{Line: block.line}
		}
		if line == block.line {
			return body, previous, nil
		}
		body = removeImport(body, block.start, block.end, previous.Separator)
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

type claudeImportSpan struct {
	line       string
	start, end int
}

var errMalformedClaudeImport = errors.New("malformed or colliding skill-changer import markers in " + claudeFilename)

func findClaudeImport(body, expected string) (claudeImportSpan, error) {
	count := strings.Count(body, claudeImportPrefix)
	if count == 0 {
		return claudeImportSpan{}, nil
	}
	start := strings.Index(body, claudeImportBegin)
	if count != 2 || start < 0 || (start > 0 && body[start-1] != '\n') {
		return claudeImportSpan{}, errMalformedClaudeImport
	}
	rest := body[start:]
	header, content, _ := strings.Cut(rest, "\n")
	newline := "\n"
	if strings.HasSuffix(header, "\r") {
		newline = "\r\n"
	}
	line, _, _ := strings.Cut(content, "\n")
	line = strings.TrimSuffix(line, "\r")
	if !matchesClaudeImport(line, expected) {
		return claudeImportSpan{}, errMalformedClaudeImport
	}
	block := importBlock(line, newline)
	switch {
	case strings.HasPrefix(rest, block):
		return claudeImportSpan{line, start, start + len(block)}, nil
	case rest == strings.TrimSuffix(block, newline):
		return claudeImportSpan{line, start, len(body)}, nil
	default:
		return claudeImportSpan{}, errMalformedClaudeImport
	}
}

func matchesClaudeImport(line, expected string) bool {
	if expected != "" {
		return line == expected
	}
	// Generated imports escape spaces and leave the rest of the path literal.
	path, ok := strings.CutPrefix(line, "@")
	return ok && path != "" && !strings.ContainsAny(strings.ReplaceAll(path, `\ `, ""), invalidClaudePathChars+" ")
}

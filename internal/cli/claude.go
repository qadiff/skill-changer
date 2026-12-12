package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

const (
	claudeFilename        = "CLAUDE.md"
	claudeImportLine      = "@" + overrideAgents
	claudeImportPrefix    = markerPrefix + "claude-import:"
	claudeImportBegin     = claudeImportPrefix + "begin" + markerSuffix
	claudeImportEnd       = claudeImportPrefix + "end" + markerSuffix
	claudeImportBlock     = claudeImportBegin + "\n" + claudeImportLine + "\n" + claudeImportEnd + "\n"
	claudeImportBlockCRLF = claudeImportBegin + "\r\n" + claudeImportLine + "\r\n" + claudeImportEnd + "\r\n"
)

type claudeImportState struct {
	Created   bool   `json:"created,omitempty"`
	Separator string `json:"separator,omitempty"`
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

func prepareClaudeImport(tx *transaction, active bool, previous *claudeImportState, skillTargets []string) (*claudeImportState, error) {
	if !active && previous == nil {
		return nil, nil
	}
	for _, target := range skillTargets {
		if target != "" && pathsOverlap(target, claudeFilename) {
			return nil, fmt.Errorf("%s overlaps the skill target %q", claudeFilename, target)
		}
	}
	data, info, err := readWorktreeFile(tx.root, claudeFilename)
	if err != nil {
		return nil, err
	}
	body := string(data)
	updated, next, err := planClaudeImport(body, active, info != nil, previous)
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

func planClaudeImport(body string, active, exists bool, previous *claudeImportState) (string, *claudeImportState, error) {
	start, end, err := findClaudeImport(body)
	if err != nil {
		return "", nil, err
	}
	if active {
		if start >= 0 {
			if previous == nil {
				previous = &claudeImportState{}
			}
			return body, previous, nil
		}
		for line := range strings.SplitSeq(body, "\n") {
			if strings.TrimSuffix(line, "\r") == claudeImportLine {
				return body, nil, nil
			}
		}
		newline := lineEndingForAppend(body)
		block := claudeImportBlock
		if newline == "\r\n" {
			block = claudeImportBlockCRLF
		}
		state := &claudeImportState{Created: !exists}
		if body != "" && !strings.HasSuffix(body, "\n") {
			state.Separator = newline
		}
		return body + state.Separator + block, state, nil
	}
	if start < 0 || previous == nil {
		return body, nil, nil
	}
	// A newline inserted before the block also separates any later user text.
	separator := previous.Separator
	if end == len(body) && (separator == "\n" || separator == "\r\n") && strings.HasSuffix(body[:start], separator) {
		start -= len(separator)
	}
	return body[:start] + body[end:], nil, nil
}

func findClaudeImport(body string) (int, int, error) {
	count := strings.Count(body, claudeImportPrefix)
	if count == 0 {
		return -1, 0, nil
	}
	start := strings.Index(body, claudeImportBegin)
	if count == 2 && start >= 0 && (start == 0 || body[start-1] == '\n') {
		rest := body[start:]
		for _, block := range []string{claudeImportBlock, claudeImportBlockCRLF} {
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

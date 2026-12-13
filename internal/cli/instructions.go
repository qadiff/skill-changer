package cli

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
)

type instructionState struct {
	BaseSource     string                        `json:"base_source,omitempty"`
	FolderAnchor   *string                       `json:"folder_anchor,omitempty"`
	Sections       map[string]instructionSection `json:"sections,omitempty"`
	OverrideDigest *string                       `json:"override_digest,omitempty"` // Nil for older manifests, empty when nothing was generated.
	Claude         *claudeImportState            `json:"claude,omitempty"`
}

type instructionSection struct {
	Baseline *string `json:"baseline,omitempty"` // Unknown for sections recovered without state.
	Applied  string  `json:"applied"`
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
	claude   *claudeImportState
}

func prepareInstructions(tx *transaction, cfg config, previous instructionState, roles, skillTargets []string) (preparedInstructions, error) {
	firstChange := len(tx.changes)
	override, err := readInstructionOverride(tx.root, previous)
	if err != nil {
		return preparedInstructions{}, err
	}

	reserved := slices.Concat(skillTargets, []string{stateDirectory, overrideAgents})
	if cfg.Claude || previous.Claude != nil {
		reserved = append(reserved, claudeFilename)
	}
	merge := instructionMerge{root: tx.root, reserved: reserved}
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
	digest := ""
	if generated != "" {
		digest = fileDigest([]byte(generated), 0)
	}
	next.OverrideDigest = &digest
	override.preserveEdits(next.Sections)
	if err := override.stage(tx, generated); err != nil {
		return preparedInstructions{}, err
	}
	claudeActive := cfg.Claude && generated != ""
	next.Claude, err = prepareClaudeImport(tx, claudeActive, override.claude, skillTargets)
	if err != nil {
		return preparedInstructions{}, err
	}
	return preparedInstructions{
		state:   next,
		sources: sortedKeys(merge.files),
		outputs: changePaths(tx.changes[firstChange:]),
		notes:   merge.notes,
	}, nil
}

func prepareUnloadInstructions(tx *transaction, previous instructionState) (instructionState, error) {
	override, err := readInstructionOverride(tx.root, previous)
	if err != nil {
		return instructionState{}, err
	}
	if err := override.stage(tx, ""); err != nil {
		return instructionState{}, err
	}
	if _, err := prepareClaudeImport(tx, false, override.claude, nil); err != nil {
		return instructionState{}, err
	}

	previous.Claude = nil
	previous.OverrideDigest = nil
	previous.Sections = make(map[string]instructionSection)
	override.preserveEdits(previous.Sections)
	if len(previous.Sections) == 0 {
		return instructionState{}, nil
	}
	return previous, nil
}

func (o instructionOverride) preserveEdits(next map[string]instructionSection) {
	for name, section := range o.sections {
		if _, active := next[name]; active {
			continue
		}
		if section.Baseline == nil || section.Applied != *section.Baseline {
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

func readInstructionOverride(root *os.Root, previous instructionState) (instructionOverride, error) {
	text, info, err := worktreeMarkdown(root, overrideAgents)
	if err != nil {
		return instructionOverride{}, err
	}
	override := instructionOverride{
		text:     text,
		info:     info,
		owned:    strings.HasPrefix(text, generatedHeader+"\n"),
		sections: previous.Sections,
		claude:   previous.Claude,
	}
	if !override.owned {
		return override, nil
	}
	sections, err := parseInstructions(text)
	if err != nil {
		return instructionOverride{}, fmt.Errorf("%s: %w", overrideAgents, err)
	}
	// With no saved baseline, both load and unload must retain inherited
	// sections. They may contain edits that exist only in this worktree.
	inherited := len(previous.Sections) == 0
	if inherited && override.claude == nil {
		override.claude, err = inheritedClaudeImport(root)
		if err != nil {
			return instructionOverride{}, err
		}
	}
	override.sections = make(map[string]instructionSection, len(sections))
	maps.Copy(override.sections, previous.Sections)
	for name, applied := range sections {
		section, known := previous.Sections[name]
		if !known && !inherited {
			return instructionOverride{}, fmt.Errorf("%s: unexpected instruction section %q", overrideAgents, name)
		}
		section.Applied = applied
		override.sections[name] = section
	}
	return override, nil
}

func worktreeMarkdown(root *os.Root, path string) (string, *fileVersion, error) {
	data, info, err := readWorktreeFile(root, path)
	if err != nil || info == nil {
		return "", nil, err
	}
	text, err := normalizeMarkdown(path, data)
	return text, info, err
}

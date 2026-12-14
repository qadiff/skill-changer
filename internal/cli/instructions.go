package cli

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
)

type instructionState struct {
	Files          map[string]string             `json:"files,omitempty"`
	BaseSource     string                        `json:"base_source,omitempty"`
	FolderAnchor   *string                       `json:"folder_anchor,omitempty"`
	Sections       map[string]instructionSection `json:"sections,omitempty"`
	OverrideDigest *string                       `json:"override_digest,omitempty"` // Nil for older manifests, empty when nothing was generated.
	Claude         *claudeImportState            `json:"claude,omitempty"`
}

func (s instructionState) valid() bool {
	if s.Claude != nil {
		line := s.Claude.line()
		if !strings.HasPrefix(line, "@") || strings.ContainsAny(line, "\r\n") || s.Files[claudeFilename] != "" {
			return false
		}
	}
	for path, digest := range s.Files {
		if digest == "" || (path != folderAgents && path != claudeFilename) {
			return false
		}
	}
	return true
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
}

func prepareInstructions(tx *transaction, cfg config, previous instructionState, selected roleSelection, skillTargets []string) (preparedInstructions, error) {
	firstChange := len(tx.changes)
	override, err := readInstructionOverride(tx.root, previous.Sections)
	if err != nil {
		return preparedInstructions{}, err
	}

	reserved, err := cfg.instructionOutputs(selected.files, previous, skillTargets)
	if err != nil {
		return preparedInstructions{}, err
	}
	merge := instructionMerge{root: tx.root, reserved: reserved}
	if len(previous.Sections) == 0 && len(override.sections) != 0 {
		merge.notes = append(merge.notes, "Recovered instructions from "+overrideAgents+" without a saved baseline. Review them against the source.")
	}
	agentsFile, common, err := merge.instructionFile(cfg.Source, selected.files.Agents)
	if err != nil {
		return preparedInstructions{}, fmt.Errorf("instructions.agents: %w", err)
	}
	claudeFile, _, err := merge.instructionFile(cfg.Source, selected.files.Claude)
	if err != nil {
		return preparedInstructions{}, fmt.Errorf("instructions.claude: %w", err)
	}
	next := instructionState{BaseSource: agentsFile.source}
	if selected.files.Agents == nil {
		next, common, err = merge.common(cfg.AgentsBase, previous)
		if err != nil {
			return preparedInstructions{}, err
		}
	}
	if err := next.place(tx, folderAgents, agentsFile, previous.Files[folderAgents]); err != nil {
		return preparedInstructions{}, err
	}
	// The empty section name holds the common instructions.
	order := append([]string{""}, selected.names...)
	next.Sections, err = merge.sections(common, cfg.Roles, order, override.sections)
	if err != nil {
		return preparedInstructions{}, err
	}
	if err := override.apply(tx, &next, order); err != nil {
		return preparedInstructions{}, err
	}
	if err := next.placeClaude(tx, previous, claudeFile, cfg.Claude); err != nil {
		return preparedInstructions{}, err
	}
	return preparedInstructions{
		state:   next,
		sources: sortedKeys(merge.files),
		outputs: changePaths(tx.changes[firstChange:]),
		notes:   merge.notes,
	}, nil
}

func (cfg config) instructionOutputs(files instructionConfig, previous instructionState, skillTargets []string) ([]string, error) {
	reserved := slices.Concat(skillTargets, []string{stateDirectory, overrideAgents})
	agents, claude := files.Agents, files.Claude
	if agents != nil || previous.Files[folderAgents] != "" {
		reserved = append(reserved, folderAgents)
	}
	if cfg.Claude || previous.Claude != nil || claude != nil || previous.Files[claudeFilename] != "" {
		for _, target := range skillTargets {
			if pathsOverlap(target, claudeFilename) {
				return nil, fmt.Errorf("%s overlaps the skill target %q", claudeFilename, target)
			}
		}
		reserved = append(reserved, claudeFilename)
	}
	return reserved, nil
}

func (s instructionSection) edited() bool {
	return s.Baseline == nil || s.Applied != *s.Baseline
}

func (o instructionOverride) apply(tx *transaction, next *instructionState, order []string) error {
	// Codex prefers an override over AGENTS.md. Keep the live file visible
	// when there are no extra instructions or saved edits to compose.
	generated := ""
	if next.Files[folderAgents] == "" || len(next.Sections) > 1 || next.Sections[""].edited() {
		generated = renderInstructions(next.Sections, order)
	} else if !o.owned && o.text != "" {
		return fmt.Errorf("existing %s would hide %s", overrideAgents, folderAgents)
	}
	digest := ""
	if generated != "" {
		digest = fileDigest([]byte(generated), 0)
	}
	next.OverrideDigest = &digest
	o.preserveEdits(next.Sections)
	return o.stage(tx, generated)
}

func prepareUnloadInstructions(tx *transaction, previous instructionState) (instructionState, error) {
	override, err := readInstructionOverride(tx.root, previous.Sections)
	if err != nil {
		return instructionState{}, err
	}
	if override.owned && len(previous.Sections) == 0 && previous.Claude == nil && previous.Files[claudeFilename] == "" {
		previous.Claude, err = inheritedClaudeImport(tx.root)
		if err != nil {
			return instructionState{}, err
		}
	}
	if err := override.stage(tx, ""); err != nil {
		return instructionState{}, err
	}
	var cleared instructionState
	for _, path := range sortedKeys(previous.Files) {
		if err := cleared.place(tx, path, itemSource{}, previous.Files[path]); err != nil {
			return instructionState{}, err
		}
	}
	if _, err := prepareClaudeImport(tx, "", previous.Claude); err != nil {
		return instructionState{}, err
	}

	previous.Files = nil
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
		if _, active := next[name]; !active && section.edited() {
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

func readInstructionOverride(root *os.Root, previous map[string]instructionSection) (instructionOverride, error) {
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
	// Even without state, the generated file may contain local edits.
	if !override.owned {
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

func worktreeMarkdown(root *os.Root, path string) (string, *fileVersion, error) {
	data, info, err := readWorktreeFile(root, path)
	if err != nil || info == nil {
		return "", nil, err
	}
	text, err := normalizeMarkdown(path, data)
	return text, info, err
}

package cli

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
)

type instructionState struct {
	Files          map[string]string             `json:"files,omitempty"`
	BaseSource     string                        `json:"base_source,omitempty"`
	BaseEdits      map[string]instructionSection `json:"base_edits,omitempty"` // Inactive common sections, keyed by source.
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
	order := cfg.sectionOrder(selected)
	if selected.files.Agents == nil && len(order) != 0 {
		next, common, err = merge.common(cfg.AgentsBase, previous)
		if err != nil {
			return preparedInstructions{}, err
		}
	}
	if err := next.place(tx, folderAgents, agentsFile, previous.Files[folderAgents]); err != nil {
		return preparedInstructions{}, err
	}
	override.selectBase(previous, &next)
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

// A skills-only role leaves a handwritten AGENTS.md live in the worktree.
func (cfg config) sectionOrder(selected roleSelection) []string {
	if selected.files.Agents != nil || cfg.AgentsBase != "" || slices.ContainsFunc(selected.names, func(name string) bool {
		return cfg.Roles[name].Instructions != ""
	}) {
		return instructionOrder(selected.names)
	}
	return nil
}

// The generated document has a single common section. Save its edits with
// the file they came from before composing instructions for another source.
func (o instructionOverride) selectBase(previous instructionState, next *instructionState) {
	next.BaseEdits = maps.Clone(previous.BaseEdits)
	if previous.BaseSource == next.BaseSource {
		return
	}
	if old, ok := o.sections[""]; ok && old.edited() {
		// Recovered sections have no known source. Keep them with project guidance.
		if old.Baseline == nil && next.Files[folderAgents] == "" {
			return
		}
		if next.BaseEdits == nil {
			next.BaseEdits = make(map[string]instructionSection)
		}
		next.BaseEdits[previous.BaseSource] = old
	}
	delete(o.sections, "")
	if saved, ok := next.BaseEdits[next.BaseSource]; ok {
		o.sections[""] = saved
		delete(next.BaseEdits, next.BaseSource)
	}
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
	digest := overrideDigest(generated)
	next.OverrideDigest = &digest
	o.preserveEdits(next.Sections)
	return o.stage(tx, generated)
}

func prepareUnloadInstructions(tx *transaction, previous instructionState) (instructionState, error) {
	override, err := readInstructionOverride(tx.root, previous.Sections)
	if err != nil {
		return instructionState{}, err
	}
	if err := override.stage(tx, ""); err != nil {
		return instructionState{}, err
	}
	var cleared instructionState
	if err := cleared.place(tx, folderAgents, itemSource{}, previous.Files[folderAgents]); err != nil {
		return instructionState{}, err
	}
	if err := cleared.placeClaude(tx, previous, itemSource{}, false); err != nil {
		return instructionState{}, err
	}

	// Keep edits and merge history, without retaining ownership of any files.
	cleared.Sections = make(map[string]instructionSection)
	override.preserveEdits(cleared.Sections)
	cleared.BaseEdits = previous.BaseEdits
	cleared.BaseSource = previous.BaseSource
	cleared.FolderAnchor = previous.FolderAnchor
	return cleared, nil
}

func (s instructionState) hasHistory(root *os.Root) bool {
	if len(s.Sections) != 0 || len(s.BaseEdits) != 0 {
		return true
	}
	// Once the project config is gone, there is no shared file to compare.
	if s.FolderAnchor != nil {
		_, err := root.Lstat(configFilename)
		return !errors.Is(err, os.ErrNotExist)
	}
	return false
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
	sections, err := parseInstructions(text)
	if err != nil {
		return instructionOverride{}, fmt.Errorf("%s: %w", overrideAgents, err)
	}
	// Even without state, the generated file may contain local edits.
	override := instructionOverride{
		text: text, info: info, owned: sections != nil,
		sections: make(map[string]instructionSection, len(previous)),
	}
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

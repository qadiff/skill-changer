package cli

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

type roleSelection struct {
	names        []string
	skills       itemSources
	files        instructionConfig
	sectionOrder []string
}

func (cfg *config) prepareLoad(root string, requested []string) (roleSelection, error) {
	if err := cfg.resolveTargets(root); err != nil {
		return roleSelection{}, err
	}
	files, conflict := cfg.selectInstructions(requested)
	// Local instructions can be loaded before the first library sync.
	hasSkills := slices.ContainsFunc(requested, func(name string) bool { return len(cfg.Roles[name].skills) > 0 })
	if hasSkills || len(cfg.Settings) > 0 || files.Agents.usesLibrary() || files.Claude.usesLibrary() {
		if err := cfg.resolveLibrary(root); err != nil {
			return roleSelection{}, err
		}
	}

	result := roleSelection{files: files}
	var supplements []string
	seen := make(map[string]bool)
	skills := make(selectedSkills)
	for _, name := range requested {
		if seen[name] {
			continue
		}
		r, ok := cfg.Roles[name]
		if !ok || name == "" {
			return roleSelection{}, fmt.Errorf("unknown role %q (see skill-changer roles)", name)
		}
		seen[name] = true
		result.names = append(result.names, name)
		if r.Instructions != "" {
			supplements = append(supplements, name)
		}
		for _, skill := range r.skills {
			if err := skills.add(cfg, name, skill); err != nil {
				return roleSelection{}, err
			}
		}
	}
	// Keep skill and role validation ahead of instruction conflicts.
	if conflict != nil {
		return roleSelection{}, conflict
	}
	// Skills alone leave handwritten project instructions live in AGENTS.md.
	if files.Agents != nil || cfg.AgentsBase != "" || len(supplements) != 0 {
		result.sectionOrder = instructionOrder(supplements)
	}
	result.skills = make(itemSources, len(skills))
	for _, skill := range skills {
		result.skills[skill.name] = skill.itemSource
	}
	return result, nil
}

func (cfg config) selectInstructions(names []string) (instructionConfig, error) {
	var agents, claude instructionChoice
	for _, name := range names {
		r := cfg.Roles[name]
		if err := agents.choose(folderAgents, name, r.Agents); err != nil {
			return instructionConfig{}, err
		}
		if err := claude.choose(claudeFilename, name, r.Claude); err != nil {
			return instructionConfig{}, err
		}
	}
	// Defaults never conflict with a role. Apply them after combining explicit choices.
	return instructionConfig{Agents: agents.file, Claude: claude.file}.withDefaults(cfg.Instructions), nil
}

type instructionChoice struct {
	role string
	file *instructionFile
}

func (c *instructionChoice) choose(path, role string, file *instructionFile) error {
	if file == nil {
		return nil
	}
	if c.file != nil && (c.file.Mode != file.Mode || c.file.usesLibrary() != file.usesLibrary() ||
		filepath.Clean(c.file.Source) != filepath.Clean(file.Source)) {
		return fmt.Errorf("conflicting %s settings in roles %q and %q", path, c.role, role)
	}
	c.role, c.file = role, file
	return nil
}

// Index destinations case-insensitively, preserving the spelling used on disk.
type selectedSkills map[string]selectedSkill

type selectedSkill struct {
	itemSource
	name string
	path string
}

func (skills selectedSkills) add(cfg *config, role string, spec skillSpec) error {
	path := filepath.Clean(filepath.FromSlash(spec.name))
	base := filepath.Base(path)
	key := strings.ToLower(base)
	prev, exists := skills[key]
	if exists && prev.mode != spec.mode {
		return fmt.Errorf("conflicting modes for skill %q: %s and %s", base, prev.mode, spec.mode)
	}
	if exists && prev.path == path {
		return nil
	}
	if !filepath.IsLocal(path) || path == "." || !validSkillDestination(cfg.Targets, base) {
		return fmt.Errorf("invalid skill path %q in role %q", spec.name, role)
	}
	source, err := libraryPath(cfg.Source, path)
	if err != nil {
		return fmt.Errorf("role %q skill %q: %w", role, spec.name, err)
	}
	if exists && (prev.name != base || prev.source != source) {
		return fmt.Errorf("skills %q and %q have the same destination name %q", prev.source, source, base)
	}
	skills[key] = selectedSkill{itemSource{source, spec.mode}, base, path}
	return nil
}

func validSkillDestination(targets []string, name string) bool {
	for _, target := range targets {
		if !validOutputPath(filepath.Join(target, name)) {
			return false
		}
	}
	return true
}

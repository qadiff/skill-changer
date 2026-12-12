package cli

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type loadState struct {
	file         *fileVersion
	Version      int                          `json:"version"`
	Target       string                       `json:"target,omitempty"`
	Targets      map[string]map[string]string `json:"targets,omitempty"`
	Roles        []string                     `json:"roles"`
	Skills       map[string]string            `json:"skills,omitempty"`
	Instructions instructionState             `json:"instructions"`
}

func (s loadState) managedTargets() map[string]map[string]string {
	if len(s.Targets) > 0 {
		return s.Targets
	}
	if s.Target != "" {
		return map[string]map[string]string{s.Target: s.Skills}
	}
	return nil
}

// readState returns a zero loadState when the state file is absent.
func readState(root *os.Root) (loadState, error) {
	var state loadState
	file, err := readJSONFile(root, stateFilename, &state)
	if err != nil || file == nil {
		return loadState{}, err
	}
	state.file = file
	managed := state.managedTargets()
	if state.Version != 1 || (len(managed) == 0 && (len(state.Skills) > 0 || len(state.Roles) > 0)) {
		return loadState{}, errors.New("invalid skill-changer state")
	}
	targets := slices.Sorted(maps.Keys(managed))
	for _, target := range targets {
		if !validOutputPath(target) {
			return loadState{}, errors.New("invalid skill-changer state")
		}
		if err := validateManagedItems(target, managed[target]); err != nil {
			return loadState{}, err
		}
	}
	if _, _, overlap := overlappingTargetPair(root.Name(), targets); overlap {
		return loadState{}, errors.New("invalid skill-changer state")
	}
	return state, nil
}

func readAppliedState(path string) (loadState, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return loadState{}, err
	}
	defer root.Close()

	unlock, err := lockState(root, true)
	if err != nil {
		return loadState{}, err
	}
	defer unlock()
	return readState(root)
}

// changeRoles unloads the worktree when no roles are requested.
func changeRoles(rootPath string, requested []string, stdout io.Writer) error {
	rootPath, err := filepath.EvalSymlinks(rootPath)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()

	var cfg config
	var roles []string
	var items map[string]string
	if len(requested) > 0 {
		cfg, err = readConfig(root)
		if err != nil {
			return err
		}
		roles, items, err = selectItems(cfg, requested)
		if err != nil {
			return err
		}
	}
	unlock, err := lockState(root, false)
	if err != nil {
		return err
	}
	defer unlock()
	previous, err := readState(root)
	if err != nil {
		return err
	}

	tx, err := newTransaction(root)
	if err != nil {
		return err
	}
	defer tx.discardStaging()

	if len(requested) == 0 {
		return unloadRoles(tx, previous, stdout)
	}
	return loadRoles(tx, cfg, previous, roles, items, stdout)
}

func loadRoles(tx *transaction, cfg config, previous loadState, roles []string, items map[string]string, stdout io.Writer) error {
	rootPath := tx.root.Name()
	managed := previous.managedTargets()
	placement := itemPlanner{root: tx.root, rootPath: rootPath, scope: digestWithPermissions, link: cfg.SkillMode == skillModeLink, tx: tx}
	installed, _, err := placement.prepare(managed, cfg.Targets, items)
	if err != nil {
		return err
	}
	skillTargets := slices.Concat(cfg.Targets, slices.Sorted(maps.Keys(managed)))
	instructions, err := prepareInstructions(tx, cfg, previous.Instructions, roles, skillTargets)
	if err != nil {
		return err
	}
	for _, source := range items {
		if overlapsAnyPath(rootPath, source, instructions.outputs) {
			return fmt.Errorf("skill source overlaps generated files: %q", source)
		}
	}
	if err := prepareSettings(tx, cfg, skillTargets, instructions.sources); err != nil {
		return err
	}
	state := loadState{
		Version:      1,
		Target:       cfg.Targets[0],
		Roles:        roles,
		Instructions: instructions.state,
	}
	if len(cfg.Targets) == 1 {
		state.Skills = installed[cfg.Targets[0]]
	} else {
		state.Targets = installed
	}
	if err := tx.stageState(stateFilename, state, previous.file); err != nil {
		return err
	}
	if err := tx.commit(); err != nil {
		return err
	}
	if len(cfg.Targets) == 1 {
		fmt.Fprintf(stdout, "Loaded %s in %s (%d managed items)\n", strings.Join(roles, " "), rootPath, len(items))
	} else {
		fmt.Fprintf(stdout, "Loaded %s in %s (%d skills across %d targets)\n", strings.Join(roles, " "), rootPath, len(items), len(cfg.Targets))
	}
	for _, note := range instructions.notes {
		fmt.Fprintln(stdout, note)
	}
	return nil
}

func unloadRoles(tx *transaction, previous loadState, stdout io.Writer) error {
	rootPath := tx.root.Name()
	placement := itemPlanner{root: tx.root, rootPath: rootPath, scope: digestWithPermissions, tx: tx}
	_, actions, err := placement.prepare(previous.managedTargets(), nil, nil)
	if err != nil {
		return err
	}
	preserved, err := prepareUnloadInstructions(tx, previous.Instructions)
	if err != nil {
		return err
	}
	if len(preserved.Sections) > 0 {
		if err := tx.stageState(stateFilename, loadState{Version: 1, Instructions: preserved}, previous.file); err != nil {
			return err
		}
	} else if previous.file != nil {
		tx.stageRemoval(stateFilename, previous.file)
	}
	if len(tx.changes) == 0 {
		fmt.Fprintf(stdout, "Nothing loaded in %s\n", rootPath)
		return nil
	}
	if err := tx.commit(); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Unloaded in %s (%d managed items removed)\n", rootPath, len(actions))
	return nil
}

type selectedSkill struct {
	name   string
	path   string
	source string
}

func selectItems(cfg config, requested []string) ([]string, map[string]string, error) {
	selected := make(map[string]selectedSkill)
	var roles []string
	for _, name := range requested {
		role, ok := cfg.Roles[name]
		if !ok || name == "" {
			return nil, nil, fmt.Errorf("unknown role %q (see skill-changer roles)", name)
		}
		if slices.Contains(roles, name) {
			continue
		}
		roles = append(roles, name)
		for _, entry := range role.Skills {
			path := filepath.Clean(filepath.FromSlash(entry))
			base := filepath.Base(path)
			key := strings.ToLower(base)
			previous, exists := selected[key]
			if exists && previous.path == path {
				continue
			}
			if !filepath.IsLocal(path) || path == "." || !validSkillDestination(cfg.Targets, base) {
				return nil, nil, fmt.Errorf("invalid skill path %q in role %q", entry, name)
			}
			source, err := resolveInput(cfg.Source, path)
			if err != nil {
				return nil, nil, fmt.Errorf("role %q skill %q: %w", name, entry, err)
			}
			relative, err := filepath.Rel(cfg.Source, source)
			if err != nil || !filepath.IsLocal(relative) {
				return nil, nil, fmt.Errorf("skill path must stay within source: %q", entry)
			}
			if exists && (previous.name != base || previous.source != source) {
				return nil, nil, fmt.Errorf("skills %q and %q have the same destination name %q", previous.source, source, base)
			}
			selected[key] = selectedSkill{name: base, path: path, source: source}
		}
	}
	items := make(map[string]string, len(selected))
	for _, item := range selected {
		items[item.name] = item.source
	}
	return roles, items, nil
}

func validSkillDestination(targets []string, name string) bool {
	for _, target := range targets {
		if !validOutputPath(filepath.Join(target, name)) {
			return false
		}
	}
	return true
}

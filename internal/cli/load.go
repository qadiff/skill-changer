package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

type loadState struct {
	file         *fileVersion
	Version      int               `json:"version"`
	Target       string            `json:"target,omitempty"`
	Targets      targetSkills      `json:"targets,omitempty"`
	Roles        []string          `json:"roles"`
	Skills       map[string]string `json:"skills,omitempty"`
	Instructions instructionState  `json:"instructions"`
}

func (s loadState) managedTargets() targetSkills {
	if len(s.Targets) > 0 {
		return s.Targets
	}
	if s.Target != "" {
		return targetSkills{s.Target: s.Skills}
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
	if state.Version != 1 || !state.Instructions.valid() ||
		(len(managed) == 0 && (len(state.Skills) > 0 || len(state.Roles) > 0)) {
		return loadState{}, errors.New("invalid skill-changer state")
	}
	targets := sortedKeys(managed)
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

func readAppliedState(path string, verify bool) (worktreeStatus, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return worktreeStatus{}, err
	}
	defer root.Close()

	unlock, err := lockState(root, true)
	if err != nil {
		return worktreeStatus{}, err
	}
	defer unlock()
	state, err := readState(root)
	if err != nil {
		return worktreeStatus{}, err
	}
	row := state.status(path)
	if verify {
		row.Verification = verifyAppliedState(root, state)
	}
	return row, nil
}

// changeRoles unloads the worktree when no roles are requested.
func changeRoles(rootPath string, requested []string, stdout io.Writer) error {
	root, err := openResolvedRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()

	var cfg config
	var selected roleSelection
	if len(requested) > 0 {
		cfg, err = decodeConfig(root)
		if err != nil {
			return err
		}
		selected, err = cfg.prepareLoad(root.Name(), requested)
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
	return loadRoles(tx, cfg, previous, selected, stdout)
}

func loadRoles(tx *transaction, cfg config, previous loadState, selected roleSelection, stdout io.Writer) error {
	roles, items := selected.names, selected.skills
	rootPath := tx.root.Name()
	managed := previous.managedTargets()
	placement := tx.planner(digestWithPermissions)
	installed, _, err := placement.prepare(managed, cfg.Targets, items)
	if err != nil {
		return err
	}
	skillTargets := slices.Concat(cfg.Targets, sortedKeys(managed))
	instructions, err := prepareInstructions(tx, cfg, previous.Instructions, selected, skillTargets)
	if err != nil {
		return err
	}
	for _, item := range items {
		source := item.source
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
	switch {
	case len(items) == 0:
		fmt.Fprintf(stdout, "Loaded %s in %s\n", strings.Join(roles, " "), rootPath)
	case len(cfg.Targets) == 1:
		fmt.Fprintf(stdout, "Loaded %s in %s (%d managed items)\n", strings.Join(roles, " "), rootPath, len(items))
	default:
		fmt.Fprintf(stdout, "Loaded %s in %s (%d skills across %d targets)\n", strings.Join(roles, " "), rootPath, len(items), len(cfg.Targets))
	}
	for _, note := range instructions.notes {
		fmt.Fprintln(stdout, note)
	}
	return nil
}

func unloadRoles(tx *transaction, previous loadState, stdout io.Writer) error {
	rootPath := tx.root.Name()
	placement := tx.planner(digestWithPermissions)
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
	if len(actions) == 0 {
		fmt.Fprintf(stdout, "Unloaded in %s\n", rootPath)
	} else {
		fmt.Fprintf(stdout, "Unloaded in %s (%d managed items removed)\n", rootPath, len(actions))
	}
	return nil
}

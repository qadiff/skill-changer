package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	pendingDirectory  = stateDirectory + "/pending"
	finishedDirectory = stateDirectory + "/finished"
	journalFilename   = pendingDirectory + "/journal.json"
)

var errDestinationChanged = errors.New("destination changed while applying updates")

type change struct {
	Path    string `json:"path"`
	Stage   string `json:"stage,omitempty"`
	HadOld  bool   `json:"had_old"`
	OldLink string `json:"old_link,omitempty"`
	NewLink string `json:"new_link,omitempty"`
}

func changePaths(changes []change) []string {
	paths := make([]string, 0, len(changes))
	for _, item := range changes {
		paths = append(paths, item.Path)
	}
	return paths
}

type transaction struct {
	root    *os.Root
	changes []change
	staged  int
	started bool
}

func newTransaction(root *os.Root) (*transaction, error) {
	if err := root.Mkdir(pendingDirectory, 0o700); err != nil {
		return nil, err
	}
	return &transaction{root: root}, nil
}

func (tx *transaction) stagePath() string {
	tx.staged++
	return filepath.Join(pendingDirectory, fmt.Sprintf("new-%d", tx.staged))
}

func (tx *transaction) stageFile(path string, data []byte, mode os.FileMode, hadOld bool) error {
	stage := tx.stagePath()
	if err := tx.root.WriteFile(stage, data, mode); err != nil {
		return err
	}
	tx.changes = append(tx.changes, change{Path: path, Stage: stage, HadOld: hadOld})
	return nil
}

func (tx *transaction) stageFileWithExistingMode(path string, data []byte, mode os.FileMode, previous os.FileInfo) error {
	if previous != nil {
		mode = previous.Mode().Perm()
	}
	return tx.stageFile(path, data, mode, previous != nil)
}

func (tx *transaction) stageRemoval(path string) {
	tx.changes = append(tx.changes, change{Path: path, HadOld: true})
}

func (tx *transaction) discardStaging() {
	if !tx.started {
		_ = tx.root.RemoveAll(pendingDirectory)
	}
}

func (tx *transaction) commit() error {
	if len(tx.changes) == 0 {
		return nil
	}
	if err := tx.publishJournal(); err != nil {
		return err
	}
	err := tx.applyChanges(len(tx.changes))
	if err == nil {
		err = finishTransaction(tx.root)
	}
	if err != nil {
		return errors.Join(err, recoverTransaction(tx.root))
	}
	return nil
}

func (tx *transaction) applyChanges(count int) error {
	for i, item := range tx.changes[:count] {
		if err := tx.apply(i, item); err != nil {
			return fmt.Errorf("apply %q: %w", item.Path, err)
		}
	}
	return nil
}

func (tx *transaction) publishJournal() error {
	data, err := json.Marshal(tx.changes)
	if err != nil {
		return err
	}
	// Publish the complete journal before moving the first destination.
	journalStage := filepath.Join(pendingDirectory, "journal.tmp")
	if err := tx.root.WriteFile(journalStage, data, 0o600); err != nil {
		return err
	}
	if err := tx.root.Rename(journalStage, journalFilename); err != nil {
		return err
	}
	tx.started = true
	return nil
}

func (tx *transaction) apply(index int, item change) error {
	info, err := inspectChangePath(tx.root, item.Path, item.OldLink)
	if err != nil {
		return err
	}
	if (info != nil) != item.HadOld {
		return errDestinationChanged
	}
	if item.HadOld {
		if err := tx.root.Rename(item.Path, backupPath(index)); err != nil {
			return err
		}
	}
	if item.Stage != "" {
		if err := tx.root.MkdirAll(filepath.Dir(item.Path), 0o755); err != nil {
			return err
		}
		return tx.root.Rename(item.Stage, item.Path)
	}
	return nil
}

func backupPath(index int) string {
	return filepath.Join(pendingDirectory, fmt.Sprintf("old-%d", index))
}

func recoverTransaction(root *os.Root) error {
	if err := root.RemoveAll(finishedDirectory); err != nil {
		return err
	}
	var changes []change
	found, err := readJSONFile(root, journalFilename, &changes)
	if err != nil {
		return err
	}
	if !found {
		return root.RemoveAll(pendingDirectory)
	}
	for _, item := range changes {
		validStage := item.Stage == "" || (filepath.Dir(item.Stage) == filepath.FromSlash(pendingDirectory) &&
			strings.HasPrefix(filepath.Base(item.Stage), "new-"))
		path := filepath.ToSlash(item.Path)
		if !validStage || (!validOutputPath(path) && path != stateFilename && path != syncFilename && path != overrideAgents) {
			return errors.New("invalid path in transaction journal")
		}
	}
	for i := len(changes) - 1; i >= 0; i-- {
		if err := restoreChange(root, i, changes[i]); err != nil {
			return fmt.Errorf("recover %q: %w", changes[i].Path, err)
		}
	}
	return finishTransaction(root)
}

func restoreChange(root *os.Root, index int, item change) error {
	path := backupPath(index)
	backup, err := inspectChangePath(root, path, item.OldLink)
	if err != nil {
		return err
	}
	if backup == nil && item.HadOld {
		return nil
	}
	undoInstall := false
	if item.Stage != "" {
		staged, err := inspectChangePath(root, item.Stage, item.NewLink)
		if err != nil {
			return err
		}
		undoInstall = staged == nil
	}
	if !undoInstall && backup == nil {
		return nil
	}
	var installedLink string
	if undoInstall {
		installedLink = item.NewLink
	}
	if _, err := inspectChangePath(root, item.Path, installedLink); err != nil {
		return err
	}
	if undoInstall {
		// Return the item to staging so an interrupted rollback can tell
		// that this installation was already undone.
		if err := root.Rename(item.Path, item.Stage); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if backup != nil {
		return root.Rename(path, item.Path)
	}
	return nil
}

func inspectChangePath(root *os.Root, path, expectedLink string) (os.FileInfo, error) {
	info, err := inspectItemPath(root, path, expectedLink != "")
	if err != nil || info == nil || expectedLink == "" {
		return info, err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return nil, errDestinationChanged
	}
	link, err := root.Readlink(path)
	if err != nil {
		return nil, err
	}
	if link != expectedLink {
		return nil, errDestinationChanged
	}
	return info, nil
}

func finishTransaction(root *os.Root) error {
	// The rename retires the journal before deleting any backups.
	if err := root.Rename(pendingDirectory, finishedDirectory); err != nil {
		return err
	}
	_ = root.RemoveAll(finishedDirectory)
	return nil
}

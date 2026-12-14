package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	pendingDirectory  = stateDirectory + "/pending"
	finishedDirectory = stateDirectory + "/finished"
	journalFilename   = pendingDirectory + "/journal.json"
)

var errDestinationChanged = errors.New("destination changed while applying updates")

type change struct {
	Path      string      `json:"path"`
	Stage     string      `json:"stage,omitempty"`
	HadOld    bool        `json:"had_old"`
	OldLink   string      `json:"old_link,omitempty"`
	NewLink   string      `json:"new_link,omitempty"`
	Scope     digestScope `json:"scope,omitempty"`
	NewDigest string      `json:"new_digest,omitempty"`
	oldDigest string      // Only needed before installing the staged item.
}

func changePaths(changes []change) []string {
	paths := make([]string, 0, len(changes))
	for _, item := range changes {
		paths = append(paths, item.Path)
	}
	return paths
}

type transaction struct {
	root        *os.Root
	dir         string
	changes     []change
	staged      int
	keepStaging bool
}

func newTransaction(root *os.Root) (*transaction, error) {
	return beginTransaction(root, pendingDirectory)
}

func beginTransaction(root *os.Root, dir string) (*transaction, error) {
	if err := root.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	return &transaction{root: root, dir: dir}, nil
}

func (tx *transaction) stagePath() string {
	tx.staged++
	return filepath.Join(tx.dir, fmt.Sprintf("new-%d", tx.staged))
}

func fileChange(path string, previous *fileVersion) change {
	item := change{Path: path, HadOld: previous != nil, Scope: digestWithPermissions}
	if previous != nil {
		item.oldDigest = previous.digest
	}
	return item
}

func (tx *transaction) stageFile(path string, data []byte, mode os.FileMode, previous *fileVersion) error {
	item := fileChange(path, previous)
	if err := tx.writeStage(&item, data, mode, previous != nil && previous.mode == mode); err != nil {
		return err
	}
	tx.changes = append(tx.changes, item)
	return nil
}

func (tx *transaction) writeStage(item *change, data []byte, mode os.FileMode, preserveMode bool) error {
	item.Stage = tx.stagePath()
	if err := tx.root.WriteFile(item.Stage, data, mode); err != nil {
		return err
	}
	info, err := tx.root.Lstat(item.Stage)
	if err != nil {
		return err
	}
	installedMode := info.Mode().Perm()
	if preserveMode && installedMode != mode {
		// Preserve existing permissions even with a more restrictive umask.
		if err := tx.root.Chmod(item.Stage, mode); err != nil {
			return err
		}
		installedMode = mode
	}
	item.NewDigest = fileDigest(data, installedMode)
	return nil
}

func (tx *transaction) stageFileWithExistingMode(path string, data []byte, mode os.FileMode, previous *fileVersion) error {
	if previous != nil {
		mode = previous.mode
	}
	return tx.stageFile(path, data, mode, previous)
}

func (tx *transaction) stageRemoval(path string, previous *fileVersion) {
	tx.changes = append(tx.changes, fileChange(path, previous))
}

func (tx *transaction) discardStaging() {
	if !tx.keepStaging {
		_ = tx.root.RemoveAll(tx.dir)
	}
}

func (tx *transaction) commit() error {
	if len(tx.changes) == 0 {
		return nil
	}
	if err := tx.publishJournal(); err != nil {
		return err
	}
	err := tx.applyChanges()
	if err == nil {
		err = finishTransaction(tx.root)
	}
	if err != nil {
		return errors.Join(err, recoverTransaction(tx.root))
	}
	return nil
}

// A private staging directory has no journal for a later command to recover.
func (tx *transaction) commitWithoutJournal() error {
	err := tx.applyChanges()
	if err == nil {
		return nil
	}
	if restoreErr := tx.rollback(); restoreErr != nil {
		tx.keepStaging = true // Leave the backups available for manual recovery.
		return errors.Join(err, fmt.Errorf("backups retained in %q: %w", tx.dir, restoreErr))
	}
	return err
}

func (tx *transaction) applyChanges() error {
	for i := range tx.changes {
		if err := tx.apply(i); err != nil {
			return fmt.Errorf("apply %q: %w", tx.changes[i].Path, err)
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
	tx.keepStaging = true
	return nil
}

func (tx *transaction) apply(index int) error {
	item := tx.changes[index]
	info, err := inspectChangePath(tx.root, item.Path, item.OldLink)
	if err != nil {
		return err
	}
	if (info != nil) != item.HadOld {
		return errDestinationChanged
	}
	if item.HadOld {
		backup := tx.backupPath(index)
		if err := tx.root.Rename(item.Path, backup); err != nil {
			return err
		}
		// Verify the actual item moved out of the way. A late edit will be
		// restored from this backup when the transaction rolls back.
		if err := item.verify(tx.root, backup, item.OldLink, item.oldDigest); err != nil {
			return err
		}
	}
	if item.Stage != "" {
		if err := tx.root.MkdirAll(filepath.Dir(item.Path), 0o755); err != nil {
			return err
		}
		return installIntoEmptyPath(tx.root, item.Stage, item.Path)
	}
	return nil
}

func (tx *transaction) backupPath(index int) string {
	return filepath.Join(tx.dir, fmt.Sprintf("old-%d", index))
}

func numberedEntry(name, prefix string) bool {
	suffix, ok := strings.CutPrefix(name, prefix)
	return ok && suffix != "" && strings.Trim(suffix, "0123456789") == ""
}

func (item change) validJournalPaths() bool {
	if item.Stage != "" && (filepath.Dir(item.Stage) != filepath.FromSlash(pendingDirectory) ||
		!numberedEntry(filepath.Base(item.Stage), "new-")) {
		return false
	}
	path := filepath.ToSlash(item.Path)
	return validOutputPath(path) || path == stateFilename || path == syncFilename || path == overrideAgents || path == folderAgents
}

// A project may accidentally use a transaction directory as a role name.
// Never remove its instructions during recovery, including on unload or sync.
func checkTransactionDirectory(root *os.Root, dir string) error {
	if exists, err := directoryExists(root, dir); err != nil || !exists {
		return err
	}
	entries, err := fs.ReadDir(root.FS(), dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		switch name {
		case "journal.json", "journal.tmp", "merge":
			continue
		}
		if numberedEntry(name, "old-") || numberedEntry(name, "new-") {
			continue
		}
		return fmt.Errorf("%q is reserved for transactions, move %q before retrying", dir, filepath.Join(dir, name))
	}
	return nil
}

func recoverTransaction(root *os.Root) error {
	for _, dir := range []string{finishedDirectory, pendingDirectory} {
		if err := checkTransactionDirectory(root, dir); err != nil {
			return err
		}
	}
	if err := root.RemoveAll(finishedDirectory); err != nil {
		return err
	}
	var changes []change
	journal, err := readJSONFile(root, journalFilename, &changes)
	if err != nil {
		return err
	}
	if journal == nil {
		return root.RemoveAll(pendingDirectory)
	}
	for _, item := range changes {
		if !item.validJournalPaths() {
			return errors.New("invalid path in transaction journal")
		}
	}
	tx := transaction{root: root, dir: pendingDirectory, changes: changes}
	if err := tx.rollback(); err != nil {
		return err
	}
	return finishTransaction(root)
}

func (tx *transaction) rollback() error {
	for i := len(tx.changes) - 1; i >= 0; i-- {
		if err := tx.restore(i); err != nil {
			return fmt.Errorf("recover %q: %w", tx.changes[i].Path, err)
		}
	}
	return nil
}

func (tx *transaction) restore(index int) error {
	root, item := tx.root, tx.changes[index]
	path := tx.backupPath(index)
	backup, err := inspectChangePath(root, path, item.OldLink)
	if err != nil {
		return err
	}
	if backup == nil && item.HadOld {
		return nil
	}
	current, err := inspectItemPath(root, item.Path, true)
	if err != nil {
		return err
	}
	// A previous rollback may have linked the backup before being interrupted.
	if backup != nil && os.SameFile(backup, current) {
		return nil
	}
	if item.Stage != "" {
		if err := item.undoInstall(root, current); err != nil {
			return err
		}
	}
	if backup != nil {
		return installIntoEmptyPath(root, path, item.Path)
	}
	return nil
}

func (item change) undoInstall(root *os.Root, current os.FileInfo) error {
	staged, err := inspectChangePath(root, item.Stage, item.NewLink)
	if err != nil {
		return err
	}
	if staged != nil {
		if !os.SameFile(staged, current) {
			// Never installed, or already returned to staging during rollback.
			return item.verifyStaged(root)
		}
		// Installation was interrupted between linking and unlinking.
		if err := root.Remove(item.Stage); err != nil {
			return err
		}
	}
	if current == nil {
		return nil
	}
	if item.NewDigest == "" && item.NewLink == "" {
		return errors.New("no digest in the recovery journal, move the file aside before retrying")
	}
	// Check the exact item moved, including edits made during recovery.
	if err := root.Rename(item.Path, item.Stage); err != nil {
		return err
	}
	if err := item.verifyStaged(root); err != nil {
		return errors.Join(fmt.Errorf("%w, move the edited item aside before retrying", err),
			installIntoEmptyPath(root, item.Stage, item.Path))
	}
	return nil
}

func installIntoEmptyPath(root *os.Root, source, destination string) error {
	info, err := inspectPath(root, destination)
	if err != nil {
		return err
	}
	if info != nil {
		return errDestinationChanged
	}
	src, err := root.Lstat(source)
	if err != nil {
		return err
	}
	// Link fails atomically if another writer just created the destination.
	// Directories and Windows directory symlinks require rename.
	if !src.IsDir() && (runtime.GOOS != "windows" || src.Mode().IsRegular()) {
		err := root.Link(source, destination)
		switch {
		case err == nil:
			return root.Remove(source)
		case errors.Is(err, os.ErrExist):
			return errDestinationChanged
		case !errors.Is(err, errors.ErrUnsupported):
			return err
		}
	}
	return root.Rename(source, destination)
}

func (item change) verifyStaged(root *os.Root) error {
	return item.verify(root, item.Stage, item.NewLink, item.NewDigest)
}

func (item change) verify(root *os.Root, path, link, expected string) error {
	if link != "" {
		_, err := inspectChangePath(root, path, link)
		return err
	}
	if expected == "" {
		return nil
	}
	digest, err := itemDigest(filepath.Join(root.Name(), path), item.Scope)
	if err != nil {
		return err
	}
	if digest != expected {
		return errDestinationChanged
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

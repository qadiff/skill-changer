package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gofrs/flock"
)

// All writers use the same lock and recover interrupted changes before reading
// their manifests. Read-only commands leave the destination untouched.
func lockState(root *os.Root, readOnly bool) (func(), error) {
	unlock, err := acquireStateLock(root, readOnly)
	if err != nil {
		return nil, err
	}
	prepare := recoverTransaction
	if readOnly {
		prepare = checkPendingTransaction
	}
	if err := prepare(root); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

func acquireStateLock(root *os.Root, readOnly bool) (func(), error) {
	info, err := inspectPath(root, lockFilename)
	if err != nil {
		return nil, err
	}
	if info != nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("expected a regular file at %q", lockFilename)
	}

	path := filepath.Join(root.Name(), lockFilename)
	var lock *flock.Flock
	if readOnly {
		if info == nil {
			return func() {}, nil
		}
		lock = flock.New(path, flock.SetFlag(os.O_RDONLY))
		err = lock.RLock()
	} else {
		if err := root.MkdirAll(stateDirectory, 0o700); err != nil {
			return nil, err
		}
		lock = flock.New(path)
		err = lock.Lock()
	}
	if err != nil {
		return nil, fmt.Errorf("lock destination: %w", err)
	}
	return func() { _ = lock.Close() }, nil
}

func checkPendingTransaction(root *os.Root) error {
	info, err := inspectPath(root, journalFilename)
	if err == nil && info != nil {
		return errors.New("an operation was interrupted; run load or sync to recover the previous state")
	}
	return err
}

func readJSONFile(root *os.Root, path string, value any) (bool, error) {
	data, info, err := readWorktreeFile(root, path)
	if err != nil || info == nil {
		return info != nil, err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return true, fmt.Errorf("read %s: %w", path, err)
	}
	return true, nil
}

func validateManagedItems(target string, items map[string]string) error {
	names := make(map[string]struct{}, len(items))
	for name := range items {
		key := strings.ToLower(name)
		_, duplicate := names[key]
		if duplicate || name == "." || !filepath.IsLocal(name) || name != filepath.Base(name) ||
			!validOutputPath(filepath.Join(target, name)) {
			return fmt.Errorf("invalid managed skill path %q", name)
		}
		names[key] = struct{}{}
	}
	return nil
}

func marshalJSONFile(value any) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func (tx *transaction) stageState(path string, state any) error {
	data, err := marshalJSONFile(state)
	if err != nil {
		return err
	}
	previous, info, err := readWorktreeFile(tx.root, path)
	if err != nil {
		return err
	}
	if info != nil && bytes.Equal(data, previous) {
		return nil
	}
	return tx.stageFile(path, data, 0o600, info != nil)
}

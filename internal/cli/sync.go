package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const syncFilename = stateDirectory + "/sync.json"
const syncUsage = "skill-changer sync --source <directory> --target <directory> [--dry-run]"

type syncState struct {
	Version int               `json:"version"`
	Skills  map[string]string `json:"skills"`
}

func syncCommand(cwd string, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("sync", flag.ContinueOnError)
	flags.SetOutput(stderr)
	sourcePath := flags.String("source", "", "directory containing the library")
	targetPath := flags.String("target", "", "destination directory")
	preview := flags.Bool("dry-run", false, "preview changes")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *sourcePath == "" || *targetPath == "" || flags.NArg() != 0 {
		return errors.New("usage: " + syncUsage)
	}
	source, err := resolveInput(cwd, *sourcePath)
	if err != nil {
		return fmt.Errorf("source: %w", err)
	}
	target, exists, err := syncTarget(cwd, *targetPath)
	if err != nil {
		return fmt.Errorf("target: %w", err)
	}
	if pathsOverlap(source, target) {
		return errors.New("source and target overlap")
	}
	items, err := libraryItems(source)
	if err != nil {
		return err
	}
	return syncLibrary(items, target, exists, *preview, stdout)
}

func libraryItems(source string) (map[string]string, error) {
	entries, err := os.ReadDir(source)
	if err != nil {
		return nil, fmt.Errorf("read source: %w", err)
	}
	items := make(map[string]string, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if isMetadataName(name) {
			continue
		}
		items[name] = filepath.Join(source, name)
	}
	return items, validateManagedItems(".", items)
}

// Resolve existing parent directories before comparing the paths, including
// for a new destination underneath a symbolic link.
func syncTarget(cwd, path string) (string, bool, error) {
	target := filepath.Clean(pathFrom(cwd, path))
	parent := target
	info, err := os.Lstat(parent)
	for errors.Is(err, os.ErrNotExist) && parent != filepath.Dir(parent) {
		parent = filepath.Dir(parent)
		info, err = os.Lstat(parent)
	}
	if err != nil {
		return "", false, err
	}
	exists := parent == target
	if exists && !info.IsDir() {
		return "", false, fmt.Errorf("expected a directory at %q", target)
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", false, err
	}
	info, err = os.Stat(resolved)
	if err != nil {
		return "", false, err
	}
	if !info.IsDir() {
		return "", false, fmt.Errorf("expected a directory at %q", resolved)
	}
	relative, err := filepath.Rel(parent, target)
	if err != nil {
		return "", false, err
	}
	target = filepath.Join(resolved, relative)
	if hasMetadataComponent(target) {
		return "", false, fmt.Errorf("cannot sync into a metadata directory: %q", target)
	}
	return target, exists, nil
}

// readSyncState returns the managed items, or nil when the sync manifest is absent.
func readSyncState(root *os.Root) (map[string]string, error) {
	var state syncState
	found, err := readJSONFile(root, syncFilename, &state)
	if err != nil || !found {
		return nil, err
	}
	if state.Version != 1 {
		return nil, errors.New("invalid sync state")
	}
	return state.Skills, validateManagedItems(".", state.Skills)
}

func syncLibrary(items map[string]string, target string, exists, preview bool, stdout io.Writer) error {
	if !preview && !exists {
		if err := os.MkdirAll(target, 0o755); err != nil {
			return err
		}
		exists = true
	}
	var root *os.Root
	var previous map[string]string
	if exists {
		var err error
		root, err = os.OpenRoot(target)
		if err != nil {
			return err
		}
		defer root.Close()
		if !preview {
			if err := checkInitialSync(root, items); err != nil {
				return err
			}
		}
		unlock, err := lockState(root, preview)
		if err != nil {
			return err
		}
		defer unlock()
		previous, err = readSyncState(root)
		if err != nil {
			return err
		}
	}

	var tx *transaction
	if !preview {
		var err error
		tx, err = newTransaction(root)
		if err != nil {
			return err
		}
		defer tx.discardStaging()
	}
	// Use a portable digest so the manifest survives checkout on another OS.
	copies := itemPlanner{root: root, rootPath: target, scope: digestContents, tx: tx}
	installedByTarget, actions, err := copies.prepare(map[string]map[string]string{".": previous}, []string{"."}, items)
	if err != nil {
		return err
	}
	installed := installedByTarget["."]
	summary := "Would sync"
	if tx != nil {
		if err := tx.stageState(syncFilename, syncState{Version: 1, Skills: installed}); err != nil {
			return err
		}
		if err := tx.commit(); err != nil {
			return err
		}
		summary = "Synced"
	}
	for _, action := range actions {
		fmt.Fprintf(stdout, "%s %s\n", action.verb, action.path)
	}
	_, err = fmt.Fprintf(stdout, "%s %d managed items in %s\n", summary, len(installed), target)
	return err
}

func checkInitialSync(root *os.Root, items map[string]string) error {
	info, err := inspectPath(root, stateDirectory)
	if err != nil || info != nil {
		return err
	}
	for name := range items {
		info, err := inspectPath(root, name)
		if err != nil {
			return err
		}
		if info != nil {
			// Another sync may have installed this item since our first
			// check. The locked planning pass will read its manifest.
			state, err := inspectPath(root, stateDirectory)
			if err != nil || state != nil {
				return err
			}
			return fmt.Errorf("skill destination is already in use: %q", name)
		}
	}
	return nil
}

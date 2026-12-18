package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const syncFilename = stateDirectory + "/sync.json"
const syncUsage = "skill-changer sync --source <directory> --target <directory> [--dry-run]"

type syncState struct {
	file    *fileVersion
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

func libraryItems(source string) (itemSources, error) {
	entries, err := os.ReadDir(source)
	if err != nil {
		return nil, fmt.Errorf("read source: %w", err)
	}
	items := make(itemSources, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if isMetadataName(name) {
			continue
		}
		items[name] = itemSource{source: filepath.Join(source, name), mode: skillModeCopy}
	}
	return items, validateManagedItems(".", items)
}

func syncTarget(cwd, path string) (string, bool, error) {
	target, exists, err := resolveDirectory(filepath.Clean(pathFrom(cwd, path)), false)
	if err != nil {
		return "", false, err
	}
	if hasMetadataComponent(target) {
		return "", false, fmt.Errorf("cannot sync into a metadata directory: %q", target)
	}
	return target, exists, nil
}

func readSyncState(root *os.Root) (syncState, error) {
	var state syncState
	file, err := readJSONFile(root, syncFilename, &state)
	if err != nil || file == nil {
		return syncState{}, err
	}
	if state.Version != 1 {
		return syncState{}, errors.New("invalid sync state")
	}
	state.file = file
	return state, validateManagedItems(".", state.Skills)
}

func syncLibrary(items itemSources, target string, exists, preview bool, stdout io.Writer) error {
	// Use a portable digest so the manifest survives checkout on another OS.
	planner := itemPlanner{rootPath: target, scope: digestContents}
	if !exists {
		if preview {
			return planner.sync(syncState{}, items, stdout)
		}
		if err := os.MkdirAll(target, 0o755); err != nil {
			return err
		}
	}

	root, err := os.OpenRoot(target)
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
	previous, err := readSyncState(root)
	if err != nil {
		return err
	}

	planner.root = root
	if !preview {
		planner.tx, err = newTransaction(root)
		if err != nil {
			return err
		}
		defer planner.tx.discardStaging()
	}
	return planner.sync(previous, items, stdout)
}

func (p itemPlanner) sync(previous syncState, items itemSources, stdout io.Writer) error {
	installed, actions, err := p.prepareSync(previous.Skills, items)
	if err != nil {
		return err
	}
	summary := "Would sync"
	if tx := p.tx; tx != nil {
		if err := tx.stageState(syncFilename, syncState{Version: 1, Skills: installed}, previous.file); err != nil {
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
	_, err = fmt.Fprintf(stdout, "%s %d managed items in %s\n", summary, len(installed), p.rootPath)
	return err
}

func (p itemPlanner) prepareSync(previous map[string]string, items itemSources) (map[string]string, []itemAction, error) {
	installed, actions, err := p.prepare(targetSkills{".": previous}, []string{"."}, items)
	return installed["."], actions, err
}

// Copy unchanged text from the target when updating a directory. A changed
// standalone file already differs by its portable digest.
func keepSyncTextBytes(root *os.Root, item string) copyContents {
	var source, target bytes.Buffer
	return func(relative string, input io.Reader) (io.Reader, error) {
		if relative == "." {
			return input, nil
		}
		path := filepath.Join(item, relative)
		info, err := root.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return input, nil
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return input, nil
		}
		complete, err := readSyncContents(&source, input)
		if err != nil {
			return nil, err
		}
		if !complete {
			return io.MultiReader(&source, input), nil
		}
		lf := syncLFContents(source.Bytes())
		if lf == nil {
			return &source, nil
		}
		previous, err := root.Open(path)
		if err != nil {
			return nil, err
		}
		defer previous.Close()
		complete, err = readSyncContents(&target, previous)
		if err != nil {
			return nil, err
		}
		if complete && bytes.Equal(lf, syncLFContents(target.Bytes())) {
			return &target, nil
		}
		return &source, nil
	}
}

func checkInitialSync(root *os.Root, items itemSources) error {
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

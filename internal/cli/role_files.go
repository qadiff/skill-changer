package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const roleInstructions = "instructions.md"

// These entries belong to the worktree lock, manifests and transaction journal.
var runtimePaths = []string{stateFilename, lockFilename, syncFilename, pendingDirectory, finishedDirectory}

func validRoleDirectory(name string) bool {
	if !filepath.IsLocal(name) || name == "." || strings.ContainsAny(name, `/\`) || isMetadataName(name) {
		return false
	}
	for _, path := range runtimePaths {
		if strings.EqualFold(strings.TrimRight(name, " ."), filepath.Base(path)) {
			return false
		}
	}
	return true
}

// Only declared roles can supply files. A role name that isn't a single
// directory name can still use explicit paths in the configuration.
func (cfg *config) discoverRoleFiles(root *os.Root) error {
	info, err := inspectPath(root, stateDirectory)
	if err != nil || info == nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("expected a directory at %q", stateDirectory)
	}
	for _, name := range sortedKeys(cfg.Roles) {
		if !validRoleDirectory(name) {
			continue
		}
		r := cfg.Roles[name]
		dir := filepath.Join(stateDirectory, name)
		r.Agents, err = discoverInstruction(root, dir, folderAgents, r.Agents)
		if err != nil {
			return err
		}
		r.Claude, err = discoverInstruction(root, dir, claudeFilename, r.Claude)
		if err != nil {
			return err
		}
		if r.Instructions == "" {
			r.Instructions, err = roleFilePath(root, dir, roleInstructions)
			if err != nil {
				return err
			}
		}
		cfg.Roles[name] = r
	}
	return nil
}

func discoverInstruction(root *os.Root, dir, name string, file *instructionFile) (*instructionFile, error) {
	if file != nil && file.Source != "" {
		return file, nil
	}
	source, err := roleFilePath(root, dir, name)
	if err != nil || source == "" {
		return file, err
	}
	if file == nil {
		file = &instructionFile{}
	}
	file.Source = source
	return file, nil
}

func roleFilePath(root *os.Root, dir, name string) (string, error) {
	path := filepath.Join(dir, name)
	info, err := inspectPath(root, path)
	if err != nil || info == nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("expected a regular instruction file: %q", path)
	}
	return filepath.ToSlash(path), nil
}

func isRolePath(path string) bool {
	return strings.HasPrefix(filepath.ToSlash(path), stateDirectory+"/")
}

// Only role files may be read inside the otherwise reserved state directory.
func (m *instructionMerge) roleSource(path string) (instructionSource, error) {
	relative := strings.TrimPrefix(filepath.ToSlash(path), stateDirectory+"/")
	role, file, ok := strings.Cut(relative, "/")
	if !ok || !validRoleDirectory(role) || !filepath.IsLocal(file) || hasMetadataComponent(file) {
		return instructionSource{}, fmt.Errorf("role path must stay within %s/<role>: %q", stateDirectory, path)
	}
	local := filepath.Join(stateDirectory, role, file)
	info, err := inspectPath(m.root, local)
	if err != nil {
		return instructionSource{}, err
	}
	if info == nil {
		return instructionSource{}, fmt.Errorf("%s: %w", local, os.ErrNotExist)
	}
	absolute := filepath.Join(m.root.Name(), local)
	text, err := m.readInstructionMarkdown(absolute, info)
	return instructionSource{path: absolute, text: text}, err
}

func (cfg config) needsLibrary(names []string) bool {
	if len(cfg.Settings) > 0 {
		return true
	}
	files := cfg.Instructions
	for _, name := range names {
		r := cfg.Roles[name]
		if len(r.skills) > 0 {
			return true
		}
		files = r.withDefaults(files)
	}
	return (files.Agents != nil && !isRolePath(files.Agents.Source)) ||
		(files.Claude != nil && !isRolePath(files.Claude.Source))
}

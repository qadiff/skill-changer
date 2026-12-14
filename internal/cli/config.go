package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const (
	configFilename = "skill-changer.toml"
	stateDirectory = ".skill-changer"
	stateFilename  = stateDirectory + "/state.json"
	lockFilename   = stateDirectory + "/load.lock"
	folderAgents   = "AGENTS.md"
	overrideAgents = "AGENTS.override.md"
	skillModeLink  = "link"
	skillModeCopy  = "copy"
)

type config struct {
	Source       string            `toml:"source"`
	Target       *string           `toml:"target,omitempty"`
	Targets      []string          `toml:"targets,omitempty"`
	LegacyMode   *string           `toml:"skill_mode,omitempty"`
	Defaults     defaults          `toml:"defaults"`
	Instructions instructionConfig `toml:"instructions,omitzero"`
	AgentsBase   string            `toml:"agents_base,omitempty"`
	Claude       bool              `toml:"claude,omitempty"`
	Roles        map[string]role   `toml:"roles,omitempty"`
	Settings     map[string]string `toml:"settings,omitempty"`
}

type role struct {
	instructionConfig
	Entries      []any `toml:"skills"`
	skills       []skillSpec
	Instructions string `toml:"instructions,omitempty"`
}

func decodeConfig(root *os.Root) (config, error) {
	file, err := root.Open(configFilename)
	if err != nil {
		return config{}, err
	}
	defer file.Close()

	cfg := config{Defaults: defaults{Mode: skillModeLink}}
	if err := toml.NewDecoder(file).DisallowUnknownFields().Decode(&cfg); err != nil {
		return config{}, fmt.Errorf("%s: %w", configFilename, err)
	}
	switch {
	case cfg.Target != nil && cfg.Targets != nil:
		return config{}, fmt.Errorf("%s: set either target or targets, not both", configFilename)
	case cfg.Targets != nil:
		if len(cfg.Targets) == 0 {
			return config{}, fmt.Errorf("%s: targets must not be empty", configFilename)
		}
	case cfg.Target != nil:
		cfg.Targets = []string{*cfg.Target}
	default:
		cfg.Targets = []string{".skill"}
	}
	if err := cfg.discoverRoleFiles(root); err != nil {
		return config{}, err
	}
	if err := cfg.resolveModes(); err != nil {
		return config{}, fmt.Errorf("%s: %w", configFilename, err)
	}
	return cfg, nil
}

func readConfig(root *os.Root, requested []string) (config, error) {
	cfg, err := decodeConfig(root)
	if err != nil {
		return config{}, err
	}
	for i, raw := range cfg.Targets {
		target := filepath.Clean(filepath.FromSlash(raw))
		if !validOutputPath(target) {
			return config{}, fmt.Errorf("target must be a directory inside the worktree: %q", target)
		}
		cfg.Targets[i] = target
	}
	if a, b, overlap := overlappingTargetPair(root.Name(), cfg.Targets); overlap {
		return config{}, fmt.Errorf("targets %q and %q overlap", a, b)
	}
	// An instruction-only project can start with just .skill-changer, before sync.
	if !cfg.needsLibrary(requested) {
		return cfg, nil
	}
	if cfg.Source == "" {
		return config{}, errors.New("source is required in skill-changer.toml")
	}
	source, err := resolveInput(root.Name(), cfg.Source)
	if err != nil {
		return config{}, fmt.Errorf("source: %w", err)
	}
	info, err := os.Stat(source)
	if err != nil {
		return config{}, err
	}
	if !info.IsDir() {
		return config{}, fmt.Errorf("source is not a directory: %q", source)
	}
	if err := validateSourceLocation(root.Name(), source, cfg.Targets); err != nil {
		return config{}, err
	}
	cfg.Source = source
	return cfg, nil
}

// Resolve the existing ancestor before checking for overlap. Both init and
// sync accept directories that have not been created yet.
func resolveDirectory(target string, allowLeafLink bool) (string, bool, error) {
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
	if exists && !allowLeafLink && !info.IsDir() {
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
	return filepath.Join(resolved, relative), exists, nil
}

func validateSourceLocation(root, source string, targets []string) error {
	for _, dir := range slices.Concat(targets, []string{stateDirectory}) {
		if pathContains(filepath.Join(root, dir), source) {
			return errors.New("source must be outside the target and state directories")
		}
	}
	return nil
}

func resolveInput(root, path string) (string, error) {
	return filepath.EvalSymlinks(pathFrom(root, path))
}

func pathFrom(root, path string) string {
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) {
		return filepath.Join(root, path)
	}
	return path
}

func validOutputPath(path string) bool {
	path = filepath.Clean(path)
	if !filepath.IsLocal(path) || path == "." || hasMetadataComponent(path) {
		return false
	}
	first, _, _ := strings.Cut(filepath.ToSlash(path), "/")
	for _, reserved := range []string{configFilename, folderAgents, overrideAgents} {
		if strings.EqualFold(first, reserved) {
			return false
		}
	}
	return true
}

func hasMetadataComponent(path string) bool {
	for part := range strings.SplitSeq(filepath.ToSlash(path), "/") {
		if isMetadataName(part) {
			return true
		}
	}
	return false
}

func isMetadataName(name string) bool {
	return strings.EqualFold(name, ".git") || strings.EqualFold(name, stateDirectory)
}

func pathsOverlap(a, b string) bool {
	return pathContains(a, b) || pathContains(b, a)
}

func overlappingTargetPair(root string, targets []string) (string, string, bool) {
	for i, a := range targets {
		absA := pathFrom(root, a)
		for _, b := range targets[i+1:] {
			if pathsOverlap(absA, pathFrom(root, b)) {
				return a, b, true
			}
		}
	}
	return "", "", false
}

func overlapsAnyPath(root, path string, others []string) bool {
	for _, other := range others {
		if other != "" && pathsOverlap(path, pathFrom(root, other)) {
			return true
		}
	}
	return false
}

func pathContains(parent, child string) bool {
	rel, err := filepath.Rel(strings.ToLower(parent), strings.ToLower(child))
	return err == nil && filepath.IsLocal(rel)
}

func libraryPath(library, name string) (string, error) {
	path := filepath.FromSlash(name)
	if !filepath.IsLocal(path) || filepath.Clean(path) == "." {
		return "", fmt.Errorf("invalid library path %q", name)
	}
	source, err := resolveInput(library, path)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(library, source)
	if err != nil || !filepath.IsLocal(relative) {
		return "", fmt.Errorf("skill path must stay within source: %q", name)
	}
	return source, nil
}

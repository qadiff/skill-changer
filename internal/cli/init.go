package cli

import (
	"bytes"
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
)

const initUsage = "skill-changer init [--agent codex|claude|both] [--source <directory>] [--mode link|copy] [--gitignore] [--force]"
const gitignoreFilename = ".gitignore"

func initCommand(cwd string, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("init", flag.ContinueOnError)
	agent := flags.String("agent", "codex", "target agent: codex, claude, or both")
	source := flags.String("source", "", "skill library directory")
	mode := flags.String("mode", skillModeLink, "default placement mode: link or copy")
	updateIgnore := flags.Bool("gitignore", false, "append generated paths to .gitignore")
	force := flags.Bool("force", false, "overwrite existing skill-changer.toml")
	if ok, err := parseCommandFlags(flags, args, stdout, initUsage); !ok {
		return err
	}

	cfg, err := initConfig(*agent, *source, *mode)
	if err != nil {
		return err
	}
	path := cwd
	if gitRoot, err := gitRevParsePath(cwd, "--show-toplevel"); err == nil {
		path = gitRoot
	}
	root, err := openResolvedRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()

	_, info, err := readWorktreeFile(root, configFilename)
	if err != nil {
		return err
	}
	if info != nil && !*force {
		return fmt.Errorf("%s already exists (use --force to overwrite)", configFilename)
	}

	starter, err := cfg.initialConfig(root)
	if err != nil {
		return err
	}
	entries := initGitignoreEntries(cfg.Targets, cfg.Claude)
	var gitignore gitignoreUpdate
	if *updateIgnore {
		gitignore, err = prepareGitignoreUpdate(root, entries)
		if err != nil {
			return err
		}
	}

	if err := writeInitFiles(root, starter, info, gitignore); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Created %s in %s\n", configFilename, root.Name())
	if gitignore.added > 0 {
		fmt.Fprintf(stdout, "Updated .gitignore (%d entries added)\n", gitignore.added)
	} else if !*updateIgnore {
		fmt.Fprintln(stdout, "To ignore generated paths, add any missing entries below to .gitignore.")
		fmt.Fprintln(stdout, strings.Join(entries, "\n"))
	}
	return nil
}

func initConfig(agent, source, mode string) (config, error) {
	const codexSkills, claudeSkills = ".agents/skills", ".claude/skills"
	cfg := config{Source: source, Defaults: defaults{Mode: mode}}
	switch agent {
	case "codex":
		cfg.Targets = []string{codexSkills}
	case "claude":
		cfg.Targets = []string{claudeSkills}
	case "both":
		cfg.Targets = []string{codexSkills, claudeSkills}
	default:
		return config{}, fmt.Errorf("agent must be codex, claude, or both, got %q", agent)
	}
	cfg.Claude = agent != "codex"
	return cfg, checkMode("mode", mode)
}

type starterConfig struct {
	content []byte
	roles   []string
}

func (cfg config) initialConfig(root *os.Root) (starterConfig, error) {
	if cfg.Source == "" {
		cfg.Source = detectSourceDirectory(root)
	}
	if !utf8.ValidString(cfg.Source) {
		return starterConfig{}, fmt.Errorf("source path must be UTF-8: %q", cfg.Source)
	}
	// The ignore paths cover the source entry even if it links elsewhere.
	sourcePath := pathFrom(root.Name(), cfg.Source)
	if err := validateSourceLocation(root.Name(), sourcePath, cfg.Targets); err != nil {
		return starterConfig{}, err
	}
	sourceDir, _, err := resolveDirectory(sourcePath, true)
	if err != nil {
		return starterConfig{}, fmt.Errorf("source: %w", err)
	}
	if err := validateSourceLocation(root.Name(), sourceDir, cfg.Targets); err != nil {
		return starterConfig{}, err
	}
	return renderInitConfig(cfg, discoverSkills(sourceDir))
}

// Stage init outside the directory it may need to create.
func writeInitFiles(root *os.Root, starter starterConfig, previous *fileVersion, gitignore gitignoreUpdate) error {
	tx, err := beginTransaction(root, ".skill-changer-init-"+rand.Text())
	if err != nil {
		return err
	}
	defer tx.discardStaging()
	if gitignore.added > 0 {
		if err := tx.stageInitFile(gitignoreFilename, gitignore.content, gitignore.previous); err != nil {
			return err
		}
	}
	if err := tx.stageInitDir(stateDirectory, 0o700); err != nil {
		return err
	}
	for _, name := range starter.roles {
		if err := tx.stageInitDir(filepath.Join(stateDirectory, name), 0o755); err != nil {
			return err
		}
	}
	if err := tx.stageInitFile(configFilename, starter.content, previous); err != nil {
		return err
	}
	return tx.commitWithoutJournal()
}

// Preserve existing directories and their contents, even with init --force.
func (tx *transaction) stageInitDir(path string, mode os.FileMode) error {
	if exists, err := directoryExists(tx.root, path); err != nil || exists {
		return err
	}
	stage := tx.stagePath()
	if err := tx.root.Mkdir(stage, mode); err != nil {
		return err
	}
	digest, err := itemDigest(filepath.Join(tx.root.Name(), stage), digestWithPermissions)
	if err != nil {
		return err
	}
	tx.changes = append(tx.changes, change{Path: path, Stage: stage, Scope: digestWithPermissions, NewDigest: digest})
	return nil
}

func (tx *transaction) stageInitFile(path string, data []byte, previous *fileVersion) error {
	if previous != nil {
		// A rename alone can replace a read-only file.
		if previous.mode&0o222 == 0 {
			return &os.PathError{Op: "open", Path: path, Err: os.ErrPermission}
		}
		file, err := tx.root.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
	}
	return tx.stageFileWithExistingMode(path, data, 0o644, previous)
}

func detectSourceDirectory(root *os.Root) string {
	for _, candidate := range []string{"skill-library", "library"} {
		info, err := inspectPath(root, candidate)
		if err == nil && info != nil && info.IsDir() {
			return candidate
		}
	}
	return "library"
}

func discoverSkills(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var skills []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		if info, err := os.Lstat(filepath.Join(dir, name, "SKILL.md")); err == nil && info.Mode().IsRegular() {
			skills = append(skills, name)
		}
	}
	return skills
}

func renderInitConfig(cfg config, discovered []string) (starterConfig, error) {
	for _, skill := range discovered {
		if !utf8.ValidString(skill) {
			return starterConfig{}, fmt.Errorf("skill directory name must be UTF-8: %q", skill)
		}
	}
	if len(cfg.Targets) == 1 {
		cfg.Target = &cfg.Targets[0]
		cfg.Targets = nil
	}
	var b bytes.Buffer
	encoder := toml.NewEncoder(&b)
	if err := encoder.Encode(cfg); err != nil {
		return starterConfig{}, err
	}
	fmt.Fprintf(&b, "\n# Optional files per role: %s/<role>/AGENTS.md, CLAUDE.md, instructions.md\n", stateDirectory)
	roles := []string{"review", "implement"}
	if len(discovered) > 0 {
		roles = []string{"default"}
	}
	for _, name := range roles {
		fmt.Fprintf(&b, "\n[roles.%s]\n", name)
		if err := encoder.SetArraysMultiline(true).Encode(map[string][]string{"skills": discovered}); err != nil {
			return starterConfig{}, err
		}
	}
	return starterConfig{content: b.Bytes(), roles: roles}, nil
}

func initGitignoreEntries(targets []string, claude bool) []string {
	entries := make([]string, 0, len(targets)+len(runtimePaths)+3)
	for _, target := range targets {
		entries = append(entries, "/"+strings.TrimSuffix(filepath.ToSlash(target), "/")+"/")
	}
	// Reopen the directory ignored by older versions, then hide only runtime data.
	entries = append(entries, "!/"+stateDirectory+"/")
	for _, path := range runtimePaths {
		entries = append(entries, "/"+path)
	}
	entries = append(entries, "/"+overrideAgents)
	if claude {
		entries = append(entries, "/"+claudeFilename)
	}
	return entries
}

type gitignoreUpdate struct {
	content  []byte
	previous *fileVersion
	added    int
}

func prepareGitignoreUpdate(root *os.Root, desired []string) (gitignoreUpdate, error) {
	data, info, err := readWorktreeFile(root, gitignoreFilename)
	if err != nil {
		return gitignoreUpdate{}, err
	}
	body := string(data)
	existing := make(map[string]struct{})
	for line := range strings.SplitSeq(body, "\n") {
		existing[strings.TrimRight(line, "\r")] = struct{}{}
	}
	var missing []string
	for _, entry := range desired {
		if _, ok := existing[entry]; !ok {
			missing = append(missing, entry)
		}
	}
	if len(missing) == 0 {
		return gitignoreUpdate{}, nil
	}
	newline := lineEndingForAppend(body)
	if body != "" && !strings.HasSuffix(body, "\n") {
		data = append(data, newline...)
	}
	for _, entry := range missing {
		data = append(data, entry...)
		data = append(data, newline...)
	}
	return gitignoreUpdate{content: data, previous: info, added: len(missing)}, nil
}

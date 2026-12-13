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
	mode := flags.String("mode", skillModeLink, "skill placement mode: link or copy")
	updateIgnore := flags.Bool("gitignore", false, "append generated paths to .gitignore")
	force := flags.Bool("force", false, "overwrite existing skill-changer.toml")
	if ok, err := parseCommandFlags(flags, args, stdout, initUsage); !ok {
		return err
	}

	cfg := config{Source: *source, SkillMode: *mode}
	switch *agent {
	case "codex":
		cfg.Targets = []string{".agents/skills"}
	case "claude":
		cfg.Targets = []string{".claude/skills"}
		cfg.Claude = true
	case "both":
		cfg.Targets = []string{".agents/skills", ".claude/skills"}
		cfg.Claude = true
	default:
		return fmt.Errorf("agent must be codex, claude, or both, got %q", *agent)
	}
	if cfg.SkillMode != skillModeLink && cfg.SkillMode != skillModeCopy {
		return fmt.Errorf("mode must be %q or %q, got %q", skillModeLink, skillModeCopy, cfg.SkillMode)
	}

	rootPath := cwd
	if gitRoot, err := gitRevParsePath(cwd, "--show-toplevel"); err == nil {
		rootPath = gitRoot
	}
	rootPath, err := filepath.EvalSymlinks(rootPath)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(rootPath)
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

	if cfg.Source == "" {
		cfg.Source = detectSourceDirectory(root)
	}
	if !utf8.ValidString(cfg.Source) {
		return fmt.Errorf("source path must be UTF-8: %q", cfg.Source)
	}
	// The ignore paths cover the source entry even if it links elsewhere.
	sourcePath := pathFrom(rootPath, cfg.Source)
	if err := validateSourceLocation(rootPath, sourcePath, cfg.Targets); err != nil {
		return err
	}
	sourceDir, _, err := resolveDirectory(sourcePath, true)
	if err != nil {
		return fmt.Errorf("source: %w", err)
	}
	if err := validateSourceLocation(rootPath, sourceDir, cfg.Targets); err != nil {
		return err
	}
	content, err := renderInitConfig(cfg, discoverSkills(sourceDir))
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

	if err := writeInitFiles(root, content, info, gitignore); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Created %s in %s\n", configFilename, rootPath)
	if gitignore.added > 0 {
		fmt.Fprintf(stdout, "Updated .gitignore (%d entries added)\n", gitignore.added)
	} else if !*updateIgnore {
		fmt.Fprintln(stdout, "To ignore generated paths, add any missing entries below to .gitignore.")
		fmt.Fprintln(stdout, strings.Join(entries, "\n"))
	}
	return nil
}

// Init has no state directory yet. Reuse the update and rollback logic in a
// private directory without publishing a worktree journal.
func writeInitFiles(root *os.Root, content []byte, previous *fileVersion, gitignore gitignoreUpdate) error {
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
	if err := tx.stageInitFile(configFilename, content, previous); err != nil {
		return err
	}
	return tx.commitWithoutJournal()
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

func renderInitConfig(cfg config, discovered []string) ([]byte, error) {
	for _, skill := range discovered {
		if !utf8.ValidString(skill) {
			return nil, fmt.Errorf("skill directory name must be UTF-8: %q", skill)
		}
	}
	if len(cfg.Targets) == 1 {
		cfg.Target = &cfg.Targets[0]
		cfg.Targets = nil
	}
	linkMode := cfg.SkillMode == skillModeLink
	if linkMode {
		cfg.SkillMode = ""
	}
	var b bytes.Buffer
	encoder := toml.NewEncoder(&b)
	if err := encoder.Encode(cfg); err != nil {
		return nil, err
	}
	if linkMode {
		b.WriteString("# skill_mode = \"copy\"\n")
	}
	b.WriteByte('\n')
	if len(discovered) > 0 {
		b.WriteString("[roles.default]\n")
		err := encoder.SetArraysMultiline(true).Encode(role{Skills: discovered})
		return b.Bytes(), err
	}
	b.WriteString(`[roles.review]
skills = []
# instructions = "library/_shared/review.md"

[roles.implement]
skills = []
# instructions = "library/_shared/implement.md"
`)
	return b.Bytes(), nil
}

func initGitignoreEntries(targets []string, claude bool) []string {
	entries := make([]string, 0, len(targets)+3)
	for _, target := range targets {
		entries = append(entries, "/"+strings.TrimSuffix(filepath.ToSlash(target), "/")+"/")
	}
	entries = append(entries, "/"+stateDirectory+"/", "/"+overrideAgents)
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

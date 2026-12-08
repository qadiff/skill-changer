package cli

import (
	"bytes"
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
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()

	info, err := inspectPath(root, configFilename)
	if err != nil {
		return err
	}
	if info != nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("expected a regular file at %q", configFilename)
		}
		if !*force {
			return fmt.Errorf("%s already exists (use --force to overwrite)", configFilename)
		}
	}

	if cfg.Source == "" {
		cfg.Source = detectSourceDirectory(root)
	}
	content, err := renderInitConfig(cfg, discoverSkills(rootPath, cfg.Source))
	if err != nil {
		return err
	}
	var gitignore gitignoreUpdate
	if *updateIgnore {
		gitignore, err = prepareGitignoreUpdate(root, initGitignoreEntries(cfg.Targets, cfg.Claude))
		if err != nil {
			return err
		}
	}

	if err := root.WriteFile(configFilename, content, 0o644); err != nil {
		return err
	}
	if gitignore.added > 0 {
		if err := root.WriteFile(gitignoreFilename, gitignore.content, gitignore.mode); err != nil {
			return err
		}
	}
	fmt.Fprintf(stdout, "Created %s in %s\n", configFilename, rootPath)
	if gitignore.added > 0 {
		fmt.Fprintf(stdout, "Updated .gitignore (%d entries added)\n", gitignore.added)
	} else if !*updateIgnore {
		fmt.Fprintln(stdout, "Tip: ignore generated paths in .gitignore (or re-run with --gitignore).")
	}
	return nil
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

func discoverSkills(rootPath, source string) []string {
	dir, err := resolveInput(rootPath, source)
	if err != nil {
		return nil
	}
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
	if !utf8.ValidString(cfg.Source) {
		return nil, fmt.Errorf("source path must be UTF-8: %q", cfg.Source)
	}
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
	content []byte
	mode    os.FileMode
	added   int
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
	var b strings.Builder
	b.WriteString(body)
	if body != "" && !strings.HasSuffix(body, "\n") {
		b.WriteString(newline)
	}
	for _, entry := range missing {
		b.WriteString(entry)
		b.WriteString(newline)
	}
	mode := os.FileMode(0o644)
	if info != nil {
		mode = info.Mode().Perm()
	}
	return gitignoreUpdate{content: []byte(b.String()), mode: mode, added: len(missing)}, nil
}

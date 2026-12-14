package cli

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestInitCreatesConfigForAgentsAndModes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		source  string
		targets []string
		mode    string
		claude  bool
	}{
		{
			name:    "default codex link",
			args:    []string{"init"},
			source:  "library",
			targets: []string{".agents/skills"},
			mode:    skillModeLink,
		},
		{
			name:    "claude copy",
			args:    []string{"init", "--agent", "claude", "--mode", "copy", "--source", "libraries/my-skills"},
			source:  "libraries/my-skills",
			targets: []string{".claude/skills"},
			mode:    skillModeCopy,
			claude:  true,
		},
		{
			name:    "both agents",
			args:    []string{"init", "--agent", "both"},
			source:  "library",
			targets: []string{".agents/skills", ".claude/skills"},
			mode:    skillModeLink,
			claude:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			out := command(t, root, tc.args...)
			assertIncludes(t, out, "Created skill-changer.toml")
			project := openTestRoot(t, root)
			cfg, err := decodeConfig(project)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Source != tc.source || !slices.Equal(cfg.Targets, tc.targets) || cfg.Defaults.Mode != tc.mode || cfg.LegacyMode != nil || cfg.Claude != tc.claude {
				t.Fatalf("generated config = %+v, want source %q, targets %q, mode %q, claude %t", cfg, tc.source, tc.targets, tc.mode, tc.claude)
			}
			if (cfg.Target != nil) != (len(tc.targets) == 1) {
				t.Fatalf("expected scalar target only for a single destination, got %+v", cfg)
			}
			if roles := slices.Sorted(maps.Keys(cfg.Roles)); !slices.Equal(roles, []string{"implement", "review"}) {
				t.Fatalf("unexpected starter roles: %q", roles)
			}
		})
	}
}

func TestInitDiscoversExistingSkills(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "skill-library/review-checklist/SKILL.md", "Review\n")
	writeTestFile(t, root, "skill-library/tdd-workflow/SKILL.md", "TDD\n")
	writeTestFile(t, root, "skill-library/_shared/SKILL.md", "Shared\n")
	writeTestFile(t, root, "skill-library/.hidden/SKILL.md", "Hidden\n")
	writeTestFile(t, root, "skill-library/notes/readme.md", "Notes\n")
	writeTestFile(t, root, "skill-library/not-a-skill/SKILL.md/notes.md", "Directory contents\n")
	writeTestFile(t, root, "library/fallback-skill/SKILL.md", "Fallback\n")
	command(t, root, "init", "--agent", "both", "--mode", "copy")
	command(t, root, "load", "default")
	requireStatusJSON(t, root, worktreeStatus{
		Roles:   []string{"default"},
		Skills:  []string{"review-checklist", "tdd-workflow"},
		Target:  ".agents/skills",
		Targets: []string{".agents/skills", ".claude/skills"},
	})
	requireContents(t, root, ".agents/skills/review-checklist/SKILL.md", "Review\n")
	requireContents(t, root, ".claude/skills/tdd-workflow/SKILL.md", "TDD\n")
}

func TestInitSkipsSymbolicLinkSkillMarkers(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "library/linked/notes.md", "Notes\n")
	symlinkTest(t, filepath.Join(root, "library/linked/notes.md"), filepath.Join(root, "library/linked/SKILL.md"))

	command(t, root, "init")
	if got := command(t, root, "roles"); got != "implement\nreview\n" {
		t.Fatalf("expected starter roles with no discoverable skills, got %q", got)
	}
}

func TestInitUpdatesGitignoreIdempotently(t *testing.T) {
	const generated = "/.agents/skills/\n/.claude/skills/\n" + runtimeIgnore + "/AGENTS.override.md\n/CLAUDE.md\n"
	for _, tc := range []struct{ name, existing, want string }{
		{"create", "", generated},
		{"append after unterminated line", "/node_modules/", "/node_modules/\n" + generated},
		{
			name:     "reuse CRLF and skip existing entry",
			existing: "/node_modules/\r\n/.agents/skills/",
			want:     "/node_modules/\r\n" + strings.ReplaceAll(generated, "\n", "\r\n"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.existing != "" {
				writeTestFile(t, root, ".gitignore", tc.existing)
			}
			args := []string{"init", "--agent", "both", "--gitignore"}
			assertIncludes(t, command(t, root, args...), "Updated .gitignore")
			requireContents(t, root, ".gitignore", tc.want)
			requireUnchangedAfterError(t, root, "already exists", args...)
			assertExcludes(t, command(t, root, append(args, "--force")...), "Updated .gitignore")
			requireContents(t, root, ".gitignore", tc.want)
		})
	}
}

func TestInitPrintsEntriesForManualGitignoreUpdate(t *testing.T) {
	root := t.TempDir()
	out := command(t, root, "init", "--agent", "both")
	assertIncludes(t, out, "add any missing entries below to .gitignore", "/.agents/skills/\n/.claude/skills/\n"+runtimeIgnore+"/AGENTS.override.md\n/CLAUDE.md\n")
	assertExcludes(t, out, "--gitignore", "--force")
	absent(t, root, gitignoreFilename)
	absent(t, root, stateFilename)
	absent(t, root, lockFilename)
}

func TestInitRoundTripsPathsWithTOMLControlCharacters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows filenames cannot contain ASCII control characters")
	}
	root := t.TempDir()
	source, skill := "library\a", "checklist\a"
	writeTestFile(t, root, filepath.Join(source, skill, "SKILL.md"), "Checklist\n")

	command(t, root, "init", "--source", source, "--mode", "copy")
	command(t, root, "load", "default")
	requireContents(t, root, filepath.Join(".agents/skills", skill, "SKILL.md"), "Checklist\n")
}

func TestInitRejectsInvalidGitignoreBeforeWritingConfig(t *testing.T) {
	for _, tc := range []struct {
		name  string
		force bool
	}{
		{"new config", false},
		{"force overwrite", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, ".gitignore/keep.md", "Existing file\n")
			args := []string{"init", "--gitignore"}
			if tc.force {
				writeTestFile(t, root, configFilename, testConfig)
				args = append(args, "--force")
			}
			requireUnchangedAfterError(t, root, `expected a regular file at ".gitignore"`, args...)

			if err := os.RemoveAll(filepath.Join(root, ".gitignore")); err != nil {
				t.Fatal(err)
			}
			assertIncludes(t, command(t, root, args...), "Created skill-changer.toml", "Updated .gitignore")
		})
	}
}

func TestInitPreservesFilesWhenDestinationIsReadOnly(t *testing.T) {
	for _, tc := range []struct {
		name      string
		readOnly  string
		bothExist bool
	}{
		{"new config with read-only gitignore", gitignoreFilename, false},
		{"existing config with read-only gitignore", gitignoreFilename, true},
		{"read-only config with new gitignore", configFilename, false},
		{"read-only config with existing gitignore", configFilename, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.bothExist || tc.readOnly == configFilename {
				writeTestFile(t, root, configFilename, testConfig)
			}
			if tc.bothExist || tc.readOnly == gitignoreFilename {
				writeTestFile(t, root, gitignoreFilename, "/keep/\n")
			}
			path := filepath.Join(root, tc.readOnly)
			if err := os.Chmod(path, 0o444); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(path, 0o644); err != nil {
					t.Error(err)
				}
			})
			requireUnchangedAfterError(t, root, tc.readOnly, "init", "--force", "--gitignore")
		})
	}
}

func TestInitRestoresGitignoreWhenConfigInstallFails(t *testing.T) {
	for _, tc := range []struct{ name, original string }{
		{"new gitignore", ""},
		{"existing gitignore", "/keep/\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.original != "" {
				writeTestFile(t, dir, gitignoreFilename, tc.original)
			}
			root := openTestRoot(t, dir)
			gitignore, err := prepareGitignoreUpdate(root, []string{"/.agents/skills/"})
			if err != nil {
				t.Fatal(err)
			}
			// A directory appearing at the config path prevents installation.
			writeTestFile(t, dir, configFilename+"/keep.md", "Keep\n")
			before := treeSnapshot(t, dir)
			if err := writeInitFiles(root, starterConfig{content: []byte(testConfig), roles: []string{"review"}}, nil, gitignore); err == nil {
				t.Fatal("init unexpectedly replaced a directory")
			}
			requireTreeUnchanged(t, dir, before)
		})
	}
}

func TestInitRejectsInvalidArguments(t *testing.T) {
	root := t.TempDir()
	requireUnchangedAfterError(t, root, "agent must be", "init", "--agent", "other")
	requireUnchangedAfterError(t, root, "mode must be", "init", "--mode", "hardlink")
	requireUnchangedAfterError(t, root, "source path must be UTF-8", "init", "--source", "invalid-\xff")
}

func TestInitRejectsSourcesInsideGeneratedDirectories(t *testing.T) {
	for _, source := range []string{".agents/skills", ".claude/skills/nested", stateDirectory + "/nested/library"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			args := []string{"init", "--agent", "both", "--source", source, "--gitignore"}
			const message = "source must be outside the target and state directories"
			requireUnchangedAfterError(t, root, message, args...)

			writeTestFile(t, root, configFilename, testConfig)
			writeTestFile(t, root, gitignoreFilename, "/keep/\n")
			writeTestFile(t, root, filepath.Join(source, "example", "SKILL.md"), "Example\n")
			requireUnchangedAfterError(t, root, message, append(args, "--force")...)
		})
	}
}

func TestInitRejectsSourceAliasesInsideGeneratedDirectories(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "project")
	writeTestFile(t, root, ".agents/skills/example/SKILL.md", "Example\n")
	symlinkTest(t, filepath.Join(root, ".agents/skills"), filepath.Join(root, "source-alias"))
	symlinkTest(t, t.TempDir(), filepath.Join(root, ".agents/skills/external"))
	rootAlias := filepath.Join(dir, "project-alias")
	symlinkTest(t, root, rootAlias)

	for _, source := range []string{"source-alias", "source-alias/missing/nested", ".agents/skills/external"} {
		before := treeSnapshot(t, root)
		requireCommandError(t, rootAlias, "source must be outside the target and state directories",
			"init", "--source", source, "--gitignore")
		requireTreeUnchanged(t, root, before)
	}
}

func TestInitRejectsSourceFile(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "library", "Not a directory\n")
	requireUnchangedAfterError(t, root, "source: expected a directory", "init", "--source", "library", "--gitignore")
}

func TestInitAcceptsWorktreeRootAsSource(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "example/SKILL.md", "Example\n")
	command(t, root, "init", "--source", ".", "--mode", "copy", "--gitignore")
	command(t, root, "load", "default")
	requireContents(t, root, ".agents/skills/example/SKILL.md", "Example\n")
}

func TestInitRejectsConfigSymlink(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	writeTestFile(t, outside, "outside.toml", "keep\n")
	symlinkTest(t, filepath.Join(outside, "outside.toml"), filepath.Join(root, configFilename))
	requireUnchangedAfterError(t, root, "symbolic link", "init", "--force")
	requireContents(t, outside, "outside.toml", "keep\n")
}

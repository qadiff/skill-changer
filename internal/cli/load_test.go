package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const testConfig = "skill_mode = \"copy\"\n" + defaultTestConfig

const multiTargetTestConfig = `targets = [".agents/skills", ".claude/skills"]
claude = true
` + testConfig

const defaultTestConfig = `
source = "library"
agents_base = "instructions/common.md"

[roles.backend]
skills = ["./backend"]

[roles.review]
skills = ["backend", "code-review", "review-checklist.md"]
instructions = "instructions/review.md"

[roles.implement]
skills = ["implement"]
instructions = "instructions/implement.md"

[roles.db-debug]
skills = ["db-debug"]
`

func testProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		configFilename:                        testConfig,
		"library/backend/SKILL.md":            "Backend skill\n",
		"library/backend/references/notes.md": "Nested content\n",
		"library/code-review/SKILL.md":        "Review skill\n",
		"library/review-checklist.md":         "Review checklist\n",
		"library/implement/SKILL.md":          "Implement skill\n",
		"library/db-debug/SKILL.md":           "DB debug skill\n",
		"instructions/common.md":              "# Common\n\nRun npm test.\n\nKeep examples current.\n",
		"instructions/review.md":              "Report review findings.\n",
		"instructions/implement.md":           "Implement the change.\n",
		folderAgents:                          "# Common\n\nRun pnpm test.\n\nKeep examples current.\n",
		".gitignore":                          "/.skill/\n/.skill-changer/\n/AGENTS.override.md\n",
	}
	for name, content := range files {
		writeTestFile(t, root, name, content)
	}
	return root
}

func TestLoadSwitchesRolesAndKeepsFolderInstructions(t *testing.T) {
	root := testProject(t)
	writeTestFile(t, root, ".skill/personal/SKILL.md", "Handwritten\n")
	out := command(t, filepath.Join(root, "library"), "load", "review", "backend", "review")
	assertIncludes(t, out, "Loaded review backend in ", "(3 managed items)")
	requireContents(t, root, ".skill/backend/references/notes.md", "Nested content\n")
	requireContents(t, root, ".skill/review-checklist.md", "Review checklist\n")
	first := readTestFile(t, root, overrideAgents)
	assertIncludes(t, first, "Run pnpm test.", "Report review findings.")
	assertExcludes(t, first, "Run npm test.", "Implement the change.")

	writeTestFile(t, root, overrideAgents, first+"\nFolder note added after load.\n")
	command(t, root, "load", "implement", "backend", "db-debug")
	absent(t, root, ".skill/code-review")
	absent(t, root, ".skill/review-checklist.md")
	readTestFile(t, root, ".skill/db-debug/SKILL.md")
	requireContents(t, root, ".skill/personal/SKILL.md", "Handwritten\n")
	final := readTestFile(t, root, overrideAgents)
	assertIncludes(t, final, "Run pnpm test.", "Implement the change.", "Folder note added after load.")
	assertExcludes(t, final, "Run npm test.", "Report review findings.")
	assertExcludes(t, readTestFile(t, root, folderAgents), "Implement the change.")

	state := readTestFile(t, root, stateFilename)
	command(t, root, "load", "implement", "backend", "db-debug")
	requireContents(t, root, stateFilename, state)
	requireContents(t, root, overrideAgents, final)
}

func TestLoadLinksByDefaultAndMigratesBetweenModes(t *testing.T) {
	requireSymlinks(t)
	root := testProject(t)
	shared := filepath.Join(t.TempDir(), "shared-library")
	if err := os.CopyFS(shared, os.DirFS(filepath.Join(root, "library"))); err != nil {
		t.Fatal(err)
	}
	linkedConfig := strings.Replace(defaultTestConfig, `source = "library"`, fmt.Sprintf("source = %q", filepath.ToSlash(shared)), 1)
	writeTestFile(t, root, configFilename, linkedConfig)

	command(t, root, "load", "review")
	for _, name := range []string{"code-review", "review-checklist.md"} {
		info, err := os.Lstat(filepath.Join(root, ".skill", name))
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected %s to be a symlink, got %v, %v", name, info, err)
		}
	}
	src := filepath.Join(shared, "code-review", "SKILL.md")
	dst := filepath.Join(root, ".skill", "code-review", "SKILL.md")
	srcInfo, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	dstInfo, err := os.Stat(dst)
	if err != nil || !os.SameFile(srcInfo, dstInfo) {
		t.Fatalf("linked skill does not use the original file: %v", err)
	}

	writeTestFile(t, shared, "code-review/SKILL.md", "Live library edit\n")
	requireContents(t, root, ".skill/code-review/SKILL.md", "Live library edit\n")
	writeTestFile(t, root, configFilename, "skill_mode = \"copy\"\n"+linkedConfig)
	command(t, root, "load", "review")
	info, err := os.Lstat(filepath.Join(root, ".skill", "code-review"))
	if err != nil || !info.IsDir() {
		t.Fatalf("expected an independent directory, got %v, %v", info, err)
	}
	writeTestFile(t, shared, "code-review/SKILL.md", "Another library edit\n")
	requireContents(t, root, ".skill/code-review/SKILL.md", "Live library edit\n")

	writeTestFile(t, root, configFilename, linkedConfig)
	command(t, root, "load", "review")
	requireContents(t, root, ".skill/code-review/SKILL.md", "Another library edit\n")
	if err := os.Rename(filepath.Join(shared, "code-review"), filepath.Join(shared, "archived")); err != nil {
		t.Fatal(err)
	}
	command(t, root, "load", "implement")
	absent(t, root, ".skill/code-review")
	absent(t, root, ".skill/review-checklist.md")
	requireContents(t, shared, "archived/SKILL.md", "Another library edit\n")
	requireContents(t, root, ".skill/implement/SKILL.md", "Implement skill\n")
	command(t, root, "unload")
	absent(t, root, ".skill/implement")
	requireContents(t, shared, "implement/SKILL.md", "Implement skill\n")
}

func TestLoadDoesNotReplaceEditedCopiesOrRetargetedLinks(t *testing.T) {
	t.Run("edited copy", func(t *testing.T) {
		root := testProject(t)
		command(t, root, "load", "backend")
		writeTestFile(t, root, ".skill/backend/SKILL.md", "Local edit\n")
		writeTestFile(t, root, configFilename, defaultTestConfig)
		requireUnchangedAfterError(t, root, "managed skill has local changes", "load", "implement")
	})
	t.Run("retargeted link", func(t *testing.T) {
		root := testProject(t)
		requireSymlinks(t)
		writeTestFile(t, root, configFilename, defaultTestConfig)
		command(t, root, "load", "backend")
		path := filepath.Join(root, ".skill", "backend")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		symlinkTest(t, filepath.Join(root, "library", "implement"), path)
		requireUnchangedAfterError(t, root, "managed skill has local changes", "load", "implement")
	})
}

func TestLoadRejectsSkillNameCollisions(t *testing.T) {
	for _, tc := range []struct{ name, filename string }{
		{"same name", "notes.md"},
		{"case alias", "Notes.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testProject(t)
			writeTestFile(t, root, "library/one/notes.md", "First source\n")
			writeTestFile(t, root, "library/two/"+tc.filename, "Second source\n")
			writeTestFile(t, root, configFilename, testConfig+fmt.Sprintf(`
[roles.one]
skills = ["one/notes.md"]
[roles.two]
skills = [%q]
`, "two/"+tc.filename))
			requireUnchangedAfterError(t, root, "have the same destination name", "load", "one", "two")
		})
	}
}

func TestLoadRejectsMissingOrUnknownRoles(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "review")

	requireUnchangedAfterError(t, root, "load requires at least one role", "load")
	requireUnchangedAfterError(t, root, `unknown role "unknown"`, "load", "implement", "unknown")
}

func TestLoadAcceptsEquivalentSkillSources(t *testing.T) {
	root := testProject(t)
	symlinkTest(t, filepath.Join(root, "library/backend/references"), filepath.Join(root, "library/alias"))
	writeTestFile(t, root, configFilename, testConfig+`
[roles.references]
skills = ["backend/references/notes.md", "alias/notes.md"]
`)

	out := command(t, root, "load", "references")
	assertIncludes(t, out, "(1 managed items)")
	requireContents(t, root, ".skill/notes.md", "Nested content\n")
}

func TestLoadPreservesStateOnConflict(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "review")
	writeTestFile(t, root, ".skill/implement/SKILL.md", "Existing skill\n")
	requireUnchangedAfterError(t, root, "already in use", "load", "implement", "db-debug")
}

func TestLoadRejectsSkillSourceScheduledForUpdate(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "review")
	const original = "# Existing Claude instructions\n"
	writeTestFile(t, root, claudeFilename, original)
	cfg := strings.Replace(testConfig, `source = "library"`, `source = "."`, 1) + `
[roles.copy]
skills = ["CLAUDE.md"]
`
	writeTestFile(t, root, configFilename, "claude = true\n"+cfg)
	requireUnchangedAfterError(t, root, "skill source overlaps generated files", "load", "copy")

	writeTestFile(t, root, configFilename, cfg)
	command(t, root, "load", "copy")
	requireContents(t, root, claudeFilename, original)
	requireContents(t, root, ".skill/CLAUDE.md", original)
}

func TestLoadReconcilesChangesToSkillTarget(t *testing.T) {
	for _, tc := range []struct {
		name, previous, target, source string
		conflict                       bool
	}{
		{"new directory", ".skill", ".new-skills", "library", false},
		{"free child of previous target", ".skill", ".skill/new", "library", false},
		{"inside previous skill", ".skill", ".skill/backend/nested", "library", true},
		{"over previous skill", ".skill/backend/nested", ".skill", "library", true},
		{"case alias", ".skill", ".SKILL", "library", true},
		{"previous target as source", ".skill", ".new-skills", ".skill", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testProject(t)
			writeTestFile(t, root, configFilename, fmt.Sprintf("target = %q\n%s", tc.previous, testConfig))
			command(t, root, "load", "backend")
			cfg := strings.Replace(testConfig, `source = "library"`, fmt.Sprintf("source = %q", tc.source), 1)
			writeTestFile(t, root, configFilename, fmt.Sprintf("target = %q\n%s", tc.target, cfg))

			if tc.conflict {
				requireUnchangedAfterError(t, root, "overlaps previous managed path", "load", "backend")
				return
			}
			command(t, root, "load", "backend")
			requireContents(t, root, tc.target+"/backend/SKILL.md", "Backend skill\n")
			absent(t, root, tc.previous+"/backend")
		})
	}
}

func TestLoadRejectsSkillLinksOutsideLibrary(t *testing.T) {
	for _, directory := range []string{"other-library", "Library"} {
		t.Run(directory, func(t *testing.T) {
			root := testProject(t)
			if err := os.Mkdir(filepath.Join(root, directory), 0o755); errors.Is(err, os.ErrExist) {
				t.Skip("case-insensitive filesystem")
			} else if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, root, directory+"/outside.md", "Outside library\n")
			symlinkTest(t, filepath.Join(root, directory, "outside.md"), filepath.Join(root, "library", "link.md"))
			writeTestFile(t, root, configFilename, testConfig+"\n[roles.link]\nskills = ['link.md']\n")
			requireUnchangedAfterError(t, root, "skill path must stay within source", "load", "link")
		})
	}
}

func TestLoadKeepsEditedSkillsOnUpdateOrRemoval(t *testing.T) {
	for _, selection := range []struct{ name, role string }{
		{"update", "review"},
		{"remove", "implement"},
	} {
		t.Run(selection.name, func(t *testing.T) {
			root := testProject(t)
			command(t, root, "load", "review")
			writeTestFile(t, root, "library/code-review/SKILL.md", "Updated original\n")
			writeTestFile(t, root, ".skill/code-review/SKILL.md", "Worktree edits\n")
			requireUnchangedAfterError(t, root, "managed skill has local changes", "load", selection.role)
		})
	}
}

func TestLoadKeepsLocalPermissionChanges(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions are required")
	}
	root := testProject(t)
	command(t, root, "load", "backend")
	path := filepath.Join(root, ".skill", "backend", "SKILL.md")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, info.Mode().Perm()^0o020); err != nil {
		t.Fatal(err)
	}
	requireUnchangedAfterError(t, root, "managed skill has local changes", "load", "backend")
}

func TestConcurrentLoadsLeaveOneCompleteRoleApplied(t *testing.T) {
	root := testProject(t)
	runConcurrently(t, root, []string{"load", "review"}, []string{"load", "implement"})
	status := readStatusJSON(t, root)
	if len(status.Roles) != 1 {
		t.Fatalf("expected one applied role, got %q", status.Roles)
	}
	guidance := readTestFile(t, root, overrideAgents)
	var wantSkills []string
	switch status.Roles[0] {
	case "review":
		wantSkills = []string{"backend", "code-review", "review-checklist.md"}
		assertIncludes(t, guidance, "Report review findings.")
		assertExcludes(t, guidance, "Implement the change.")
		requireContents(t, root, ".skill/backend/SKILL.md", "Backend skill\n")
		requireContents(t, root, ".skill/code-review/SKILL.md", "Review skill\n")
		requireContents(t, root, ".skill/review-checklist.md", "Review checklist\n")
		absent(t, root, ".skill/implement")
	case "implement":
		wantSkills = []string{"implement"}
		assertIncludes(t, guidance, "Implement the change.")
		assertExcludes(t, guidance, "Report review findings.")
		requireContents(t, root, ".skill/implement/SKILL.md", "Implement skill\n")
		absent(t, root, ".skill/backend")
		absent(t, root, ".skill/code-review")
		absent(t, root, ".skill/review-checklist.md")
	default:
		t.Fatalf("unexpected applied role %q", status.Roles[0])
	}
	if !slices.Equal(status.Skills, wantSkills) {
		t.Fatalf("applied skills = %q, want %q", status.Skills, wantSkills)
	}
}

func TestLoadSupportsMultipleTargets(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "backend")
	writeTestFile(t, root, configFilename, multiTargetTestConfig)

	out := command(t, root, "load", "review")
	assertIncludes(t, out, "Loaded review in ", "(3 skills across 2 targets)")
	absent(t, root, ".skill/backend")
	targets := []string{".agents/skills", ".claude/skills"}
	for _, target := range targets {
		requireContents(t, root, target+"/backend/SKILL.md", "Backend skill\n")
		requireContents(t, root, target+"/code-review/SKILL.md", "Review skill\n")
		requireContents(t, root, target+"/review-checklist.md", "Review checklist\n")
	}
	assertIncludes(t, readTestFile(t, root, claudeFilename), "@AGENTS.override.md")

	requireStatusJSON(t, root, worktreeStatus{
		Roles:   []string{"review"},
		Skills:  []string{"backend", "code-review", "review-checklist.md"},
		Target:  ".agents/skills",
		Targets: targets,
	})
	requireStatusRow(t, command(t, root, "status"), root, "review", 3)

	// Switch roles across both targets.
	command(t, root, "load", "implement")
	for _, target := range targets {
		absent(t, root, target+"/code-review")
		requireContents(t, root, target+"/implement/SKILL.md", "Implement skill\n")
	}

	// Switch back to a single target and verify removed target is cleaned up.
	writeTestFile(t, root, configFilename, "target = \".agents/skills\"\n"+testConfig)
	command(t, root, "load", "implement")
	requireContents(t, root, ".agents/skills/implement/SKILL.md", "Implement skill\n")
	absent(t, root, ".claude/skills/implement")
}

func TestLoadRejectsInvalidMultiTargetConfig(t *testing.T) {
	for _, tc := range []struct{ name, prefix, message string }{
		{"both target and targets", "target = \".a\"\ntargets = [\".b\"]\n", "set either target or targets"},
		{"empty targets", "targets = []\n", "targets must not be empty"},
		{"duplicate targets", "targets = [\".agents/skills\", \".AGENTS/skills\"]\n", "overlap"},
		{"duplicate after cleaning", "targets = [\".agents/skills\", \"./.agents/./skills\"]\n", "overlap"},
		{"nested targets", "targets = [\".agents\", \".agents/skills\"]\n", "overlap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testProject(t)
			writeTestFile(t, root, configFilename, tc.prefix+testConfig)
			requireUnchangedAfterError(t, root, tc.message, "load", "backend")
		})
	}
}

func TestUnloadRemovesManagedFilesAndPreservesUserEdits(t *testing.T) {
	root := testProject(t)
	writeTestFile(t, root, configFilename, multiTargetTestConfig)
	writeTestFile(t, root, ".agents/skills/personal/SKILL.md", "Keep me\n")
	writeTestFile(t, root, claudeFilename, "# Project Claude Notes\n")

	assertIncludes(t, command(t, root, "unload"), "Nothing loaded")

	command(t, root, "load", "review")
	assertIncludes(t, readTestFile(t, root, claudeFilename), "@AGENTS.override.md")

	// Add a worktree edit to AGENTS.override.md; unload should preserve it for the next load.
	first := readTestFile(t, root, overrideAgents)
	writeTestFile(t, root, overrideAgents, first+"\nPreserved across unload.\n")

	out := command(t, root, "unload")
	assertIncludes(t, out, "Unloaded in ", "(6 managed items removed)")
	absent(t, root, ".agents/skills/code-review")
	absent(t, root, ".claude/skills/code-review")
	absent(t, root, overrideAgents)
	requireContents(t, root, ".agents/skills/personal/SKILL.md", "Keep me\n")
	requireContents(t, root, claudeFilename, "# Project Claude Notes\n")
	requireStatusRow(t, command(t, root, "status"), root, "(none)", 0)

	before := treeSnapshot(t, root)
	assertIncludes(t, command(t, root, "unload"), "Nothing loaded")
	requireTreeUnchanged(t, root, before)

	// Re-loading restores the preserved edit.
	command(t, root, "load", "review")
	assertIncludes(t, readTestFile(t, root, overrideAgents), "Preserved across unload.")
}

func TestUnloadRefusesModifiedManagedSkills(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "backend")
	writeTestFile(t, root, ".skill/backend/SKILL.md", "Edited locally\n")
	requireUnchangedAfterError(t, root, "managed skill has local changes", "unload")
}

func TestUnloadWorksWithoutConfig(t *testing.T) {
	root := testProject(t)
	writeTestFile(t, root, configFilename, "claude = true\n"+testConfig)
	command(t, root, "load", "backend")
	if err := os.Remove(filepath.Join(root, configFilename)); err != nil {
		t.Fatal(err)
	}
	command(t, root, "unload")
	absent(t, root, ".skill/backend")
	absent(t, root, overrideAgents)
	absent(t, root, claudeFilename)
	absent(t, root, stateFilename)
}

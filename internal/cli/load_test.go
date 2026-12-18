package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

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
	absent(t, root, ".skill/code-review", ".skill/review-checklist.md")
	requireContents(t, root, ".skill/db-debug/SKILL.md", "DB debug skill\n")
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
	linkedConfig := replaceOnce(t, defaultTestConfig, `source = "library"`, fmt.Sprintf("source = %q", filepath.ToSlash(shared)))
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
	absent(t, root, ".skill/code-review", ".skill/review-checklist.md")
	requireContents(t, shared, "archived/SKILL.md", "Another library edit\n")
	requireContents(t, root, ".skill/implement/SKILL.md", "Implement skill\n")
	command(t, root, "unload")
	absent(t, root, ".skill/implement")
	requireContents(t, shared, "implement/SKILL.md", "Implement skill\n")
}

func TestRetargetedSkillLinkSurvivesLoadAndUnload(t *testing.T) {
	requireSymlinks(t)
	root := testProjectWithConfig(t, defaultTestConfig)
	command(t, root, "load", "backend")
	path := filepath.Join(root, ".skill", "backend")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	symlinkTest(t, filepath.Join(root, "library", "implement"), path)

	requireUnchangedAfterError(t, root, "managed skill has local changes", "load", "backend")
	requireUnchangedAfterError(t, root, "managed skill has local changes", "unload")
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
	root := testProjectWithConfig(t, testConfig+`
[roles.references]
skills = ["backend/references/notes.md", "alias/notes.md"]
`)
	symlinkTest(t, filepath.Join(root, "library/backend/references"), filepath.Join(root, "library/alias"))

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
	cfg := replaceOnce(t, testConfig, `source = "library"`, `source = "."`) + `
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
	for _, target := range []string{".new-skills", ".skill/new"} {
		t.Run(target, func(t *testing.T) {
			root := testProject(t)
			command(t, root, "load", "backend")
			writeTestFile(t, root, configFilename, fmt.Sprintf("target = %q\n%s", target, testConfig))
			command(t, root, "load", "backend")
			requireContents(t, root, target+"/backend/SKILL.md", "Backend skill\n")
			absent(t, root, ".skill/backend")
		})
	}
}

func TestLoadRejectsOverlapWithPreviousSkills(t *testing.T) {
	const nested = "target = '.skill/backend/nested'\n" + testConfig
	for _, tc := range []struct{ name, initial, target, source, conflict string }{
		{"inside previous skill", testConfig, ".skill/backend/nested", "library", ".skill/backend"},
		{"over previous skill", nested, ".skill", "library", ".skill/backend/nested/backend"},
		{"case alias", testConfig, ".SKILL", "library", ".skill/backend"},
		{"previous target as source", testConfig, ".new-skills", ".skill", ".skill/backend"},
		{"source in retired target", multiTargetTestConfig, ".agents/skills", ".claude/skills", ".claude/skills/backend"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testProjectWithConfig(t, tc.initial)
			command(t, root, "load", "backend")
			cfg := replaceOnce(t, testConfig, `source = "library"`, fmt.Sprintf("source = %q", tc.source))
			writeTestFile(t, root, configFilename, fmt.Sprintf("target = %q\n%s", tc.target, cfg))

			message := fmt.Sprintf(`skill "backend" overlaps previous managed path %q`, filepath.FromSlash(tc.conflict))
			requireUnchangedAfterError(t, root, message, "load", "backend")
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

func TestLoadPreservesEditedSkillCopies(t *testing.T) {
	for _, tc := range []struct {
		name, role string
		link       bool
	}{
		{"update", "review", false},
		{"remove", "implement", false},
		{"replace with a link", "review", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.link {
				requireSymlinks(t)
			}
			root := testProject(t)
			command(t, root, "load", "review")
			writeTestFile(t, root, "library/code-review/SKILL.md", "Updated original\n")
			writeTestFile(t, root, ".skill/code-review/SKILL.md", "Worktree edits\n")
			if tc.link {
				writeTestFile(t, root, configFilename, defaultTestConfig)
			}
			requireUnchangedAfterError(t, root, "managed skill has local changes", "load", tc.role)
		})
	}
}

func TestLoadKeepsLocalPermissionChanges(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "backend")
	toggleGroupWrite(t, filepath.Join(root, ".skill", "backend", "SKILL.md"))
	requireUnchangedAfterError(t, root, "managed skill has local changes", "load", "backend")
}

func TestConcurrentLoadsLeaveOneCompleteRoleApplied(t *testing.T) {
	root := testProject(t)
	runConcurrently(t, root, []string{"load", "review"}, []string{"load", "implement"})
	status := singleStatus(t, command(t, root, "status", "--json"))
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
		absent(t, root, ".skill/backend", ".skill/code-review", ".skill/review-checklist.md")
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

func TestLoadRejectsSkillSourceInsideSecondTarget(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "review")
	writeTestFile(t, root, configFilename, `targets = [".a", "library/backend"]`+"\n"+testConfig)
	requireUnchangedAfterError(t, root, "skill source overlaps generated files", "load", "backend")
}

func TestLoadRejectsInvalidMultiTargetConfig(t *testing.T) {
	const invalidTarget = "target must be a directory inside the worktree"
	for _, tc := range []struct{ name, prefix, message string }{
		{"both target and targets", "target = \".a\"\ntargets = [\".b\"]", "set either target or targets"},
		{"outside worktree", `targets = [".a", "../other"]`, invalidTarget},
		{"reserved file", `targets = [".a", "AGENTS.md/skills"]`, invalidTarget},
		{"git metadata", `targets = [".a", "nested/.git/skills"]`, invalidTarget},
		{"state directory", `targets = [".a", ".skill-changer/skills"]`, invalidTarget},
		{"empty targets", `targets = []`, "targets must not be empty"},
		{"duplicate targets", `targets = [".agents/skills", ".AGENTS/skills"]`, "overlap"},
		{"duplicate after cleaning", `targets = [".agents/skills", "./.agents/./skills"]`, "overlap"},
		{"nested targets", `targets = [".agents", ".agents/skills"]`, "overlap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testProjectWithConfig(t, tc.prefix+"\n"+testConfig)
			requireUnchangedAfterError(t, root, tc.message, "load", "backend")
		})
	}
}

func TestUnloadRemovesManagedFilesAndPreservesUserEdits(t *testing.T) {
	root := testProjectWithConfig(t, multiTargetTestConfig)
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
	absent(t, root, ".agents/skills/code-review", ".claude/skills/code-review", overrideAgents)
	requireContents(t, root, ".agents/skills/personal/SKILL.md", "Keep me\n")
	requireContents(t, root, claudeFilename, "# Project Claude Notes\n")
	requireStatusRow(t, command(t, root, "status"), root, "(none)", 0)

	saved := readTestState(t, openTestRoot(t, root)).Instructions
	if saved.FolderAnchor == nil || *saved.FolderAnchor != readTestFile(t, root, "instructions/common.md") {
		t.Fatal("unload lost the original shared instructions")
	}
	if saved.Claude != nil || saved.OverrideDigest != nil || len(saved.Files) != 0 {
		t.Fatalf("unload retained file ownership: %+v", saved)
	}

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
	root := testProjectWithConfig(t, "claude = true\n"+testConfig)
	command(t, root, "load", "backend")
	removeTestFile(t, root, configFilename)
	command(t, root, "unload")
	absent(t, root, ".skill/backend", overrideAgents, claudeFilename, stateFilename)
}

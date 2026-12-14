package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitRoleDirectories(t *testing.T) {
	for _, tc := range []struct {
		name  string
		skill string
		roles []string
	}{
		{"starter", "", []string{"review", "implement"}},
		{"discovered", "library/backend/SKILL.md", []string{"default"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.skill != "" {
				writeTestFile(t, root, tc.skill, "Backend\n")
			}
			args := []string{"init", "--mode", "copy", "--gitignore"}
			command(t, root, args...)
			for _, name := range tc.roles {
				entries, err := os.ReadDir(filepath.Join(root, ".skill-changer", name))
				if err != nil || len(entries) != 0 {
					t.Fatalf("expected an empty directory for %s, got %v, %v", name, entries, err)
				}
			}
			absent(t, root, stateFilename)
			path := ".skill-changer/" + tc.roles[0] + "/AGENTS.md"
			writeTestFile(t, root, path, "Keep this\n")
			command(t, root, append(args, "--force")...)
			command(t, root, "load", tc.roles[0])
			requireContents(t, root, folderAgents, "Keep this\n")
			command(t, root, "unload")
			requireContents(t, root, path, "Keep this\n")
		})
	}
}

func localRoleProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeTestFile(t, root, configFilename, `[defaults]
mode = "copy"
[roles.review]
claude = { mode = "import" }
[roles.implement]
[roles.empty]
`)
	writeTestFile(t, root, ".skill-changer/review/AGENTS.md", "Review\n")
	writeTestFile(t, root, ".skill-changer/review/CLAUDE.md", "Claude review\n")
	writeTestFile(t, root, ".skill-changer/implement/AGENTS.md", "Implement\n")
	writeTestFile(t, root, ".skill-changer/implement/instructions.md", "Extra rules\n")
	return root
}

func TestListLocalRoleFiles(t *testing.T) {
	root := localRoleProject(t)
	writeTestFile(t, root, ".skill-changer/undeclared/AGENTS.md", "Ignored\n")
	before := treeSnapshot(t, root)
	verbose := command(t, root, "roles", "--verbose")
	assertIncludes(t, verbose, ".skill-changer/review/AGENTS.md (copy)",
		".skill-changer/review/CLAUDE.md (import)", ".skill-changer/implement/instructions.md")
	assertExcludes(t, verbose, "undeclared")
	requireTreeUnchanged(t, root, before)
}

func TestRoleDirectoryWithoutSkillLibrary(t *testing.T) {
	root := localRoleProject(t)
	writeTestFile(t, root, claudeFilename, "Personal")
	writeTestFile(t, root, lockFilename, "")
	before := treeSnapshot(t, root)
	command(t, root, "load", "review")
	requireContents(t, root, folderAgents, "Review\n")
	requireContents(t, root, claudeFilename, "Personal\n"+expectedImport("@.skill-changer/review/CLAUDE.md", "\n"))
	absent(t, root, overrideAgents)
	requireStatusVerification(t, root)
	requireUnchangedAfterError(t, root, "conflicting AGENTS.md", "load", "review", "implement")
	command(t, root, "load", "implement")
	requireContents(t, root, folderAgents, "Implement\n")
	requireContents(t, root, claudeFilename, "Personal")
	assertIncludes(t, readTestFile(t, root, overrideAgents), "Implement", "Extra rules")
	command(t, root, "load", "empty")
	absent(t, root, folderAgents)
	absent(t, root, overrideAgents)
	command(t, root, "unload")
	requireTreeUnchanged(t, root, before)
}

func TestRoleDirectoryPrecedence(t *testing.T) {
	root := instructionProject(t, fileConfig+`
[roles.explicit]
agents = { source = "_shared/AGENTS.md" }
claude = { source = ".skill-changer/explicit/custom.md", mode = "copy" }
instructions = "review.md"
`)
	writeTestFile(t, root, ".skill-changer/review/AGENTS.md", "Local review\n")
	writeTestFile(t, root, ".skill-changer/explicit/custom.md", "Custom Claude\n")
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", "instructions.md"} {
		writeTestFile(t, root, ".skill-changer/explicit/"+name, "Unused\n")
	}
	command(t, root, "load", "review")
	requireContents(t, root, folderAgents, "Local review\n")
	requireContents(t, root, claudeFilename, expectedImport(`@library/_shared/Claude\ rules.md`, "\n"))
	command(t, root, "load", "explicit")
	requireContents(t, root, folderAgents, "Shared rules\r\n")
	requireContents(t, root, claudeFilename, "Custom Claude\n")
	assertIncludes(t, readTestFile(t, root, overrideAgents), "Review rules")
	assertExcludes(t, readTestFile(t, root, overrideAgents), "Unused")
	command(t, root, "load", "extra")
	requireContents(t, root, folderAgents, "Shared rules\r\n")
}

func TestRoleDirectoryLinksEditTheSource(t *testing.T) {
	requireSymlinks(t)
	root := t.TempDir()
	command(t, root, "init", "--agent", "both")
	for _, name := range []string{folderAgents, claudeFilename} {
		writeTestFile(t, root, ".skill-changer/review/"+name, "Original\n")
	}
	command(t, root, "load", "review")
	for _, name := range []string{folderAgents, claudeFilename} {
		writeTestFile(t, root, name, "Edited\n")
		requireContents(t, root, ".skill-changer/review/"+name, "Edited\n")
	}
	command(t, root, "unload")
	absent(t, root, folderAgents)
	absent(t, root, claudeFilename)
}

func TestProtectRoleDirectories(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, ".skill-changer/review/AGENTS.md", "Keep this\n")
	writeTestFile(t, root, configFilename, "target = '.skill-changer/review'\n[roles.review]\n")
	requireUnchangedAfterError(t, root, "target must be a directory", "load", "review")
	writeTestFile(t, root, "library/example/SKILL.md", "Example\n")
	requireSyncUnchangedAfterError(t, root, "metadata directory", syncArgs("library", ".skill-changer/review")...)
	writeTestFile(t, root, configFilename, "[roles.review]\nagents = { source = '.skill-changer/../other.md' }\n")
	writeTestFile(t, root, "other.md", "Outside\n")
	requireCommandError(t, root, "must stay within .skill-changer", "load", "review")
	absent(t, root, folderAgents)
}

func TestRoleDirectoryRejectsSymlinks(t *testing.T) {
	for _, dir := range []string{".skill-changer", ".skill-changer/review"} {
		t.Run(dir, func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			writeTestFile(t, root, configFilename, "[roles.review]\n")
			writeTestFile(t, outside, "AGENTS.md", "Outside\n")
			writeTestFile(t, outside, "review/AGENTS.md", "Outside\n")
			link := filepath.Join(root, dir)
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			symlinkTest(t, outside, link)
			before := treeSnapshot(t, outside)
			requireUnchangedAfterError(t, root, "symbolic link", "load", "review")
			requireUnchangedAfterError(t, root, "symbolic link", "init", "--force", "--gitignore")
			requireTreeUnchanged(t, outside, before)
		})
	}
}

func TestRoleInstructionsRequireRegularFiles(t *testing.T) {
	for _, file := range []string{"AGENTS.md", "CLAUDE.md", "instructions.md"} {
		t.Run(file, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, configFilename, "[roles.review]\n")
			writeTestFile(t, root, ".skill-changer/review/"+file+"/notes.md", "Notes\n")
			requireUnchangedAfterError(t, root, "regular instruction file", "roles", "--json")
			requireUnchangedAfterError(t, root, "regular instruction file", "load", "review")
		})
	}
}

func TestRoleFilesSurviveRecoveryInReservedDirectories(t *testing.T) {
	for _, path := range []string{pendingDirectory + "/AGENTS.md", finishedDirectory + "/custom.md"} {
		t.Run(path, func(t *testing.T) {
			root := t.TempDir()
			command(t, root, "init")
			writeTestFile(t, root, path, "Keep this\n")
			writeTestFile(t, root, lockFilename, "")
			requireUnchangedAfterError(t, root, "reserved for transactions", "load", "review")
			requireUnchangedAfterError(t, root, "reserved for transactions", "unload")
		})
	}
}

func TestRoleSourcesRejectRuntimePaths(t *testing.T) {
	for _, path := range []string{"state.json", "load.lock", "pending/new-1", "FINISHED/old-1", "review/../state.json"} {
		t.Run(path, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, configFilename, "[roles.review]\nagents = { source = '.skill-changer/"+path+"' }\n")
			requireCommandError(t, root, "must stay within .skill-changer/<role>", "load", "review")
			absent(t, root, folderAgents)
		})
	}
}

func TestInitMakesRoleFilesTrackableWithLegacyGitignore(t *testing.T) {
	root := t.TempDir()
	initTestGitRepo(t, root)
	writeTestFile(t, root, ".gitignore", "/.skill-changer/\n")
	command(t, root, "init", "--gitignore")
	writeTestFile(t, root, ".skill-changer/review/AGENTS.md", "Review\n")
	for _, path := range []string{stateFilename, lockFilename, syncFilename, journalFilename, finishedDirectory + "/old-0"} {
		writeTestFile(t, root, path, "runtime\n")
	}
	if got := gitTest(t, root, "ls-files", "--others", "--exclude-standard", "--", stateDirectory); got != ".skill-changer/review/AGENTS.md\n" {
		t.Fatalf("expected only the role file to be visible to Git, got %q", got)
	}
}

func TestOnlySelectedFilesRequireLibrary(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, configFilename, `
[defaults]
mode = "copy"
[instructions.agents]
source = "common/AGENTS.md"
[instructions.claude]
source = "common/CLAUDE.md"
[roles.codex]
[roles.writer]
[roles.backend]
skills = ["backend"]
`)
	writeTestFile(t, root, ".skill-changer/codex/AGENTS.md", "Codex\n")
	writeTestFile(t, root, ".skill-changer/writer/CLAUDE.md", "Claude\n")
	for _, roles := range [][]string{{"codex", "writer"}, {"writer", "codex", "writer"}} {
		command(t, root, append([]string{"load"}, roles...)...)
		requireContents(t, root, folderAgents, "Codex\n")
		requireContents(t, root, claudeFilename, "Claude\n")
	}
	// One unoverridden shared source or one selected skill still needs a library.
	requireUnchangedAfterError(t, root, "source is required", "load", "codex")
	requireUnchangedAfterError(t, root, "source is required", "load", "writer")
	requireUnchangedAfterError(t, root, "source is required", "load", "codex", "writer", "backend")
}

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fileConfig = `source = "library"
[defaults]
mode = "copy"
[instructions.agents]
source = "_shared/AGENTS.md"
[instructions.claude]
source = "_shared/Claude rules.md"
mode = "import"
[roles.review]
skills = []
[roles.extra]
instructions = "review.md"
`

func instructionProject(t *testing.T, config string) string {
	t.Helper()
	root := t.TempDir()
	writeTestFile(t, root, configFilename, config)
	writeTestFile(t, root, "library/_shared/AGENTS.md", "Shared rules\r\n")
	writeTestFile(t, root, "library/_shared/Claude rules.md", "Claude rules\n")
	writeTestFile(t, root, "review.md", "Review rules\n")
	return root
}

func TestSkillOverridesAcrossTargets(t *testing.T) {
	requireSymlinks(t)
	root := testProjectWithConfig(t, `source = "library"
targets = ["one", "two"]
[defaults]
mode = "copy"
[roles.review]
skills = ["backend", { name = "code-review", mode = "link" }]
[roles.other]
skills = ["code-review"]
`)
	assertIncludes(t, command(t, root, "roles", "--verbose"), "backend, code-review")
	command(t, root, "load", "review")
	writeTestFile(t, root, "library/code-review/SKILL.md", "Updated\n")
	writeTestFile(t, root, "library/backend/SKILL.md", "Updated\n")
	for _, target := range []string{"one", "two"} {
		requireContents(t, root, target+"/code-review/SKILL.md", "Updated\n")
		requireContents(t, root, target+"/backend/SKILL.md", "Backend skill\n")
	}
	requireStatusVerification(t, root)
	requireUnchangedAfterError(t, root, "conflicting modes", "load", "review", "other")
	command(t, root, "unload")
}

func TestInstructionFilesAndRoleComposition(t *testing.T) {
	requireSymlinks(t)
	root := instructionProject(t, replaceSetting(t, fileConfig, `mode = "copy"`, `mode = "link"`))
	command(t, root, "load", "review")
	absent(t, root, overrideAgents)
	writeTestFile(t, root, folderAgents, "Live rules\n")
	requireContents(t, root, "library/_shared/AGENTS.md", "Live rules\n")
	command(t, root, "load", "extra")
	assertIncludes(t, readTestFile(t, root, overrideAgents), "Live rules", "Review rules")
	requireStatusVerification(t, root)
	writeTestFile(t, root, configFilename, fileConfig)
	command(t, root, "load", "review")
	absent(t, root, overrideAgents)
	writeTestFile(t, root, "library/_shared/AGENTS.md", "New source\n")
	requireContents(t, root, folderAgents, "Live rules\n")
	command(t, root, "load", "review")
	requireContents(t, root, folderAgents, "New source\n")
	command(t, root, "unload")
	for _, file := range []string{folderAgents, claudeFilename, overrideAgents, stateFilename} {
		absent(t, root, file)
	}
	requireContents(t, root, "library/_shared/AGENTS.md", "New source\n")
}

func TestCustomClaudeImport(t *testing.T) {
	root := instructionProject(t, fileConfig)
	const personal = "# Project\r\nMy own notes"
	writeTestFile(t, root, claudeFilename, personal)
	for range 2 {
		command(t, root, "load", "review")
		requireContents(t, root, claudeFilename, personal+"\r\n"+expectedImport(`@library/_shared/Claude\ rules.md`, "\r\n"))
	}
	writeTestFile(t, root, configFilename, replaceSetting(t, fileConfig, "Claude rules.md", "AGENTS.md"))
	command(t, root, "load", "review")
	expected := personal + "\r\n" + expectedImport("@library/_shared/AGENTS.md", "\r\n")
	requireContents(t, root, claudeFilename, expected)
	requireStatusVerification(t, root)
	writeTestFile(t, root, claudeFilename, strings.Replace(expected, "@library", "@other", 1))
	requireStatusVerification(t, root, verificationIssue{Path: claudeFilename, Kind: "invalid_claude_import", Severity: "error"})
	requireUnchangedAfterError(t, root, "malformed", "unload")
	writeTestFile(t, root, claudeFilename, expected)
	writeTestFile(t, root, configFilename, configWithClaudeMode(t, "copy"))
	requireUnchangedAfterError(t, root, "personal instructions", "load", "review")
	command(t, root, "unload")
	requireContents(t, root, claudeFilename, personal)
}

func configWithClaudeMode(t *testing.T, mode string) string {
	t.Helper()
	return replaceSetting(t, fileConfig, `mode = "import"`, `mode = "`+mode+`"`)
}

func TestClaudeSwitchWholeFileAndImport(t *testing.T) {
	modes := []string{"copy", "import", "link"}
	for _, from := range modes {
		for _, to := range modes {
			t.Run(from+" to "+to, func(t *testing.T) {
				if from == "link" || to == "link" {
					requireSymlinks(t)
				}
				root := instructionProject(t, configWithClaudeMode(t, from))
				command(t, root, "load", "review")
				writeTestFile(t, root, configFilename, configWithClaudeMode(t, to))
				command(t, root, "load", "review")
				info, err := os.Lstat(filepath.Join(root, claudeFilename))
				if err != nil || (info.Mode()&os.ModeSymlink != 0) != (to == "link") {
					t.Fatalf("unexpected CLAUDE.md mode: %v, %v", info, err)
				}
				want := "Claude rules\n"
				if to == "import" {
					want = expectedImport(`@library/_shared/Claude\ rules.md`, "\n")
				}
				requireContents(t, root, claudeFilename, want)
				requireStatusVerification(t, root)
				command(t, root, "unload")
				absent(t, root, claudeFilename)
				requireContents(t, root, "library/_shared/Claude rules.md", "Claude rules\n")
			})
		}
	}
}

func TestInstructionCopiesProtectLocalFiles(t *testing.T) {
	for _, file := range []string{folderAgents, claudeFilename} {
		t.Run(file, func(t *testing.T) {
			root := instructionProject(t, configWithClaudeMode(t, "copy"))
			writeTestFile(t, root, lockFilename, "")
			writeTestFile(t, root, file, "Personal\n")
			requireUnchangedAfterError(t, root, "already in use", "load", "review")
			if err := os.Remove(filepath.Join(root, file)); err != nil {
				t.Fatal(err)
			}
			command(t, root, "load", "review")
			writeTestFile(t, root, file, "Personal\n")
			requireUnchangedAfterError(t, root, "local changes", "load", "review")
			requireUnchangedAfterError(t, root, "local changes", "unload")
			requireStatusVerification(t, root, verificationIssue{Path: file, Kind: "changed_instructions", Severity: "error"})
		})
	}
}

func TestInvalidModes(t *testing.T) {
	for _, tc := range []struct{ config, want string }{
		{`defaults.mode = "import"`, "defaults.mode"},
		{`instructions.agents = {source = "a", mode = "import"}`, "instructions.agents.mode"},
		{`instructions.claude = {mode = "link"}`, "instructions.claude.source"},
		{`roles.review.agents = {source = "a", mode = "import"}`, "roles.review.agents.mode"},
		{`roles.review.claude = {mode = "copy"}`, "roles.review.claude.source"},
		{`roles.review.claude = {source = "../review.md"}`, "invalid library path"},
		{`roles.review.skills = [{name = "x", mode = "import"}]`, "mode must be"},
		{`roles.review.skills = [{name = "x", modes = "link"}]`, "unknown skill field"},
		{`roles.review.skills = [{mode = "link"}]`, "skill name"},
		{`roles.review.skills = [42]`, "skill name"},
		{`instructions.agents = {source = "../review.md"}`, "invalid library path"},
		{`agents_base = "a"
instructions.agents.source = "b"`, "either instructions.agents"},
		{`claude = true
instructions.claude.source = "b"`, "either instructions.claude"},
	} {
		t.Run(tc.config, func(t *testing.T) {
			root := instructionProject(t, "source = \"library\"\n"+tc.config+"\nroles.review.instructions = \"review.md\"\n")
			requireCommandError(t, root, tc.want, "load", "review")
		})
	}
}

func TestVerifyMissingImportAndUnloadWithoutLibrary(t *testing.T) {
	root := instructionProject(t, fileConfig)
	command(t, root, "load", "review")
	if err := os.Rename(filepath.Join(root, "library"), filepath.Join(root, "archive")); err != nil {
		t.Fatal(err)
	}
	requireStatusVerification(t, root, verificationIssue{Path: claudeFilename, Kind: "broken_claude_import", Severity: "error"})
	command(t, root, "unload")
	absent(t, root, claudeFilename)
	absent(t, root, folderAgents)
}

func TestRecoveryRestoresInstructionFiles(t *testing.T) {
	root := instructionProject(t, fileConfig)
	command(t, root, "load", "review")
	before := treeSnapshot(t, root)
	tx := openTestTransaction(t, root)
	state := readTestState(t, tx.root)
	if _, err := prepareUnloadInstructions(tx, state.Instructions); err != nil {
		t.Fatal(err)
	}
	installTestChanges(t, tx, len(tx.changes))
	absent(t, root, folderAgents)
	absent(t, root, claudeFilename)
	requireRecoveredTree(t, tx, before)
}

func TestInterruptedClaudeImportRestoresWholeFile(t *testing.T) {
	for _, mode := range []string{"copy", "link"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "link" {
				requireSymlinks(t)
			}
			root := instructionProject(t, configWithClaudeMode(t, mode))
			command(t, root, "load", "review")
			before := treeSnapshot(t, root)
			tx := openTestTransaction(t, root)
			previous := readTestState(t, tx.root)
			var next instructionState
			const line = `@library/_shared/Claude\ rules.md`
			input := itemSource{filepath.Join(tx.root.Name(), "library/_shared/Claude rules.md"), modeImport}
			if err := next.placeClaude(tx, previous.Instructions, input, false); err != nil {
				t.Fatal(err)
			}
			want := expectedImport(line, "\n")
			requireSingleStagedFile(t, tx, want)
			installTestChanges(t, tx, len(tx.changes))
			requireContents(t, root, claudeFilename, want)
			requireRecoveredTree(t, tx, before)
		})
	}
}

func TestDirectInstructionsRejectOverlappingPaths(t *testing.T) {
	root := instructionProject(t, fileConfig)
	writeTestFile(t, root, overrideAgents, "Manual override\n")
	requireCommandError(t, root, "would hide", "load", "review")
	requireContents(t, root, overrideAgents, "Manual override\n")
	absent(t, root, folderAgents)
	writeTestFile(t, root, configFilename, "target = 'CLAUDE.md'\n"+fileConfig)
	requireUnchangedAfterError(t, root, "overlaps", "load", "review")
}

func TestInstructionSourceMustStayInLibrary(t *testing.T) {
	requireSymlinks(t)
	root := instructionProject(t, replaceSetting(t, fileConfig, "AGENTS.md", "escape.md"))
	symlinkTest(t, filepath.Join(root, "review.md"), filepath.Join(root, "library/_shared/escape.md"))
	requireCommandError(t, root, "must stay within source", "load", "review")
	absent(t, root, folderAgents)
}

func TestClaudeFollowsDirectAgentsUntilRoleAddsInstructions(t *testing.T) {
	root := instructionProject(t, `source = "library"
claude = true
[instructions.agents]
source = "_shared/AGENTS.md"
mode = "copy"
[roles.review]
[roles.extra]
instructions = "review.md"
`)
	for _, role := range []string{"review", "extra", "review"} {
		command(t, root, "load", role)
		if role == "review" {
			absent(t, root, overrideAgents)
			assertIncludes(t, readTestFile(t, root, claudeFilename), "@AGENTS.md")
		} else {
			assertIncludes(t, readTestFile(t, root, overrideAgents), "Shared rules", "Review rules")
			requireContents(t, root, claudeFilename, claudeImportBlock)
		}
		requireStatusVerification(t, root)
	}
	command(t, root, "unload")
	absent(t, root, claudeFilename)
}

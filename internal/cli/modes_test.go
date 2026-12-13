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
	requireVerification(t, verifyStatusJSON(t, root, false)[0])
	requireUnchangedAfterError(t, root, "conflicting modes", "load", "review", "other")
	command(t, root, "unload")
}

func TestInstructionFilesAndRoleComposition(t *testing.T) {
	requireSymlinks(t)
	root := instructionProject(t, strings.Replace(fileConfig, "copy", "link", 1))
	command(t, root, "load", "review")
	absent(t, root, overrideAgents)
	writeTestFile(t, root, folderAgents, "Live rules\n")
	requireContents(t, root, "library/_shared/AGENTS.md", "Live rules\n")
	command(t, root, "load", "extra")
	assertIncludes(t, readTestFile(t, root, overrideAgents), "Live rules", "Review rules")
	requireVerification(t, verifyStatusJSON(t, root, false)[0])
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
		requireContents(t, root, claudeFilename, personal+"\r\n"+importBlock(`@library/_shared/Claude\ rules.md`, "\r\n"))
	}
	writeTestFile(t, root, configFilename, strings.Replace(fileConfig, "Claude rules.md", "AGENTS.md", 1))
	command(t, root, "load", "review")
	expected := personal + "\r\n" + importBlock("@library/_shared/AGENTS.md", "\r\n")
	requireContents(t, root, claudeFilename, expected)
	requireVerification(t, verifyStatusJSON(t, root, false)[0])
	writeTestFile(t, root, claudeFilename, strings.Replace(expected, "@library", "@other", 1))
	requireVerification(t, verifyStatusJSON(t, root, true)[0], verificationIssue{Path: claudeFilename, Kind: "invalid_claude_import", Severity: "error"})
	requireUnchangedAfterError(t, root, "malformed", "unload")
	writeTestFile(t, root, claudeFilename, expected)
	writeTestFile(t, root, configFilename, strings.Replace(fileConfig, "import", "copy", 1))
	requireUnchangedAfterError(t, root, "personal instructions", "load", "review")
	command(t, root, "unload")
	requireContents(t, root, claudeFilename, personal)
}

func TestClaudeSwitchWholeFileAndImport(t *testing.T) {
	requireSymlinks(t)
	root := instructionProject(t, fileConfig)
	for _, mode := range []string{"import", "link", "copy", "import", "copy", "link", "import"} {
		writeTestFile(t, root, configFilename, strings.Replace(fileConfig, "import", mode, 1))
		command(t, root, "load", "review")
		info, err := os.Lstat(filepath.Join(root, claudeFilename))
		if err != nil || (info.Mode()&os.ModeSymlink != 0) != (mode == "link") {
			t.Fatalf("mode %q: %v, %v", mode, info, err)
		}
		if mode == modeImport {
			assertIncludes(t, readTestFile(t, root, claudeFilename), `@library/_shared/Claude\ rules.md`)
		} else {
			requireContents(t, root, claudeFilename, "Claude rules\n")
		}
		requireVerification(t, verifyStatusJSON(t, root, false)[0])
	}
	command(t, root, "unload")
	absent(t, root, claudeFilename)
	requireContents(t, root, "library/_shared/Claude rules.md", "Claude rules\n")
}

func TestInstructionCopiesProtectLocalFiles(t *testing.T) {
	for _, file := range []string{folderAgents, claudeFilename} {
		t.Run(file, func(t *testing.T) {
			root := instructionProject(t, strings.Replace(fileConfig, "import", "copy", 1))
			command(t, root, "unload")
			writeTestFile(t, root, file, "Personal\n")
			requireUnchangedAfterError(t, root, "already in use", "load", "review")
			if err := os.Remove(filepath.Join(root, file)); err != nil {
				t.Fatal(err)
			}
			command(t, root, "load", "review")
			writeTestFile(t, root, file, "Personal\n")
			requireUnchangedAfterError(t, root, "local changes", "load", "review")
			requireUnchangedAfterError(t, root, "local changes", "unload")
			requireVerification(t, verifyStatusJSON(t, root, true)[0], verificationIssue{Path: file, Kind: "changed_instructions", Severity: "error"})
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
	requireVerification(t, verifyStatusJSON(t, root, true)[0], verificationIssue{Path: claudeFilename, Kind: "broken_claude_import", Severity: "error"})
	command(t, root, "unload")
	absent(t, root, claudeFilename)
	absent(t, root, folderAgents)
}

func TestRecoveryRestoresInstructionFiles(t *testing.T) {
	root := instructionProject(t, fileConfig)
	command(t, root, "load", "review")
	before := treeSnapshot(t, root)
	tx := openTestTransaction(t, root)
	state, err := readState(tx.root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prepareUnloadInstructions(tx, state.Instructions); err != nil {
		t.Fatal(err)
	}
	installTestChanges(t, tx, len(tx.changes))
	absent(t, root, folderAgents)
	absent(t, root, claudeFilename)
	if err := recoverTransaction(tx.root); err != nil {
		t.Fatal(err)
	}
	requireTreeUnchanged(t, root, before)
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
	root := instructionProject(t, strings.Replace(fileConfig, "AGENTS.md", "escape.md", 1))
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
		requireVerification(t, verifyStatusJSON(t, root, false)[0])
	}
	command(t, root, "unload")
	absent(t, root, claudeFilename)
}

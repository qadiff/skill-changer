package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStatusVerifyCopiedSkills(t *testing.T) {
	root := testProject(t)
	requireStatusVerification(t, root)
	command(t, root, "load", "review")
	requireStatusVerification(t, root)

	writeTestFile(t, root, ".skill/backend/references/notes.md", "Local edit\n")
	removeTestFile(t, root, ".skill/review-checklist.md")
	writeTestFile(t, root, ".skill/unmanaged/SKILL.md", "Unmanaged\n")
	writeTestFile(t, root, configFilename, "configuration changed after load")
	before := treeSnapshot(t, root)
	requireStatusVerification(t, root,
		verificationError(".skill/backend", "changed_skill"),
		verificationError(".skill/review-checklist.md", "missing_skill"))
	requireTreeUnchanged(t, root, before)

	out := command(t, root, "status", "--json")
	assertIncludes(t, out, "review-checklist.md")
	assertExcludes(t, out, "verification", "unmanaged")
}

func TestStatusVerifySkillPermissions(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "backend")
	toggleGroupWrite(t, filepath.Join(root, ".skill/backend/SKILL.md"))
	requireStatusVerification(t, root,
		verificationError(".skill/backend", "changed_skill"))
}

func TestStatusVerifyChecksEachTarget(t *testing.T) {
	root := testProjectWithConfig(t, multiTargetTestConfig)
	command(t, root, "load", "backend")
	if err := os.RemoveAll(filepath.Join(root, ".claude/skills/backend")); err != nil {
		t.Fatal(err)
	}
	row := requireStatusVerification(t, root,
		verificationError(".claude/skills/backend", "missing_skill"))
	if !slices.Equal(row.Skills, []string{"backend"}) {
		t.Fatalf("unexpected skills %v", row.Skills)
	}
}

func TestStatusVerifyLinks(t *testing.T) {
	requireSymlinks(t)
	root := testProjectWithConfig(t, defaultTestConfig)
	command(t, root, "load", "review")
	requireStatusVerification(t, root)
	// Links continue to provide changes made in the library.
	writeTestFile(t, root, "library/backend/SKILL.md", "Updated in the library\n")
	requireStatusVerification(t, root)

	for _, path := range []string{"library/backend", ".skill/code-review", ".skill/review-checklist.md"} {
		if err := os.RemoveAll(filepath.Join(root, path)); err != nil {
			t.Fatal(err)
		}
	}
	unexpected := filepath.Join(t.TempDir(), "unrelated.md")
	writeTestFile(t, filepath.Dir(unexpected), filepath.Base(unexpected), "Unrelated file\n")
	symlinkTest(t, unexpected, filepath.Join(root, ".skill/review-checklist.md"))
	requireStatusVerification(t, root,
		verificationError(".skill/backend", "broken_link"),
		verificationError(".skill/code-review", "missing_skill"),
		verificationError(".skill/review-checklist.md", "wrong_link"))
}

func TestStatusVerifyRoleLinksRequireFiles(t *testing.T) {
	requireSymlinks(t)
	root := configOnlyProject(t, "[roles.review]\n")
	writeTestFile(t, root, ".skill-changer/review/AGENTS.md", "Codex\n")
	writeTestFile(t, root, ".skill-changer/review/CLAUDE.md", "Claude\n")
	command(t, root, "load", "review")
	requireStatusVerification(t, root)

	// Keep the recorded target path, but replace the instruction file with a directory.
	removeTestFile(t, root, ".skill-changer/review/AGENTS.md")
	writeTestFile(t, root, ".skill-changer/review/AGENTS.md/notes.md", "Notes\n")
	removeTestFile(t, root, claudeFilename)
	writeTestFile(t, root, claudeFilename, "Claude\n")
	requireStatusVerification(t, root,
		verificationError(folderAgents, "broken_link"),
		verificationError(claudeFilename, "wrong_link"))
}

func TestStatusVerifyDetectsOverrideHidingManagedAgents(t *testing.T) {
	root := instructionProject(t, fileConfig)
	command(t, root, "load", "extra")
	assertIncludes(t, readTestFile(t, root, overrideAgents), "Review rules")
	requireStatusVerification(t, root)
	command(t, root, "load", "review")
	writeTestFile(t, root, overrideAgents, "")
	requireStatusVerification(t, root)
	writeTestFile(t, root, overrideAgents, "Local override\n")
	requireStatusVerification(t, root, verificationError(overrideAgents, "hiding_instructions"))
	requireUnchangedAfterError(t, root, "would hide", "load", "review")
	command(t, root, "unload")
	requireStatusVerification(t, root)
}

func TestStatusVerifyRejectsSymlinkedParents(t *testing.T) {
	requireSymlinks(t)
	for _, tc := range []struct{ name, config, parent, kind string }{
		{"managed destination", testConfig, ".skill", "unverifiable_skill"},
		{"recorded link source", defaultTestConfig, "library", "unverifiable_link"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testProjectWithConfig(t, tc.config)
			command(t, root, "load", "backend")
			path := filepath.Join(root, tc.parent)
			relocated := filepath.Join(t.TempDir(), "relocated")
			if err := os.Rename(path, relocated); err != nil {
				t.Fatal(err)
			}
			symlinkTest(t, relocated, path)
			requireStatusVerification(t, root,
				verificationError(".skill/backend", tc.kind))
		})
	}
}

func TestStatusVerifyManagedInstructions(t *testing.T) {
	root := testProjectWithConfig(t, "claude = true\n"+testConfig)
	command(t, root, "load", "review")
	override := readTestFile(t, root, overrideAgents)
	writeTestFile(t, root, overrideAgents, "\ufeff"+strings.ReplaceAll(strings.TrimSuffix(override, "\n"), "\n", "\r\n"))
	writeTestFile(t, root, claudeFilename, "My notes\r\n"+claudeImportBlockCRLF)
	requireStatusVerification(t, root)

	writeTestFile(t, root, overrideAgents, replaceOnce(t, override, "Report review findings.", "Local review instructions."))
	report := commandResult(t, root, errVerificationFailed, "status", "--verify", "--json")
	requireJSON(t, report, fmt.Sprintf(`[{
		"worktree":%q,"roles":["review"],"skills":["backend","code-review","review-checklist.md"],
		"target":".skill","targets":[".skill"],
		"verification":{"ok":false,"issues":[{
			"path":"AGENTS.override.md","kind":"modified_instructions","severity":"advisory",
			"message":"Generated instructions differ from the applied state. Review the local edits"
		}]}
	}]`, root))
	out := commandResult(t, root, errVerificationFailed, "status", "--verify")
	assertIncludes(t, out, "WORKTREE", "Verification found discrepancies", "[advisory] "+overrideAgents)

	writeTestFile(t, root, overrideAgents, override+endMarker+"\n")
	writeTestFile(t, root, claudeFilename, claudeImportBegin+"\n")
	requireStatusVerification(t, root,
		verificationError(overrideAgents, "invalid_instructions"),
		verificationError(claudeFilename, "invalid_claude_import"))

	removeTestFile(t, root, overrideAgents)
	writeTestFile(t, root, claudeFilename, "My notes\n")
	requireStatusVerification(t, root,
		verificationError(overrideAgents, "missing_instructions"),
		verificationError(claudeFilename, "missing_claude_import"))
}

func TestStatusVerifyUnavailableInstructionFiles(t *testing.T) {
	root := testProjectWithConfig(t, "claude = true\n"+testConfig)
	command(t, root, "load", "review")
	removeTestFile(t, root, claudeFilename)
	requireStatusVerification(t, root, verificationError(claudeFilename, "missing_claude_import"))

	removeTestFile(t, root, overrideAgents)
	for _, path := range []string{overrideAgents, claudeFilename} {
		writeTestFile(t, root, path+"/notes.md", "Personal notes\n")
	}
	requireStatusVerification(t, root,
		verificationError(overrideAgents, "unverifiable_instructions"),
		verificationError(claudeFilename, "unverifiable_claude_import"))
}

func TestStatusVerifyInstructionsOwnership(t *testing.T) {
	root := testProjectWithConfig(t, "claude = true\n"+testConfig)
	writeTestFile(t, root, claudeFilename, claudeImportLine+"\n")
	command(t, root, "load", "review")
	writeTestFile(t, root, claudeFilename, "My notes\n")
	requireStatusVerification(t, root)

	editOverride(t, root, "Report review findings.", "Local review instructions.")
	editOverride(t, root, "Keep examples current.", "Local common instructions.")
	command(t, root, "unload")
	saved := readTestState(t, openTestRoot(t, root)).Instructions
	assertIncludes(t, saved.Sections["review"].Applied, "Local review instructions.")
	assertIncludes(t, saved.Sections[""].Applied, "Local common instructions.")
	absent(t, root, overrideAgents)
	requireStatusVerification(t, root)
}

func TestStatusVerifyUsesAppliedOverrideDigest(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "review")
	editOverride(t, root, "Report review findings.", "Local review instructions.")
	config := replaceOnce(t, testConfig, "instructions = \"instructions/review.md\"\n", "")
	writeTestFile(t, root, configFilename, config)
	command(t, root, "load", "review")

	assertIncludes(t, readTestFile(t, root, stateFilename), "Local review instructions.")
	override := readTestFile(t, root, overrideAgents)
	assertExcludes(t, override, "Local review instructions.")
	requireStatusVerification(t, root)
	writeTestFile(t, root, overrideAgents, replaceOnce(t, override, "Keep examples current.", "Local common instructions."))
	requireStatusVerification(t, root,
		verificationIssue{Path: overrideAgents, Kind: "modified_instructions", Severity: "advisory"})
}

func TestStatusVerifyLegacyInstructions(t *testing.T) {
	// Older states omit override_digest. A role may have no section (backend)
	// and an inactive role may still have saved edits (other).
	const sections = `{"":{"applied":"Shared rules.\n"},"review":{"applied":"Review.\n"},"other":{"applied":"Inactive.\n"}}`
	const document = `<!-- skill-changer:generated-v1 -->

<!-- skill-changer:common -->
Shared rules.
<!-- skill-changer:end -->

<!-- skill-changer:role cmV2aWV3 -->
Review.
<!-- skill-changer:end -->
`
	root := configOnlyProject(t, testConfig)
	writeTestFile(t, root, stateFilename, `{"version":1,"target":".skill","roles":["review","backend"],"instructions":{"sections":`+sections+`}}`)
	writeTestFile(t, root, overrideAgents, document)
	requireStatusVerification(t, root)
	writeTestFile(t, root, overrideAgents, "Handwritten instructions.\n")
	requireStatusVerification(t, root, verificationError(overrideAgents, "invalid_instructions"))
	removeTestFile(t, root, overrideAgents)
	requireStatusVerification(t, root, verificationError(overrideAgents, "missing_instructions"))

	writeTestFile(t, root, stateFilename, `{"version":1,"instructions":{"sections":`+sections+`}}`)
	requireStatusVerification(t, root)
}

func TestStatusVerifyAllWorktrees(t *testing.T) {
	root := gitTestProject(t)
	linked := filepath.Join(t.TempDir(), "linked")
	command(t, root, "worktree", "add", "--role", "review", "--detach", linked)
	command(t, root, "load", "backend")
	if err := os.RemoveAll(filepath.Join(linked, ".skill/code-review")); err != nil {
		t.Fatal(err)
	}

	rows := decodeTestJSON[[]worktreeStatus](t, commandResult(t, root, errVerificationFailed, "status", "--verify", "--json", "--all"))
	if len(rows) != 2 {
		t.Fatalf("status --all returned %d rows, want 2", len(rows))
	}
	clean, changed := rows[0], rows[1]
	if filepath.Base(clean.Worktree) == "linked" {
		clean, changed = changed, clean
	}
	if !slices.Equal(clean.Roles, []string{"backend"}) || !slices.Equal(changed.Roles, []string{"review"}) {
		t.Fatalf("unexpected roles %v and %v", clean.Roles, changed.Roles)
	}
	requireVerification(t, clean)
	requireVerification(t, changed,
		verificationError(".skill/code-review", "missing_skill"))
}

func requireStatusVerification(t *testing.T, root string, want ...verificationIssue) worktreeStatus {
	t.Helper()
	var wantErr error
	if len(want) != 0 {
		wantErr = errVerificationFailed
	}
	row := singleStatus(t, commandResult(t, root, wantErr, "status", "--verify", "--json"))
	requireVerification(t, row, want...)
	return row
}

func verificationError(path, kind string) verificationIssue {
	return verificationIssue{Path: path, Kind: kind, Severity: "error"}
}

func requireVerification(t *testing.T, row worktreeStatus, want ...verificationIssue) {
	t.Helper()
	v := row.Verification
	if v == nil || v.Issues == nil || v.OK != (len(want) == 0) || len(v.Issues) != len(want) {
		t.Fatalf("%s verification = %+v, want issues %v", row.Worktree, v, want)
	}
	for i, issue := range v.Issues {
		if issue.Message == "" {
			t.Errorf("issue %+v has no message", issue)
		}
		issue.Message = ""
		expected := want[i]
		expected.Path = filepath.FromSlash(expected.Path)
		if issue != expected {
			t.Errorf("issue = %+v, want %+v", issue, expected)
		}
	}
}

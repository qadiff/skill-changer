package cli

import (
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
		verificationIssue{Path: ".skill/backend", Kind: "changed_skill", Severity: "error"},
		verificationIssue{Path: ".skill/review-checklist.md", Kind: "missing_skill", Severity: "error"})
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
		verificationIssue{Path: ".skill/backend", Kind: "changed_skill", Severity: "error"})
}

func TestStatusVerifyChecksEachTarget(t *testing.T) {
	root := testProjectWithConfig(t, multiTargetTestConfig)
	command(t, root, "load", "backend")
	if err := os.RemoveAll(filepath.Join(root, ".claude/skills/backend")); err != nil {
		t.Fatal(err)
	}
	row := requireStatusVerification(t, root,
		verificationIssue{Path: ".claude/skills/backend", Kind: "missing_skill", Severity: "error"})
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
		verificationIssue{Path: ".skill/backend", Kind: "broken_link", Severity: "error"},
		verificationIssue{Path: ".skill/code-review", Kind: "missing_skill", Severity: "error"},
		verificationIssue{Path: ".skill/review-checklist.md", Kind: "wrong_link", Severity: "error"})
}

func TestStatusVerifyRoleLinksRequireFiles(t *testing.T) {
	requireSymlinks(t)
	root := t.TempDir()
	writeTestFile(t, root, configFilename, "[roles.review]\n")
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
		verificationIssue{Path: folderAgents, Kind: "broken_link", Severity: "error"},
		verificationIssue{Path: claudeFilename, Kind: "wrong_link", Severity: "error"})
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
				verificationIssue{Path: ".skill/backend", Kind: tc.kind, Severity: "error"})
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

	writeTestFile(t, root, overrideAgents, strings.Replace(override, "Report review findings.", "Local review instructions.", 1))
	requireStatusVerification(t, root,
		verificationIssue{Path: overrideAgents, Kind: "modified_instructions", Severity: "advisory"})
	var stdout, stderr strings.Builder
	err := run(root, []string{"status", "--verify"}, &stdout, &stderr, "")
	if err == nil || stderr.Len() != 0 {
		t.Fatalf("status --verify error = %v, stderr = %q", err, stderr.String())
	}
	assertIncludes(t, stdout.String(), "WORKTREE", "Verification found discrepancies", "[advisory] "+overrideAgents)

	writeTestFile(t, root, overrideAgents, override+endMarker+"\n")
	writeTestFile(t, root, claudeFilename, claudeImportBegin+"\n")
	requireStatusVerification(t, root,
		verificationIssue{Path: overrideAgents, Kind: "invalid_instructions", Severity: "error"},
		verificationIssue{Path: claudeFilename, Kind: "invalid_claude_import", Severity: "error"})

	removeTestFile(t, root, overrideAgents)
	writeTestFile(t, root, claudeFilename, "My notes\n")
	requireStatusVerification(t, root,
		verificationIssue{Path: overrideAgents, Kind: "missing_instructions", Severity: "error"},
		verificationIssue{Path: claudeFilename, Kind: "missing_claude_import", Severity: "error"})
}

func TestStatusVerifyInstructionsOwnership(t *testing.T) {
	root := testProjectWithConfig(t, "claude = true\n"+testConfig)
	writeTestFile(t, root, claudeFilename, claudeImportLine+"\n")
	command(t, root, "load", "review")
	writeTestFile(t, root, claudeFilename, "My notes\n")
	requireStatusVerification(t, root)

	override := readTestFile(t, root, overrideAgents)
	override = strings.NewReplacer(
		"Report review findings.", "Local review instructions.",
		"Keep examples current.", "Local common instructions.",
	).Replace(override)
	writeTestFile(t, root, overrideAgents, override)
	command(t, root, "unload")
	assertIncludes(t, readTestFile(t, root, stateFilename), "Local review instructions.", "Local common instructions.")
	absent(t, root, overrideAgents)
	requireStatusVerification(t, root)
}

func TestStatusVerifyUsesAppliedOverrideDigest(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "review")
	override := readTestFile(t, root, overrideAgents)
	writeTestFile(t, root, overrideAgents, strings.Replace(override, "Report review findings.", "Local review instructions.", 1))
	config := replaceSetting(t, testConfig, "instructions = \"instructions/review.md\"\n", "")
	writeTestFile(t, root, configFilename, config)
	command(t, root, "load", "review")

	assertIncludes(t, readTestFile(t, root, stateFilename), "Local review instructions.")
	override = readTestFile(t, root, overrideAgents)
	assertExcludes(t, override, "Local review instructions.")
	requireStatusVerification(t, root)
	writeTestFile(t, root, overrideAgents, strings.Replace(override, "Keep examples current.", "Local common instructions.", 1))
	requireStatusVerification(t, root,
		verificationIssue{Path: overrideAgents, Kind: "modified_instructions", Severity: "advisory"})
}

func TestStatusVerifyLegacyInstructions(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "review")
	state := readTestState(t, openTestRoot(t, root))
	state.Instructions.OverrideDigest = nil
	data, err := marshalJSONFile(state)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, root, stateFilename, string(data))
	requireStatusVerification(t, root)
	removeTestFile(t, root, overrideAgents)
	requireStatusVerification(t, root,
		verificationIssue{Path: overrideAgents, Kind: "missing_instructions", Severity: "error"})
}

func TestStatusVerifyAllWorktrees(t *testing.T) {
	root := gitTestProject(t)
	linked := filepath.Join(t.TempDir(), "linked")
	command(t, root, "worktree", "add", "--role", "review", "--detach", linked)
	command(t, root, "load", "backend")
	if err := os.RemoveAll(filepath.Join(linked, ".skill/code-review")); err != nil {
		t.Fatal(err)
	}

	rows := verifyStatusJSON(t, root, true, "--all")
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
		verificationIssue{Path: ".skill/code-review", Kind: "missing_skill", Severity: "error"})
}

func requireStatusVerification(t *testing.T, root string, want ...verificationIssue) worktreeStatus {
	t.Helper()
	rows := verifyStatusJSON(t, root, len(want) != 0)
	if len(rows) != 1 {
		t.Fatalf("expected one worktree, got %d", len(rows))
	}
	requireVerification(t, rows[0], want...)
	return rows[0]
}

func verifyStatusJSON(t *testing.T, root string, wantError bool, args ...string) []worktreeStatus {
	t.Helper()
	var out, stderr strings.Builder
	err := run(root, append([]string{"status", "--verify", "--json"}, args...), &out, &stderr, "")
	if (err != nil) != wantError || stderr.Len() != 0 {
		t.Fatalf("status --verify --json %v error = %v, stderr = %q", args, err, stderr.String())
	}
	rows := decodeRows[worktreeStatus](t, out.String())
	if len(rows) == 0 {
		t.Fatal("status --verify --json returned no worktrees")
	}
	return rows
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

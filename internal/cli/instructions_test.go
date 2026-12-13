package cli

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestGeneratedInstructionsRoundTrip(t *testing.T) {
	const common = "Common guidance.\n"
	const implementation = "Implementation guidance.\n\nSecond paragraph.\n"
	sections := map[string]instructionSection{
		"":       {Applied: common},
		"実装":     {Applied: implementation},
		"review": {Applied: ""},
		"old":    {Applied: "An inactive role.\n"},
	}
	document := renderInstructions(sections, []string{"", "実装", "review"})
	const wantDocument = generatedHeader + "\n\n" +
		commonMarker + "\n" + common + endMarker + "\n\n" +
		roleMarker + "5a6f6KOF" + markerSuffix + "\n" + implementation + endMarker + "\n\n" +
		roleMarker + "cmV2aWV3" + markerSuffix + "\n" + endMarker + "\n"
	if document != wantDocument {
		t.Fatalf("rendered instructions = %q, want %q", document, wantDocument)
	}
	document += "\nLocal note outside a section."
	got, err := parseInstructions(document)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"":       common + "\nLocal note outside a section.\n",
		"実装":     implementation,
		"review": "",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("sections = %q, want %q", got, want)
	}
}

func TestParseInstructionsRejectsMalformedSections(t *testing.T) {
	const common = commonMarker + "\n" + endMarker + "\n"
	for _, tc := range []struct{ name, body, message string }{
		{"unexpected end", endMarker, "unexpected end of instruction section"},
		{"nested common", commonMarker + "\n" + common, "nested instruction sections"},
		{"duplicate common", common + common, "duplicate instruction section"},
		{"missing end", commonMarker, "unterminated instruction section"},
		{"malformed role name", roleMarker + "??? -->", "invalid role section marker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseInstructions(generatedHeader + "\n" + tc.body)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("parse error = %v, want %q", err, tc.message)
			}
		})
	}
}

func TestNormalizeMarkdown(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"empty", "", ""},
		{"BOM and CRLF", "\ufeff# Header\r\n\r\n日本語", "# Header\n\n日本語\n"},
		{"existing final newline", "# Header\n", "# Header\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeMarkdown("guide.md", []byte(tc.input))
			if err != nil || got != tc.want {
				t.Fatalf("normalized text = %q (%v), want %q", got, err, tc.want)
			}
		})
	}
	for _, input := range []string{"\xff", "text\x00"} {
		if _, err := normalizeMarkdown("guide.md", []byte(input)); err == nil || err.Error() != "guide.md: instructions must be UTF-8 text" {
			t.Errorf("normalize %q: unexpected error %v", input, err)
		}
	}
}

func TestInstructionsMergeOverlapAndScopeRoleEdits(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "review")
	current := readTestFile(t, root, overrideAgents)
	writeTestFile(t, root, overrideAgents, strings.Replace(current, "Report review findings.", "Report review findings with evidence.", 1))
	writeTestFile(t, root, "instructions/common.md", "# Common\n\nRun npm run verify.\n\nKeep examples current.\n\nUse updated tools.\n")
	out := command(t, root, "load", "implement")
	assertIncludes(t, out, "Kept worktree changes in folder AGENTS.md")
	implementation := readTestFile(t, root, overrideAgents)
	assertIncludes(t, implementation, "Run pnpm test.", "Use updated tools.", "Implement the change.")
	assertExcludes(t, implementation, "Run npm run verify.", "Report review findings")
	command(t, root, "load", "review")
	review := readTestFile(t, root, overrideAgents)
	assertIncludes(t, review, "Report review findings with evidence.", "Use updated tools.")
	assertExcludes(t, review, "Implement the change.")
}

func TestLoadAndUnloadPreserveHandwrittenOverride(t *testing.T) {
	root := testProject(t)
	writeTestFile(t, root, overrideAgents, "Handwritten override\n")
	assertIncludes(t, command(t, root, "unload"), "Nothing loaded")
	requireContents(t, root, overrideAgents, "Handwritten override\n")
	absent(t, root, stateFilename)
	requireUnchangedAfterError(t, root, "instruction destination is already in use", "load", "review")
}

func TestLoadRebuildsAnInheritedGeneratedOverride(t *testing.T) {
	original := testProject(t)
	inherited := testProject(t)
	command(t, original, "load", "review")
	writeTestFile(t, inherited, overrideAgents, readTestFile(t, original, overrideAgents))

	command(t, inherited, "load", "implement", "backend")
	guidance := readTestFile(t, inherited, overrideAgents)
	assertIncludes(t, guidance, "Implement the change.", "Run pnpm test.")
	assertExcludes(t, guidance, "Report review findings.")
	assertIncludes(t, readTestFile(t, original, overrideAgents), "Report review findings.")
}

func TestUnloadRecoversInstructionsWithoutState(t *testing.T) {
	original := testProject(t)
	command(t, original, "load", "review")
	guidance := readTestFile(t, original, overrideAgents)

	root := testProject(t)
	writeTestFile(t, root, claudeFilename, "Personal instructions.\n"+claudeImportBlock)
	edited := strings.Replace(guidance, "Report review findings.", "Cite evidence.", 1)
	writeTestFile(t, root, overrideAgents, edited+"\nLocal note.\n")

	command(t, root, "unload")
	absent(t, root, overrideAgents)
	requireContents(t, root, claudeFilename, "Personal instructions.\n")
	assertIncludes(t, command(t, root, "unload"), "Nothing loaded")

	command(t, root, "load", "implement")
	implementation := readTestFile(t, root, overrideAgents)
	assertIncludes(t, implementation, "Local note.", "Implement the change.")
	assertExcludes(t, implementation, "Cite evidence.")
	command(t, root, "load", "review")
	assertIncludes(t, readTestFile(t, root, overrideAgents), "Local note.", "Cite evidence.")
}

func TestUnloadLeavesInheritedClaudeSymlinkAlone(t *testing.T) {
	root := testProject(t)
	writeTestFile(t, root, overrideAgents, generatedHeader+"\n"+commonMarker+"\nLocal note.\n"+endMarker+"\n")
	writeTestFile(t, root, "personal.md", claudeImportBlock)
	symlinkTest(t, "personal.md", filepath.Join(root, claudeFilename))

	command(t, root, "unload")
	absent(t, root, overrideAgents)
	requireContents(t, root, "personal.md", claudeImportBlock)
	if target, err := os.Readlink(filepath.Join(root, claudeFilename)); err != nil || target != "personal.md" {
		t.Fatalf("expected original CLAUDE.md link, got %q, %v", target, err)
	}
}

func TestLoadAndUnloadRejectMalformedInheritedOverride(t *testing.T) {
	root := testProject(t)
	writeTestFile(t, root, lockFilename, "")
	writeTestFile(t, root, overrideAgents, generatedHeader+"\n"+commonMarker+"\nLocal note.\n")
	writeTestFile(t, root, claudeFilename, claudeImportBlock)
	requireUnchangedAfterError(t, root, "unterminated instruction section", "load", "review")
	requireUnchangedAfterError(t, root, "unterminated instruction section", "unload")
}

func TestUnloadKeepsOverrideEditedBeforeStaging(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "review")
	tx := openTestTransaction(t, root)
	state, err := readState(tx.root)
	if err != nil {
		t.Fatal(err)
	}
	override, err := readInstructionOverride(tx.root, state.Instructions)
	if err != nil {
		t.Fatal(err)
	}
	edited := override.text + "Saved after reading.\n"
	writeTestFile(t, root, overrideAgents, edited)
	if err := override.stage(tx, ""); err != nil {
		t.Fatal(err)
	}
	if err := tx.commit(); !errors.Is(err, errDestinationChanged) {
		t.Fatalf("commit returned %v", err)
	}
	requireContents(t, root, overrideAgents, edited)
}

func TestLoadCombinesRuleDirectoryAndClaudeImport(t *testing.T) {
	root := testProject(t)
	cfg := strings.Replace(testConfig, `agents_base = "instructions/common.md"`, `agents_base = "rules"
claude = true`, 1)
	writeTestFile(t, root, configFilename, cfg)
	writeTestFile(t, root, "rules/AGENTS.md", "Shared overview.\n")
	writeTestFile(t, root, "rules/00-core.md", "Shared core.\n")
	writeTestFile(t, root, "rules/other.md", "Shared architecture.\n")
	writeTestFile(t, root, "rules/notes.txt", "A non-Markdown fragment.\n")
	writeTestFile(t, root, "rules/nested/notes.md", "A nested fragment.\n")
	writeTestFile(t, root, folderAgents, "Project-specific notes.\n")
	const claudeNotes = "# Claude guidance\r\nClaude-specific notes."
	writeTestFile(t, root, claudeFilename, claudeNotes)

	command(t, root, "load", "review")
	guidance := readTestFile(t, root, overrideAgents)
	assertExcludes(t, guidance, "A non-Markdown fragment.", "A nested fragment.")
	// Shared fragments, the local file, and the role are independent inputs.
	for _, section := range []string{"Shared overview.", "Shared core.", "Shared architecture.",
		"Project-specific notes.", "Report review findings."} {
		_, remaining, ok := strings.Cut(guidance, section)
		if !ok {
			t.Fatalf("missing or out-of-order section %q", section)
		}
		guidance = remaining
	}
	requireContents(t, root, claudeFilename, claudeNotes+"\r\n"+claudeImportBlockCRLF)
	command(t, root, "load", "implement")
	assertExcludes(t, readTestFile(t, root, overrideAgents), "Report review findings.")
	requireContents(t, root, claudeFilename, claudeNotes+"\r\n"+claudeImportBlockCRLF)

	writeTestFile(t, root, configFilename, strings.Replace(cfg, "claude = true", "claude = false", 1))
	command(t, root, "load", "implement")
	requireContents(t, root, claudeFilename, claudeNotes)
}

func TestLoadPreservesOverridePermissionsWhenSwitchingRoles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions are required")
	}
	root := testProject(t)
	command(t, root, "load", "review")
	path := filepath.Join(root, overrideAgents)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}

	command(t, root, "load", "implement")
	assertIncludes(t, readTestFile(t, root, overrideAgents), "Implement the change.")
	requireFilePermissions(t, path, 0o600)
}

func TestInstructionMergeReusesSharedFilesWithinOneLoad(t *testing.T) {
	path := t.TempDir()
	writeTestFile(t, path, "rules/shared.md", "Original instructions.\n")
	root := openTestRoot(t, path)
	merge := instructionMerge{root: root}
	common, err := merge.source("rules", true)
	if err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, path, "rules/shared.md", "Updated instructions.\n")
	role, err := merge.source("./rules/shared.md", false)
	if err != nil {
		t.Fatal(err)
	}
	if role.text != common.text || common.text != "Original instructions.\n" {
		t.Fatalf("common and role used different input: %q, %q", common.text, role.text)
	}
}

func TestLoadRejectsGeneratedClaudeFileAsInstructionSource(t *testing.T) {
	for _, tc := range []struct{ name, source, context string }{
		{"shared instructions", "instructions/common.md", "agents_base"},
		{"role instructions", "instructions/review.md", `role "review" instructions`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testProject(t)
			cfg := "claude = true\n" + strings.Replace(testConfig, tc.source, claudeFilename, 1)
			writeTestFile(t, root, configFilename, cfg)
			writeTestFile(t, root, claudeFilename, "Local guidance.\n")

			requireCommandError(t, root, tc.context+": instruction source overlaps generated files", "load", "review")
			requireContents(t, root, claudeFilename, "Local guidance.\n")
			absent(t, root, overrideAgents)
			absent(t, root, stateFilename)
		})
	}
}

func TestLoadRequiresRoleInstructionsToBeAFile(t *testing.T) {
	root := testProject(t)
	cfg := strings.NewReplacer(
		"instructions/common.md", "instructions",
		"instructions/review.md", "instructions",
	).Replace(testConfig)
	writeTestFile(t, root, configFilename, cfg)
	requireCommandError(t, root, `role "review" instructions: expected a regular instruction file`, "load", "review")
	absent(t, root, overrideAgents)
	absent(t, root, stateFilename)
}

func TestLoadAndUnloadRejectInvalidOverride(t *testing.T) {
	for _, tc := range []struct{ name, old, replacement, message string }{
		{"unclosed role marker", "cmV2aWV3 -->", "cmV2aWV3", "invalid role section marker"},
		{"unknown role section", "cmV2aWV3 -->", "dW5rbm93bg -->", `unexpected instruction section "unknown"`},
		{"invalid UTF-8", "Report review findings.", "\xff", "instructions must be UTF-8 text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testProject(t)
			command(t, root, "load", "review")
			current := readTestFile(t, root, overrideAgents)
			writeTestFile(t, root, overrideAgents, strings.Replace(current, tc.old, tc.replacement, 1))

			requireUnchangedAfterError(t, root, tc.message, "load", "implement")
			requireUnchangedAfterError(t, root, tc.message, "unload")
		})
	}
}

func TestLoadRecoversEditedSectionsWhenStateIsLost(t *testing.T) {
	for _, firstRole := range []string{"review", "implement"} {
		t.Run(firstRole, func(t *testing.T) {
			root := testProjectWithConfig(t, `source = "library"
[roles.review]
instructions = "instructions/review.md"
[roles.implement]
instructions = "instructions/implement.md"
`)
			command(t, root, "load", "review")
			override := readTestFile(t, root, overrideAgents)
			edited := strings.Replace(override, "Report review findings.", "Cite evidence.", 1)
			writeTestFile(t, root, overrideAgents, edited+"\nPersonal note.\n")
			if err := os.Remove(filepath.Join(root, stateFilename)); err != nil {
				t.Fatal(err)
			}

			out := command(t, root, "load", firstRole)
			assertIncludes(t, out, "Kept recovered common instructions")
			first := readTestFile(t, root, overrideAgents)
			assertIncludes(t, first, "Personal note.")
			if firstRole == "implement" {
				assertIncludes(t, first, "Implement the change.")
				assertExcludes(t, first, "Cite evidence.")
			} else {
				assertIncludes(t, first, "Cite evidence.")
			}

			command(t, root, "load", "review")
			review := readTestFile(t, root, overrideAgents)
			assertIncludes(t, review, "Personal note.", "Cite evidence.")
			assertExcludes(t, review, "Report review findings.", "Implement the change.")
			requireContents(t, root, "instructions/review.md", "Report review findings.\n")
			command(t, root, "load", "review")
			requireContents(t, root, overrideAgents, review)
		})
	}
}

func TestLoadCleansUpInheritedClaudeImportWhenInstructionsDisappear(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"generated block", claudeImportBlock, ""},
		{"personal notes", "Keep\r\n" + claudeImportBlockCRLF + "After\r\n", "Keep\r\nAfter\r\n"},
		{"manual import", claudeImportLine + "\n", claudeImportLine + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, configFilename, `source = "library"
claude = true
[roles.review]
instructions = "library/review.md"
[roles.empty]
`)
			writeTestFile(t, root, "library/review.md", "Review.\n")
			command(t, root, "load", "review")
			requireContents(t, root, claudeFilename, claudeImportBlock)
			writeTestFile(t, root, claudeFilename, tc.body)
			if err := os.Remove(filepath.Join(root, stateFilename)); err != nil {
				t.Fatal(err)
			}
			command(t, root, "load", "empty")
			absent(t, root, overrideAgents)
			requireContents(t, root, claudeFilename, tc.want)
			command(t, root, "unload")
			requireContents(t, root, claudeFilename, tc.want)
		})
	}
}

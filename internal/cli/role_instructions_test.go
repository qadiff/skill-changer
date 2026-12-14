package cli

import (
	"encoding/json"
	"reflect"
	"testing"
)

const roleFiles = fileConfig + `
[roles.audit]
agents = { source = "audit/AGENTS.md" }
claude = { source = "audit/CLAUDE.md", mode = "import" }

[roles.codex.agents]
source = "./audit/AGENTS.md"
mode = "copy"

[roles.writer.claude]
source = "audit/CLAUDE.md"
`

func roleFileProject(t *testing.T, config string) string {
	t.Helper()
	root := instructionProject(t, config)
	writeTestFile(t, root, "library/audit/AGENTS.md", "Audit for Codex\n")
	writeTestFile(t, root, "library/audit/CLAUDE.md", "Audit for Claude\n")
	return root
}

func TestSelectionKeepsSharedDefaults(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, configFilename, roleFiles)
	cfg, err := decodeConfig(openTestRoot(t, root))
	if err != nil {
		t.Fatal(err)
	}
	// Reuse a decoded configuration across selections, including reversed roles.
	shared := cfg.Instructions
	combined := instructionConfig{Agents: cfg.Roles["codex"].Agents, Claude: cfg.Roles["writer"].Claude}
	for _, tc := range []struct {
		roles []string
		want  instructionConfig
	}{
		{[]string{"codex", "writer"}, combined},
		{[]string{"writer", "codex"}, combined},
		{[]string{"review"}, shared},
	} {
		got, err := cfg.selectRoles(tc.roles)
		if err != nil || !reflect.DeepEqual(got.files, tc.want) {
			t.Fatalf("select %v: unexpected instruction files, error %v", tc.roles, err)
		}
	}
}

func TestRoleInstructionSelection(t *testing.T) {
	root := roleFileProject(t, roleFiles)
	shared := expectedImport(`@library/_shared/Claude\ rules.md`, "\n")
	check := func(agents, claude string, roles ...string) {
		t.Helper()
		command(t, root, append([]string{"load"}, roles...)...)
		requireContents(t, root, folderAgents, agents)
		requireContents(t, root, claudeFilename, claude)
		absent(t, root, overrideAgents)
		requireStatusVerification(t, root)
	}
	check("Shared rules\r\n", shared, "review")
	check("Audit for Codex\n", expectedImport("@library/audit/CLAUDE.md", "\n"), "audit", "codex")
	check("Audit for Codex\n", shared, "review", "codex")
	check("Shared rules\r\n", "Audit for Claude\n", "writer", "review")
	check("Audit for Codex\n", "Audit for Claude\n", "codex", "writer")
	check("Shared rules\r\n", shared, "review")
	command(t, root, "unload")
	absent(t, root, folderAgents)
	absent(t, root, claudeFilename)
}

func TestRoleFilesOverrideLegacyDefaults(t *testing.T) {
	requireSymlinks(t)
	root := roleFileProject(t, `source = "library"
agents_base = "library/_shared/AGENTS.md"
claude = true

[roles.standard]

[roles.audit]
agents = {source = "audit/AGENTS.md"}
claude = {source = "audit/CLAUDE.md", mode = "link"}
instructions = "review.md"
`)
	command(t, root, "load", "standard")
	requireContents(t, root, claudeFilename, claudeImportBlock)
	command(t, root, "load", "audit")
	assertIncludes(t, readTestFile(t, root, overrideAgents), "Audit for Codex", "Review rules")
	assertExcludes(t, readTestFile(t, root, overrideAgents), "Shared rules")
	writeTestFile(t, root, "library/audit/AGENTS.md", "Edited Codex\n")
	writeTestFile(t, root, "library/audit/CLAUDE.md", "Edited Claude\n")
	requireContents(t, root, folderAgents, "Edited Codex\n")
	requireContents(t, root, claudeFilename, "Edited Claude\n")
	command(t, root, "load", "standard")
	absent(t, root, folderAgents)
	requireContents(t, root, claudeFilename, claudeImportBlock)
	assertIncludes(t, readTestFile(t, root, overrideAgents), "Shared rules")
	assertExcludes(t, readTestFile(t, root, overrideAgents), "Audit for Codex", "Review rules")
}

func TestRoleInstructionConflictsAreAtomic(t *testing.T) {
	root := roleFileProject(t, roleFiles+`
[roles.other]
agents = { source = "_shared/AGENTS.md" }
[roles.missing]
claude = { source = "not-found.md" }
`)
	command(t, root, "load", "review")
	requireUnchangedAfterError(t, root, "conflicting AGENTS.md", "load", "audit", "other")
	requireUnchangedAfterError(t, root, "conflicting CLAUDE.md", "load", "writer", "audit")
	requireUnchangedAfterError(t, root, "not-found.md", "load", "codex", "missing")
	writeTestFile(t, root, folderAgents, "Personal edit\n")
	requireUnchangedAfterError(t, root, "local changes", "load", "audit")
}

func TestRoleImportsPreservePersonalNotes(t *testing.T) {
	root := roleFileProject(t, roleFiles)
	writeTestFile(t, root, claudeFilename, "Notes")
	command(t, root, "load", "audit")
	requireContents(t, root, claudeFilename, "Notes\n"+expectedImport("@library/audit/CLAUDE.md", "\n"))
	requireUnchangedAfterError(t, root, "personal instructions", "load", "writer")
	command(t, root, "load", "review")
	command(t, root, "unload")
	requireContents(t, root, claudeFilename, "Notes")
}

func TestListRoleInstructionFiles(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, configFilename, roleFiles)
	assertIncludes(t, command(t, root, "roles", "--verbose"), "AGENTS.md = audit/AGENTS.md (copy)", "CLAUDE.md = audit/CLAUDE.md (import)", "review.md")
	var roles []roleInfo
	if err := json.Unmarshal([]byte(command(t, root, "roles", "--json")), &roles); err != nil {
		t.Fatal(err)
	}
	want := instructionConfig{
		Agents: &instructionFile{Source: "./audit/AGENTS.md", Mode: "copy"},
		Claude: &instructionFile{Source: "_shared/Claude rules.md", Mode: "import"},
	}
	for _, r := range roles {
		if r.Name == "codex" {
			if !reflect.DeepEqual(r.instructionConfig, want) {
				t.Fatalf("unexpected role files: %+v", r)
			}
			return
		}
	}
	t.Fatal("missing codex role")
}

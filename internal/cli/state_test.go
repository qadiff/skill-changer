package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestListRolesBeforeLibrarySync(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, configFilename, testConfig+"\n[roles.empty]\n")
	before := treeSnapshot(t, root)
	if got := command(t, root, "roles"); got != "backend\ndb-debug\nempty\nimplement\nreview\n" {
		t.Fatalf("unexpected roles: %q", got)
	}
	verbose := command(t, root, "roles", "--verbose")
	assertIncludes(t, verbose, "ROLE", "SKILLS", "INSTRUCTIONS", "review", "code-review", "instructions/review.md")
	assertIncludes(t, strings.Join(strings.Fields(verbose), " "), " empty (none) - ")

	jsonOut := command(t, root, "roles", "--json")
	var roles []roleInfo
	if err := json.Unmarshal([]byte(jsonOut), &roles); err != nil {
		t.Fatalf("roles --json decode error: %v\n%s", err, jsonOut)
	}
	want := []roleInfo{
		{Name: "backend", Skills: []string{"./backend"}},
		{Name: "db-debug", Skills: []string{"db-debug"}},
		{Name: "empty", Skills: []string{}},
		{Name: "implement", Skills: []string{"implement"}, Instructions: "instructions/implement.md"},
		{Name: "review", Skills: []string{"backend", "code-review", "review-checklist.md"}, Instructions: "instructions/review.md"},
	}
	if !reflect.DeepEqual(roles, want) {
		t.Fatalf("roles --json = %#v, want %#v", roles, want)
	}
	requireTreeUnchanged(t, root, before)
}

func TestStatusJSONShowsAppliedSkills(t *testing.T) {
	root := testProject(t)
	before := treeSnapshot(t, root)
	requireStatusJSON(t, root, worktreeStatus{Roles: []string{}, Skills: []string{}})
	requireTreeUnchanged(t, root, before)

	command(t, root, "load", "review", "implement")
	before = treeSnapshot(t, root)
	requireStatusJSON(t, root, worktreeStatus{
		Roles:   []string{"review", "implement"},
		Skills:  []string{"backend", "code-review", "implement", "review-checklist.md"},
		Target:  ".skill",
		Targets: []string{".skill"},
	})
	requireTreeUnchanged(t, root, before)
}

func TestStatusJSONPreservesPrimaryMultiTarget(t *testing.T) {
	root := testProjectWithConfig(t, `targets = [".claude/skills", ".agents/skills"]`+"\n"+testConfig)
	command(t, root, "load", "review")

	requireStatusJSON(t, root, worktreeStatus{
		Roles:   []string{"review"},
		Skills:  []string{"backend", "code-review", "review-checklist.md"},
		Target:  ".claude/skills",
		Targets: []string{".agents/skills", ".claude/skills"},
	})
}

func TestStatusJSONFallsBackToFirstManagedTarget(t *testing.T) {
	for _, tc := range []struct{ name, state string }{
		{"missing primary", `{"version":1,"targets":{".z":{},".a":{}}}`},
		{"unmanaged primary", `{"version":1,"target":".missing","targets":{".z":{},".a":{}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testProject(t)
			writeTestFile(t, root, stateFilename, tc.state)
			requireStatusJSON(t, root, worktreeStatus{
				Roles:   []string{},
				Skills:  []string{},
				Target:  ".a",
				Targets: []string{".a", ".z"},
			})
		})
	}
}

func readStatusJSON(t *testing.T, root string) worktreeStatus {
	t.Helper()
	out := command(t, root, "status", "--json")
	var rows []worktreeStatus
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("decode status --json: %v\n%s", err, out)
	}
	if len(rows) != 1 {
		t.Fatalf("expected one status row, got %s", out)
	}
	return rows[0]
}

func requireStatusJSON(t *testing.T, root string, want worktreeStatus) {
	t.Helper()
	want.Worktree = root
	want.Target = filepath.FromSlash(want.Target)
	want.Targets = slices.Clone(want.Targets)
	for i, target := range want.Targets {
		want.Targets[i] = filepath.FromSlash(target)
	}
	if got := readStatusJSON(t, root); !reflect.DeepEqual(got, want) {
		t.Fatalf("status --json = %#v, want %#v", got, want)
	}
}

func TestReadOnlyCommandsLeaveStateUntouched(t *testing.T) {
	root := testProject(t)
	source := t.TempDir()
	writeTestFile(t, source, "owned.md", "Original\n")
	sync := syncArgs(source, ".")
	preview := append(sync, "--dry-run")
	command(t, root, "load", "review")
	command(t, root, sync...)

	// A Git checkout can contain the manifests with no lock file yet.
	if err := os.Remove(filepath.Join(root, lockFilename)); err != nil {
		t.Fatal(err)
	}
	withoutLock := treeSnapshot(t, root)
	assertIncludes(t, command(t, root, "status"), "review")
	assertIncludes(t, command(t, root, "status", "--verify"), "Verification passed")
	assertIncludes(t, command(t, root, preview...), "Would sync 1 managed items")
	requireTreeUnchanged(t, root, withoutLock)

	// Re-create the lock and simulate a writer interrupted during installation.
	command(t, root, sync...)
	beforeWrite := treeSnapshot(t, root)
	tx := openTestTransaction(t, root)
	stageTestFile(t, tx, "owned.md", "Interrupted replacement\n")
	installTestChanges(t, tx, 1)
	for _, args := range [][]string{{"status"}, {"status", "--verify"}, preview} {
		requireUnchangedAfterError(t, root, "an operation was interrupted", args...)
	}

	command(t, root, sync...)
	requireTreeUnchanged(t, root, beforeWrite)
}

func TestStateCommandsRejectDirectoryAtLockPath(t *testing.T) {
	root := testProject(t)
	writeTestFile(t, root, lockFilename+"/keep.md", "Keep this file\n")
	for _, args := range [][]string{{"status"}, {"load", "review"}} {
		requireUnchangedAfterError(t, root, "expected a regular file", args...)
	}
}

func TestStatusKeepsRoleWithTabsAndNewlinesOnOneRow(t *testing.T) {
	root := testProject(t)
	const name = "review  then\tand\ncheck"
	writeTestFile(t, root, configFilename, testConfig+`
[roles."review  then\tand\ncheck"]
skills = ["backend"]
`)
	command(t, root, "load", name)

	out := command(t, root, "status")
	requireStatusRow(t, out, root, `"review  then\tand\ncheck"`, 1)
	if strings.Count(out, "\n") != 2 || strings.ContainsRune(out, '\t') {
		t.Fatalf("expected a header and one row, got %q", out)
	}
	requireStatusJSON(t, root, worktreeStatus{
		Roles:   []string{name},
		Skills:  []string{"backend"},
		Target:  ".skill",
		Targets: []string{".skill"},
	})
}

func TestStatusRejectsInvalidManagedState(t *testing.T) {
	for _, tc := range []struct{ name, state, message string }{
		{"managed target itself", `"target":".skill","skills":{".":"digest"}`, "invalid managed skill path"},
		{"nested item", `"target":".skill","skills":{"folder/skill":"digest"}`, "invalid managed skill path"},
		{"case alias", `"target":".skill","skills":{"Skill":"digest","skill":"digest"}`, "invalid managed skill path"},
		{"invalid item in a second target", `"targets":{".a":{},".b":{"folder/skill":"digest"}}`, "invalid managed skill path"},
		{"unrecognized instruction file", `"instructions":{"files":{"README.md":"digest"}}`, "invalid skill-changer state"},
		{"empty instruction digest", `"instructions":{"files":{"AGENTS.md":""}}`, "invalid skill-changer state"},
		{"competing Claude owners", `"instructions":{"files":{"CLAUDE.md":"digest"},"claude":{}}`, "invalid skill-changer state"},
		{"multiline Claude import", `"instructions":{"claude":{"line":"@a\n@b"}}`, "invalid skill-changer state"},
		{"nested targets", `"targets":{".a":{},".a/skills":{}}`, "invalid skill-changer state"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testProject(t)
			writeTestFile(t, root, stateFilename, `{"version":1,`+tc.state+`}`)
			writeTestFile(t, root, lockFilename, "")
			requireUnchangedAfterError(t, root, tc.message, "status")
			requireUnchangedAfterError(t, root, tc.message, "unload")
		})
	}
}

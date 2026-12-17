package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func syncArgs(source, target string) []string {
	return []string{"sync", "--source", source, "--target", target}
}

func requireSyncSummaryOnly(t *testing.T, out, summary string) {
	t.Helper()
	if !strings.HasPrefix(out, summary+" in ") || strings.Count(out, "\n") != 1 {
		t.Fatalf("expected only the summary %q, got %q", summary, out)
	}
}

func TestSyncCopiesAndReconcilesEachDestination(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "working")
	if err := os.Mkdir(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "library")
	first := filepath.Join(root, "first")
	second := filepath.Join(root, "second")
	writeTestFile(t, source, "backend/SKILL.md", "Original\n")
	writeTestFile(t, source, "backend/references/notes.md", "Nested reference\n")
	writeTestFile(t, source, "checklist.md", "Checklist\n")
	writeTestFile(t, first, "personal/SKILL.md", "Personal\n")
	library := treeSnapshot(t, source)
	command(t, cwd, syncArgs("../library", "../first")...)
	command(t, cwd, syncArgs(source, second)...)
	for _, target := range []string{first, second} {
		copied := treeSnapshot(t, target)
		for path, want := range library {
			got, exists := copied[path]
			if !exists || got.mode.Type() != want.mode.Type() || got.content != want.content {
				t.Errorf("%s/%s: got type %v and content %q (exists: %t), want type %v and content %q",
					target, path, got.mode.Type(), got.content, exists, want.mode.Type(), want.content)
			}
		}
	}
	writeTestFile(t, source, "backend/SKILL.md", "Updated\n")
	writeTestFile(t, source, "new/SKILL.md", "New\n")
	for _, removed := range []string{"checklist.md", "backend/references/notes.md"} {
		removeTestFile(t, source, removed)
	}
	for _, target := range []string{second, first} {
		command(t, cwd, syncArgs(source, target)...)
		requireContents(t, target, "backend/SKILL.md", "Updated\n")
		requireContents(t, target, "new/SKILL.md", "New\n")
		absent(t, target, "checklist.md")
		absent(t, target, "backend/references/notes.md")
	}
	requireContents(t, first, "personal/SKILL.md", "Personal\n")
	requireContents(t, source, "backend/SKILL.md", "Updated\n")
}

func TestSyncConflictsLeaveDestinationUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name, conflict  string
		managed, remove bool
	}{
		{"unowned", "already in use", false, false},
		{"locally changed update", "managed skill has local changes", true, false},
		{"locally changed removal", "managed skill has local changes", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			source := filepath.Join(root, "source")
			target := filepath.Join(root, "target")
			args := syncArgs(source, target)
			writeTestFile(t, source, "z-conflict/SKILL.md", "Original\n")
			if tc.managed {
				command(t, root, args...)
			}
			writeTestFile(t, target, "z-conflict/SKILL.md", "Local\n")
			writeTestFile(t, source, "a-new/SKILL.md", "New\n")
			if tc.remove {
				if err := os.RemoveAll(filepath.Join(source, "z-conflict")); err != nil {
					t.Fatal(err)
				}
			} else {
				writeTestFile(t, source, "z-conflict/SKILL.md", "Upstream\n")
			}
			requireSyncUnchangedAfterError(t, root, tc.conflict, args...)
		})
	}
}

func TestSyncRejectsInvalidSavedState(t *testing.T) {
	for _, tc := range []struct{ name, state, message string }{
		{"malformed JSON", `{"version":`, "read " + syncFilename},
		{"unsupported version", `{"version":2}`, "invalid sync state"},
		{"nested skill", `{"version":1,"skills":{"nested/skill":"digest"}}`, "invalid managed skill path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			args := syncArgs("source", "target")
			writeTestFile(t, root, "source/skill.md", "Original\n")
			command(t, root, args...)
			writeTestFile(t, root, "source/skill.md", "Updated\n")
			writeTestFile(t, root, "target/"+syncFilename, tc.state)

			requireSyncUnchangedAfterError(t, root, tc.message, args...)
		})
	}
}

func TestSyncDryRunLeavesMissingDestinationAbsent(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "source/skill.md", "Original\n")
	before := treeSnapshot(t, root)
	out := command(t, root, append(syncArgs("source", "missing/subdir"), "--dry-run")...)
	assertIncludes(t, out, "Add skill.md\nWould sync 1 managed items")
	requireTreeUnchanged(t, root, before)
}

func TestSyncDryRunReportsChangesWithoutWriting(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	target := filepath.Join(root, "target")
	writeTestFile(t, source, "update.md", "Original\n")
	writeTestFile(t, source, "remove.md", "Remove\n")
	writeTestFile(t, source, "gone.md", "Remove from both trees\n")
	args := syncArgs(source, target)
	dryRun := append(args, "--dry-run")
	command(t, root, args...)
	writeTestFile(t, source, "update.md", "Updated\n")
	writeTestFile(t, source, "add.md", "Added\n")
	for _, path := range []string{"source/remove.md", "source/gone.md", "target/gone.md"} {
		removeTestFile(t, root, path)
	}
	// A preview only needs to read the source and destination.
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, filepath.Join(root, "missing-temp-directory"))
	}
	before := treeSnapshot(t, target)
	const changes = "Add add.md\nRemove remove.md\nUpdate update.md\n"
	assertIncludes(t, command(t, root, dryRun...), changes+"Would sync 2 managed items")
	requireTreeUnchanged(t, target, before)
	assertIncludes(t, command(t, root, args...), changes+"Synced 2 managed items")
	before = treeSnapshot(t, target)
	for _, tc := range []struct {
		args    []string
		summary string
	}{
		{dryRun, "Would sync 2 managed items"},
		{args, "Synced 2 managed items"},
	} {
		requireSyncSummaryOnly(t, command(t, root, tc.args...), tc.summary)
		requireTreeUnchanged(t, target, before)
	}
}

func TestConcurrentSyncsShareDestinationState(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "source/backend/SKILL.md", "Original\n")
	args := syncArgs("source", "target")
	runConcurrently(t, root, args, args)
	requireContents(t, root, "target/backend/SKILL.md", "Original\n")
}

func TestSyncStagesOnlyChangedItems(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "source/same/SKILL.md", "Unchanged\n")
	writeTestFile(t, root, "source/edited.md", "Original\n")
	command(t, root, syncArgs("source", "target")...)
	writeTestFile(t, root, "source/edited.md", "Updated\n")

	tx := openTestTransaction(t, filepath.Join(root, "target"))
	items, err := libraryItems(filepath.Join(root, "source"))
	if err != nil {
		t.Fatal(err)
	}
	previous, err := readSyncState(tx.root)
	if err != nil {
		t.Fatal(err)
	}
	copies := tx.planner(digestContents)
	_, actions, err := copies.prepareSync(previous.Skills, items)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(actions, []itemAction{{"edited.md", "Update"}}) {
		t.Fatalf("expected only an update to edited.md, got %v", actions)
	}
	requireSingleStagedFile(t, tx, "Updated\n")
}

func TestSyncRecordsChangesThatMatchTheSource(t *testing.T) {
	root := t.TempDir()
	args := syncArgs("source", "target")
	writeTestFile(t, root, "source/edited.md", "Original\n")
	command(t, root, args...)
	writeTestFile(t, root, "source/edited.md", "Matching edits\n")
	writeTestFile(t, root, "target/edited.md", "Matching edits\n")

	requireSyncSummaryOnly(t, command(t, root, args...), "Synced 1 managed items")
	requireContents(t, root, "target/edited.md", "Matching edits\n")

	// The next removal succeeds only if sync recorded the matching content.
	removeTestFile(t, root, "source/edited.md")
	assertIncludes(t, command(t, root, args...), "Remove edited.md")
	absent(t, root, "target/edited.md")
}

func TestSyncRejectsMissingSourceAndOverlapsBeforeWriting(t *testing.T) {
	for _, tc := range []struct{ name, source, target, message string }{
		{"missing source", "missing", "target", "source:"},
		{"same directory", "source", "source", "source and target overlap"},
		{"target inside source", "source", "source/nested", "source and target overlap"},
		{"source inside target", "source", ".", "source and target overlap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, "source/skill/SKILL.md", "Original\n")
			requireSyncUnchangedAfterError(t, root, tc.message, syncArgs(tc.source, tc.target)...)
		})
	}
}

func TestSyncResolvesTargetParentLinks(t *testing.T) {
	for _, tc := range []struct{ name, link, target, conflict string }{
		{"directory alias", "output", "alias/nested", ""},
		{"alias to source", "source", "alias/nested", "source and target overlap"},
		{"dangling parent", "missing", "alias/nested", "target:"},
		{"alias as target", "output", "alias", "expected a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, "source/skill.md", "Skill\n")
			writeTestFile(t, root, "output/.keep", "")
			symlinkTest(t, filepath.Join(root, tc.link), filepath.Join(root, "alias"))
			args := syncArgs("source", tc.target)
			if tc.conflict != "" {
				requireSyncUnchangedAfterError(t, root, tc.conflict, args...)
				return
			}
			before := treeSnapshot(t, root)
			command(t, root, append(args, "--dry-run")...)
			requireTreeUnchanged(t, root, before)
			command(t, root, args...)
			requireContents(t, root, "output/nested/skill.md", "Skill\n")
		})
	}
}

func requireSyncUnchangedAfterError(t *testing.T, root, message string, args ...string) {
	t.Helper()
	requireUnchangedAfterError(t, root, message, append(slices.Clone(args), "--dry-run")...)
	requireUnchangedAfterError(t, root, message, args...)
}

func TestSyncReconcilesAfterDestinationPermissionsChange(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	target := filepath.Join(root, "target")
	writeTestFile(t, source, "update/SKILL.md", "Original\n")
	writeTestFile(t, source, "update/references/notes.md", "Reference\n")
	writeTestFile(t, source, "remove.md", "Remove\n")
	command(t, root, syncArgs(source, target)...)
	writeTestFile(t, target, "personal.md", "Keep local data\n")

	// A checkout or a different umask may preserve bytes but change modes.
	for _, name := range []string{"update", "update/SKILL.md", "update/references", "update/references/notes.md", "remove.md"} {
		toggleGroupWrite(t, filepath.Join(target, name))
	}
	writeTestFile(t, source, "update/SKILL.md", "Updated\n")
	removeTestFile(t, source, "remove.md")
	command(t, root, syncArgs(source, target)...)
	requireContents(t, target, "update/SKILL.md", "Updated\n")
	requireContents(t, target, "update/references/notes.md", "Reference\n")
	absent(t, target, "remove.md")
	requireContents(t, target, "personal.md", "Keep local data\n")
}

func TestSyncExcludesMetadataAtEveryDepth(t *testing.T) {
	root := t.TempDir()
	args := syncArgs("source", "target")
	for _, name := range []string{".git/config", ".skill-changer/state.json", "review/.Git", "review/nested/.git/config", "review/nested/.SKILL-CHANGER/state.json"} {
		writeTestFile(t, root, "source/"+name, "Private\n")
	}
	writeTestFile(t, root, "source/review/nested/.gitignore", "Keep\n")
	writeTestFile(t, root, "source/review/SKILL.md", "Original\n")
	preview := append(args, "--dry-run")
	assertIncludes(t, command(t, root, preview...), "Add review\nWould sync 1 managed items")
	command(t, root, args...)
	for _, name := range []string{".git", "review/.Git", "review/nested/.git", "review/nested/.SKILL-CHANGER"} {
		absent(t, root, "target/"+name)
	}
	requireContents(t, root, "target/review/nested/.gitignore", "Keep\n")
	writeTestFile(t, root, "source/review/nested/.git/config", "Changed\n")
	requireSyncSummaryOnly(t, command(t, root, preview...), "Would sync 1 managed items")
	requireSyncSummaryOnly(t, command(t, root, args...), "Synced 1 managed items")

	writeTestFile(t, root, "target/review/.git/config", "Local repository\n")
	writeTestFile(t, root, "source/review/SKILL.md", "Updated\n")
	requireSyncUnchangedAfterError(t, root, "local metadata", args...)
}

func TestSyncIgnoresOnlyTextLineEndings(t *testing.T) {
	for _, tc := range []struct{ name, original, checkout string }{
		{"LF to CRLF", "手順\nRun tests\n", "手順\r\nRun tests\r\n"},
		{"CRLF to LF", "手順\r\nRun tests\r\n", "手順\nRun tests\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			args := syncArgs("source", "target")
			preview := append(args, "--dry-run")
			const path = "review/SKILL.md"
			writeTestFile(t, root, "source/"+path, tc.original)
			writeTestFile(t, root, "source/remove.md", tc.original)
			command(t, root, args...)
			requireContents(t, root, "target/"+path, tc.original)
			for _, name := range []string{path, "remove.md"} {
				writeTestFile(t, root, "target/"+name, tc.checkout)
			}
			before := treeSnapshot(t, root)
			requireSyncSummaryOnly(t, command(t, root, preview...), "Would sync 2 managed items")
			requireSyncSummaryOnly(t, command(t, root, args...), "Synced 2 managed items")
			requireTreeUnchanged(t, root, before)

			writeTestFile(t, root, "source/"+path, "Updated\r\n")
			removeTestFile(t, root, "source/remove.md")
			before = treeSnapshot(t, root)
			const actions = "Remove remove.md\nUpdate review\n"
			assertIncludes(t, command(t, root, preview...), actions)
			requireTreeUnchanged(t, root, before)
			assertIncludes(t, command(t, root, args...), actions)
			requireContents(t, root, "target/"+path, "Updated\r\n")
			absent(t, root, "target/remove.md")
		})
	}
}

func TestSyncDigestsMatchByteForByteManifests(t *testing.T) {
	root := t.TempDir()
	// Each variant must hash the same directory entries and binary bytes.
	for _, dir := range []string{"mixed", "lf", "crlf"} {
		writeTestFile(t, root, dir+"/nested/binary", "\x00"+strings.Repeat("x", 9000)+"\r\n")
		writeTestFile(t, root, dir+"/empty", "")
	}
	writeTestFile(t, root, "mixed/guide", "One\nTwo\r\n")
	writeTestFile(t, root, "lf/guide", "One\nTwo\n")
	writeTestFile(t, root, "crlf/guide", "One\r\nTwo\r\n")

	digest := func(dir string) string {
		t.Helper()
		sum, err := itemDigest(filepath.Join(root, dir), digestContents)
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	lf, mixed, crlf := digest("lf"), digest("mixed"), digest("crlf")
	for _, tc := range []struct {
		name string
		view treeView
		want syncDigests
	}{
		{"source", syncSourceTree, syncDigests{portable: lf}},
		{"staged", syncStagedTree, syncDigests{portable: lf, exact: mixed}},
		{"target", syncTargetTree, syncDigests{portable: lf, exact: mixed, crlf: crlf}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.view.syncDigests(filepath.Join(root, "mixed"))
			if err != nil || got != tc.want {
				t.Fatalf("digests = %+v, %v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestSyncRecognizesLegacyCRLFManifest(t *testing.T) {
	root := t.TempDir()
	args := syncArgs("source", "target")
	writeTestFile(t, root, "source/skill.md", "New text\n")
	writeTestFile(t, root, "target/skill.md", "Original\n")
	// Version 1 used a byte-for-byte digest, including the original CRLF.
	digest := fileDigest([]byte("Original\r\n"), 0)
	writeTestFile(t, root, "target/"+syncFilename, `{"version":1,"skills":{"skill.md":"`+digest+`"}}`)
	assertIncludes(t, command(t, root, args...), "Update skill.md")
	requireContents(t, root, "target/skill.md", "New text\n")
}

func TestSyncProtectsBinaryAndNonLineEndingChanges(t *testing.T) {
	for _, tc := range []struct{ name, original, local string }{
		{"NUL", "\x00original\n", "\x00original\r\n"},
		{"NUL after first buffer", strings.Repeat("a", 8192) + "\x00\n", strings.Repeat("a", 8192) + "\x00\r\n"},
		{"invalid UTF-8", "\xfforiginal\n", "\xfforiginal\r\n"},
		{"lone carriage return", "original\n", "original\r"},
		{"missing final newline", "original\n", "original"},
		{"edited text", "original\n", "local\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			args := syncArgs("source", "target")
			writeTestFile(t, root, "source/item", tc.original)
			command(t, root, args...)
			writeTestFile(t, root, "target/item", tc.local)
			writeTestFile(t, root, "source/item", "Updated\n")
			requireSyncUnchangedAfterError(t, root, "managed skill has local changes", args...)
		})
	}
}

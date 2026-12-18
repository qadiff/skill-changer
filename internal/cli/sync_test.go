package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

func syncArgs(source, target string) []string {
	return []string{"sync", "--source", source, "--target", target}
}

// The preview must describe exactly what the next sync will do, without
// changing either tree. The caller checks the resulting files.
func previewAndSync(t *testing.T, root string, count int, actions string) {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	args := syncArgs("source", "target")
	check := func(summary string, args []string) {
		t.Helper()
		want := fmt.Sprintf("%s%s %d managed items in %s\n", actions, summary, count, filepath.Join(resolved, "target"))
		if got := command(t, root, args...); got != want {
			t.Fatalf("%v returned %q, want %q", args, got, want)
		}
	}
	before := treeSnapshot(t, root)
	check("Would sync", append(args, "--dry-run"))
	requireTreeUnchanged(t, root, before)
	check("Synced", args)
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
		absent(t, target, "checklist.md", "backend/references/notes.md")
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
			writeTestFile(t, root, "source/skill.md", "Updated\n")
			writeTestFile(t, root, "target/skill.md", "Original\n")
			writeTestFile(t, root, "target/"+lockFilename, "")
			writeTestFile(t, root, "target/"+syncFilename, tc.state)

			requireSyncUnchangedAfterError(t, root, tc.message, syncArgs("source", "target")...)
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
	writeTestFile(t, source, "update.md", "Original\n")
	writeTestFile(t, source, "remove.md", "Remove\n")
	writeTestFile(t, source, "gone.md", "Remove from both trees\n")
	command(t, root, syncArgs(source, "target")...)
	writeTestFile(t, source, "update.md", "Updated\n")
	writeTestFile(t, source, "add.md", "Added\n")
	for _, path := range []string{"source/remove.md", "source/gone.md", "target/gone.md"} {
		removeTestFile(t, root, path)
	}
	// A preview only needs to read the source and destination.
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, filepath.Join(root, "missing-temp-directory"))
	}
	previewAndSync(t, root, 2, "Add add.md\nRemove remove.md\nUpdate update.md\n")
	requireContents(t, root, "target/add.md", "Added\n")
	requireContents(t, root, "target/update.md", "Updated\n")
	absent(t, root, "target/remove.md", "target/gone.md")

	before := treeSnapshot(t, root)
	previewAndSync(t, root, 2, "")
	requireTreeUnchanged(t, root, before)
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
	writeTestFile(t, root, "target/same/SKILL.md", "Unchanged\r\n")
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

	previewAndSync(t, root, 1, "")
	requireContents(t, root, "target/edited.md", "Matching edits\n")

	// The next removal succeeds only if sync recorded the matching content.
	removeTestFile(t, root, "source/edited.md")
	previewAndSync(t, root, 0, "Remove edited.md\n")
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
	before := treeSnapshot(t, root)
	for _, invocation := range [][]string{append(slices.Clone(args), "--dry-run"), args} {
		requireCommandError(t, root, message, invocation...)
		requireTreeUnchanged(t, root, before)
	}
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
	previewAndSync(t, root, 1, "Add review\n")
	for _, name := range []string{".git", "review/.Git", "review/nested/.git", "review/nested/.SKILL-CHANGER"} {
		absent(t, root, "target/"+name)
	}
	requireContents(t, root, "target/review/nested/.gitignore", "Keep\n")
	writeTestFile(t, root, "source/review/nested/.git/config", "Changed\n")
	previewAndSync(t, root, 1, "")

	writeTestFile(t, root, "target/review/.git/config", "Local repository\n")
	writeTestFile(t, root, "source/review/SKILL.md", "Updated\n")
	requireSyncUnchangedAfterError(t, root, "local metadata", args...)
}

func TestSyncRejectsPartialReads(t *testing.T) {
	var buf bytes.Buffer
	for _, size := range []int{1, syncProbeSize} {
		input := io.MultiReader(strings.NewReader(strings.Repeat("\n", size)), iotest.ErrReader(io.ErrUnexpectedEOF))
		lf, complete, err := readSyncContents(&buf, input)
		if !errors.Is(err, io.ErrUnexpectedEOF) || complete || lf != nil {
			t.Errorf("read failure after %d bytes returned %d normalized bytes, complete=%v, err=%v", size, len(lf), complete, err)
		}
	}
}

func TestSyncIgnoresOnlyTextLineEndings(t *testing.T) {
	prefix := strings.Repeat("a", syncProbeSize-1)
	for _, tc := range []struct{ name, original, checkout string }{
		{"LF to CRLF", "手順\nRun tests\n", "手順\r\nRun tests\r\n"},
		{"CRLF to LF", "手順\r\nRun tests\r\n", "手順\nRun tests\n"},
		{"mixed line endings", "手順\nRun tests\r\n", "手順\r\nRun tests\n"},
		{"CRLF across read boundary", prefix + "\r\n", prefix + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			args := syncArgs("source", "target")
			const changed = "review/SKILL.md"
			const unchanged = "review/references/notes.md"
			paths := []string{changed, unchanged, "remove.md"}
			for _, path := range paths {
				writeTestFile(t, root, "source/"+path, tc.original)
			}
			command(t, root, args...)
			for _, path := range paths {
				requireContents(t, root, "target/"+path, tc.original)
				writeTestFile(t, root, "target/"+path, tc.checkout)
			}
			before := treeSnapshot(t, root)
			previewAndSync(t, root, 2, "")
			requireTreeUnchanged(t, root, before)

			writeTestFile(t, root, "source/"+changed, "Updated\r\n")
			removeTestFile(t, root, "source/remove.md")
			previewAndSync(t, root, 1, "Remove remove.md\nUpdate review\n")
			requireContents(t, root, "target/"+changed, "Updated\r\n")
			requireContents(t, root, "target/"+unchanged, tc.checkout)
			absent(t, root, "target/remove.md")
			previewAndSync(t, root, 1, "")
		})
	}
}

func TestSyncCopiesBinaryBytesAndChangedFileTypesDuringUpdate(t *testing.T) {
	root := t.TempDir()
	binary := "\x00" + strings.Repeat("x", 9000)
	writeTestFile(t, root, "source/review/binary", binary+"\n")
	writeTestFile(t, root, "source/review/invalid-utf8", "\xff\n")
	writeTestFile(t, root, "source/review/was-file", "File\n")
	writeTestFile(t, root, "source/review/was-dir/child", "Original\n")
	command(t, root, syncArgs("source", "target")...)

	writeTestFile(t, root, "source/review/binary", binary+"\r\n")
	writeTestFile(t, root, "source/review/invalid-utf8", "\xff\r\n")
	removeTestFile(t, root, "source/review/was-file")
	removeTestFile(t, root, "source/review/was-dir/child")
	removeTestFile(t, root, "source/review/was-dir")
	writeTestFile(t, root, "source/review/was-file/child", "Child\r\n")
	writeTestFile(t, root, "source/review/was-dir", "File\r\n")
	previewAndSync(t, root, 1, "Update review\n")
	requireContents(t, root, "target/review/binary", binary+"\r\n")
	requireContents(t, root, "target/review/invalid-utf8", "\xff\r\n")
	requireContents(t, root, "target/review/was-file/child", "Child\r\n")
	requireContents(t, root, "target/review/was-dir", "File\r\n")
}

func TestSyncDigestsMatchByteForByteManifests(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "nested/binary", "\x00"+strings.Repeat("x", 9000)+"\r\n")
	writeTestFile(t, root, "empty", "")
	writeTestFile(t, root, "guide", "One\nTwo\r\n")

	// Recorded by sync at 2ed5f0d, before line-ending normalization.
	// Only the line endings in guide differ between the three trees.
	const (
		lf    = "677abc1c6028b1733e3b008789cce9ced03890f1ae6cdf2189e93a99e5572d42"
		mixed = "e3d3fd0645031f9a1e688c444b3b013b0dd132e20c4ac02879a2298cd4e0d630"
		crlf  = "475f2b83c72591027b7b30a08ae2856c3f1cb056fdcd127036524212f7552411"
	)
	if got, err := itemDigest(root, digestContents); err != nil || got != mixed {
		t.Fatalf("rollback digest = %q, %v, want %q", got, err, mixed)
	}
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
			got, err := tc.view.syncDigests(root)
			if err != nil || got != tc.want {
				t.Fatalf("digests = %+v, %v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestSyncRecognizesLegacyCRLFManifest(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "source/skill.md", "New text\n")
	writeTestFile(t, root, "target/skill.md", "Original\n")
	// Manifest written by 2ed5f0d for "Original\r\n", before checkout converted it to LF.
	writeTestFile(t, root, "target/"+syncFilename, `{"version":1,"skills":{"skill.md":"14a754e0a2a0614a79fb9e58da75c6fc69181ee55a39004911476ffc3e5b2ba6"}}`)
	previewAndSync(t, root, 1, "Update skill.md\n")
	requireContents(t, root, "target/skill.md", "New text\n")
}

func TestSyncProtectsBinaryAndNonLineEndingChanges(t *testing.T) {
	binary := "\x00" + strings.Repeat("x", 20000)
	for _, tc := range []struct{ name, original, local string }{
		{"NUL", "\x00original\n", "\x00original\r\n"},
		{"binary tail changed", binary + "\n", binary + "\r\n"},
		{"NUL after first buffer", strings.Repeat("a", syncProbeSize) + "\x00\n", strings.Repeat("a", syncProbeSize) + "\x00\r\n"},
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

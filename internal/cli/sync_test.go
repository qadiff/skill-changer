package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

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
	command(t, cwd, "sync", "--source", "../library", "--target", "../first")
	command(t, cwd, "sync", "--source", source, "--target", second)
	for _, target := range []string{first, second} {
		requireContents(t, target, "backend/SKILL.md", "Original\n")
		requireContents(t, target, "backend/references/notes.md", "Nested reference\n")
		requireContents(t, target, "checklist.md", "Checklist\n")
		for _, name := range []string{"backend", "backend/SKILL.md", "backend/references/notes.md", "checklist.md"} {
			info, err := os.Lstat(filepath.Join(target, name))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				t.Fatalf("%s is a symlink", name)
			}
		}
	}
	writeTestFile(t, source, "backend/SKILL.md", "Updated\n")
	writeTestFile(t, source, "new/SKILL.md", "New\n")
	for _, removed := range []string{"checklist.md", "backend/references/notes.md"} {
		if err := os.Remove(filepath.Join(source, filepath.FromSlash(removed))); err != nil {
			t.Fatal(err)
		}
	}
	for _, target := range []string{second, first} {
		command(t, cwd, "sync", "--source", source, "--target", target)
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
			args := []string{"sync", "--source", source, "--target", target}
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
			args := []string{"sync", "--source", "source", "--target", "target"}
			writeTestFile(t, root, "source/skill.md", "Original\n")
			command(t, root, args...)
			writeTestFile(t, root, "source/skill.md", "Updated\n")
			writeTestFile(t, root, "target/"+syncFilename, tc.state)

			requireSyncUnchangedAfterError(t, root, tc.message, args...)
		})
	}
}

func TestSyncDryRunReportsChangesWithoutWriting(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	target := filepath.Join(root, "target")
	writeTestFile(t, source, "update.md", "Original\n")
	writeTestFile(t, source, "remove.md", "Remove\n")
	writeTestFile(t, source, "gone.md", "Remove from both trees\n")
	args := []string{"sync", "--source", source, "--target", target}
	dryRun := append(args, "--dry-run")
	command(t, root, args...)
	writeTestFile(t, source, "update.md", "Updated\n")
	writeTestFile(t, source, "add.md", "Added\n")
	for _, path := range []string{"source/remove.md", "source/gone.md", "target/gone.md"} {
		if err := os.Remove(filepath.Join(root, path)); err != nil {
			t.Fatal(err)
		}
	}
	// A preview only needs to read the source and destination.
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, filepath.Join(root, "missing-temp-directory"))
	}
	before := treeSnapshot(t, target)
	const changes = "Add add.md\nRemove remove.md\nUpdate update.md\n"
	assertIncludes(t, command(t, root, dryRun...), changes+"Would sync 2 managed items")
	requireTreeUnchanged(t, target, before)
	missing := filepath.Join(root, "missing")
	command(t, root, "sync", "--source", source, "--target", missing, "--dry-run")
	absent(t, root, "missing")
	assertIncludes(t, command(t, root, args...), changes+"Synced 2 managed items")
	before = treeSnapshot(t, target)
	for _, tc := range []struct {
		args    []string
		summary string
	}{
		{dryRun, "Would sync 2 managed items in "},
		{args, "Synced 2 managed items in "},
	} {
		out := command(t, root, tc.args...)
		if !strings.HasPrefix(out, tc.summary) || strings.Count(out, "\n") != 1 {
			t.Fatalf("expected only a summary for unchanged files, got %q", out)
		}
		requireTreeUnchanged(t, target, before)
	}
}

func TestConcurrentSyncsShareDestinationState(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "source/backend/SKILL.md", "Original\n")
	args := []string{"sync", "--source", "source", "--target", "target"}
	runConcurrently(t, root, args, args)
	requireContents(t, root, "target/backend/SKILL.md", "Original\n")
}

func TestSyncStagesOnlyChangedItems(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "source/same/SKILL.md", "Unchanged\n")
	writeTestFile(t, root, "source/edited.md", "Original\n")
	command(t, root, "sync", "--source", "source", "--target", "target")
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
	copies := itemPlanner{root: tx.root, rootPath: tx.root.Name(), scope: digestContents, tx: tx}
	_, actions, err := copies.prepare(map[string]map[string]string{".": previous}, []string{"."}, items)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(actions, []itemAction{{"edited.md", "Update"}}) {
		t.Fatalf("expected only an update to edited.md, got %v", actions)
	}
	entries, err := os.ReadDir(filepath.Join(tx.root.Name(), pendingDirectory))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected only one staged item, got %v", entries)
	}
	requireContents(t, tx.root.Name(), filepath.Join(pendingDirectory, entries[0].Name()), "Updated\n")
}

func TestSyncRecordsChangesThatMatchTheSource(t *testing.T) {
	root := t.TempDir()
	args := []string{"sync", "--source", "source", "--target", "target"}
	writeTestFile(t, root, "source/edited.md", "Original\n")
	command(t, root, args...)
	writeTestFile(t, root, "source/edited.md", "Matching edits\n")
	writeTestFile(t, root, "target/edited.md", "Matching edits\n")

	out := command(t, root, args...)
	if !strings.HasPrefix(out, "Synced 1 managed items in ") || strings.Count(out, "\n") != 1 {
		t.Fatalf("expected only a summary for matching edits, got %q", out)
	}
	requireContents(t, root, "target/edited.md", "Matching edits\n")

	// The next removal succeeds only if sync recorded the matching content.
	if err := os.Remove(filepath.Join(root, "source", "edited.md")); err != nil {
		t.Fatal(err)
	}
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
			requireUnchangedAfterError(t, root, tc.message, "sync", "--source", tc.source, "--target", tc.target)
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
			args := []string{"sync", "--source", "source", "--target", tc.target}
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
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission changes are required to simulate a different environment")
	}
	root := t.TempDir()
	source := filepath.Join(root, "source")
	target := filepath.Join(root, "target")
	writeTestFile(t, source, "update/SKILL.md", "Original\n")
	writeTestFile(t, source, "update/references/notes.md", "Reference\n")
	writeTestFile(t, source, "remove.md", "Remove\n")
	command(t, root, "sync", "--source", source, "--target", target)
	writeTestFile(t, target, "personal.md", "Keep local data\n")

	// A checkout or a different umask may preserve bytes but change modes.
	for _, name := range []string{"update", "update/SKILL.md", "update/references", "update/references/notes.md", "remove.md"} {
		path := filepath.Join(target, name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, info.Mode().Perm()^0o020); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, source, "update/SKILL.md", "Updated\n")
	if err := os.Remove(filepath.Join(source, "remove.md")); err != nil {
		t.Fatal(err)
	}
	command(t, root, "sync", "--source", source, "--target", target)
	requireContents(t, target, "update/SKILL.md", "Updated\n")
	requireContents(t, target, "update/references/notes.md", "Reference\n")
	absent(t, target, "remove.md")
	requireContents(t, target, "personal.md", "Keep local data\n")
}

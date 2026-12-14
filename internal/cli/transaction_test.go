package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openTestTransaction(t *testing.T, path string) *transaction {
	t.Helper()
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	root := openTestRoot(t, path)
	if err := root.MkdirAll(stateDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	tx, err := newTransaction(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.discardStaging)
	return tx
}

func stageTestFile(t *testing.T, tx *transaction, path, content string) {
	t.Helper()
	_, previous, err := readWorktreeFile(tx.root, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.stageFile(path, []byte(content), 0o644, previous); err != nil {
		t.Fatal(err)
	}
}

func testTransaction(t *testing.T) *transaction {
	t.Helper()
	path := t.TempDir()
	writeTestFile(t, path, ".skill/owned.md", "previous")
	tx := openTestTransaction(t, path)
	stageTestFile(t, tx, filepath.Join(".skill", "owned.md"), "replacement")
	stageTestFile(t, tx, filepath.Join(".skill", "other.md"), "new skill")
	return tx
}

func TestCommitRollsBackWhenInstallingFails(t *testing.T) {
	t.Run("existing file edited", func(t *testing.T) {
		tx := testTransaction(t)
		writeTestFile(t, tx.root.Name(), ".skill/owned.md", "personal")
		requireCommitRollback(t, tx, errDestinationChanged)
	})
	t.Run("destination appeared", func(t *testing.T) {
		tx := testTransaction(t)
		writeTestFile(t, tx.root.Name(), ".skill/other.md", "independent worktree file")
		requireCommitRollback(t, tx, errDestinationChanged)
	})
	t.Run("replacement disappeared after staging", func(t *testing.T) {
		tx := testTransaction(t)
		if err := tx.root.Remove(tx.changes[0].Stage); err != nil {
			t.Fatal(err)
		}
		requireCommitRollback(t, tx, os.ErrNotExist)
	})
}

func TestCommitKeepsSkillEditsAfterPlanning(t *testing.T) {
	for _, tc := range []struct {
		name   string
		scope  digestScope
		remove bool
	}{
		{"unload", digestWithPermissions, true},
		{"load", digestWithPermissions, false},
		{"sync", digestContents, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, ".skill/review/SKILL.md", "Original\n")
			hash, err := itemDigest(filepath.Join(root, ".skill/review"), tc.scope)
			if err != nil {
				t.Fatal(err)
			}
			tx := openTestTransaction(t, root)
			previous := targetSkills{".skill": {"review": hash}}
			var items itemSources
			if !tc.remove {
				writeTestFile(t, root, "library/review/SKILL.md", "Updated\n")
				items = itemSources{"review": {source: filepath.Join(root, "library/review")}}
			}
			p := tx.planner(tc.scope)
			if _, _, err := p.prepare(previous, []string{".skill"}, items); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, root, ".skill/review/SKILL.md", "Personal\n")
			requireCommitRollback(t, tx, errDestinationChanged)
		})
	}
}

func TestRecoveryValidatesEntireJournalBeforeRollback(t *testing.T) {
	for _, tc := range []struct{ name, path, stage string }{
		{"reserved destination", lockFilename, ""},
		{"outside staging", "skill.md", "new-1"},
		{"backup as stage", "skill.md", pendingDirectory + "/old-0"},
		{"empty stage number", "skill.md", pendingDirectory + "/new-"},
		{"non-numeric stage", "skill.md", pendingDirectory + "/new-notes.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := testTransaction(t)
			// Rollback runs in reverse. The last entry must stay installed
			// even when only the first journal entry is invalid.
			tx.changes[0] = change{Path: tc.path, Stage: tc.stage}
			if err := tx.publishJournal(); err != nil {
				t.Fatal(err)
			}
			if err := tx.apply(1); err != nil {
				t.Fatal(err)
			}
			before := treeSnapshot(t, tx.root.Name())
			if err := recoverTransaction(tx.root); err == nil || !strings.Contains(err.Error(), "invalid path") {
				t.Fatalf("recovery returned %v, want invalid path", err)
			}
			requireTreeUnchanged(t, tx.root.Name(), before)
		})
	}
}

func TestRecoveryPreservesLaterEdits(t *testing.T) {
	for _, tc := range []struct{ name, path, installed string }{
		{"updated file", ".skill/owned.md", "replacement"},
		{"added file", ".skill/other.md", "new skill"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := testTransaction(t)
			root := tx.root.Name()
			installTestChanges(t, tx, len(tx.changes))
			writeTestFile(t, root, tc.path, "local edit")
			if err := recoverTransaction(tx.root); !errors.Is(err, errDestinationChanged) {
				t.Fatalf("recovery of edited file returned %v", err)
			}
			requireContents(t, root, tc.path, "local edit")
			requireContents(t, root, tx.backupPath(0), "previous")

			writeTestFile(t, root, tc.path, tc.installed)
			if err := recoverTransaction(tx.root); err != nil {
				t.Fatal(err)
			}
			requireContents(t, root, ".skill/owned.md", "previous")
			absent(t, root, ".skill/other.md")
		})
	}
}

func TestRecoveryPreservesFileRecreatedAfterRemoval(t *testing.T) {
	tx := testTransaction(t)
	root := tx.root.Name()
	interruptAfterBackup(t, tx)
	writeTestFile(t, root, ".skill/owned.md", "independent file")
	if err := recoverTransaction(tx.root); !errors.Is(err, errDestinationChanged) {
		t.Fatalf("recovery of recreated file returned %v", err)
	}
	requireContents(t, root, ".skill/owned.md", "independent file")
	requireContents(t, root, tx.backupPath(0), "previous")
}

func TestRecoveryDoesNotDiscardUnverifiableInstall(t *testing.T) {
	tx := testTransaction(t)
	root := tx.root.Name()
	tx.changes[0].NewDigest = "" // An older journal cannot identify installed files.
	installTestChanges(t, tx, 1)
	writeTestFile(t, root, ".skill/owned.md", "later changes")
	before := treeSnapshot(t, root)
	if err := recoverTransaction(tx.root); err == nil || !strings.Contains(err.Error(), "no digest") {
		t.Fatalf("unexpected recovery result: %v", err)
	}
	requireTreeUnchanged(t, root, before)

	if err := tx.root.Rename(tx.changes[0].Path, "personal.md"); err != nil {
		t.Fatal(err)
	}
	if err := recoverTransaction(tx.root); err != nil {
		t.Fatal(err)
	}
	requireContents(t, root, "personal.md", "later changes")
	requireContents(t, root, ".skill/owned.md", "previous")
	absent(t, root, pendingDirectory)
}

func TestRecoveryResumesInterruptedFileLinks(t *testing.T) {
	for _, tc := range []struct {
		name    string
		restore bool
	}{
		{"install", false},
		{"restore", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := testTransaction(t)
			item := tx.changes[0]
			interruptAfterBackup(t, tx)
			source := item.Stage
			if tc.restore {
				source = tx.backupPath(0)
			}
			if err := tx.root.Link(source, item.Path); err != nil {
				if errors.Is(err, errors.ErrUnsupported) {
					t.Skip("hard links are unavailable")
				}
				t.Fatal(err)
			}
			if err := recoverTransaction(tx.root); err != nil {
				t.Fatal(err)
			}
			requireContents(t, tx.root.Name(), item.Path, "previous")
			absent(t, tx.root.Name(), pendingDirectory)
		})
	}
}

func requireCommitRollback(t *testing.T, tx *transaction, want error) {
	t.Helper()
	path := tx.root.Name()
	before := treeSnapshot(t, filepath.Join(path, ".skill"))
	if err := tx.commit(); !errors.Is(err, want) {
		t.Fatalf("commit returned %v, want %v", err, want)
	}
	requireRollback(t, path, before)
}

func TestRecoveryResumesAnInterruptedRollback(t *testing.T) {
	tx := testTransaction(t)
	path := tx.root.Name()
	installTestChanges(t, tx, len(tx.changes))
	// Recovery was interrupted after undoing the new installation.
	last := len(tx.changes) - 1
	if err := tx.restore(last); err != nil {
		t.Fatal(err)
	}
	absent(t, path, ".skill/other.md")
	writeTestFile(t, path, ".skill/other.md", "independent worktree file")

	if err := recoverTransaction(tx.root); err != nil {
		t.Fatal(err)
	}
	requireContents(t, path, ".skill/owned.md", "previous")
	requireContents(t, path, ".skill/other.md", "independent worktree file")
	absent(t, path, pendingDirectory)
	absent(t, path, finishedDirectory)
}

func TestRecoveryRestoresManagedSkillLinks(t *testing.T) {
	requireSymlinks(t)
	root := testProjectWithConfig(t, defaultTestConfig)
	command(t, root, "load", "review")
	before := treeSnapshot(t, root)
	tx := openTestTransaction(t, root)
	old := readTestState(t, tx.root)
	items := itemSources{"implement": {filepath.Join(tx.root.Name(), "library", "implement"), skillModeLink}}
	placement := tx.planner(digestWithPermissions)
	if _, _, err := placement.prepare(old.managedTargets(), []string{".skill"}, items); err != nil {
		t.Fatal(err)
	}
	installTestChanges(t, tx, len(tx.changes))
	absent(t, root, ".skill/code-review")
	requireContents(t, root, ".skill/implement/SKILL.md", "Implement skill\n")

	requireRecoveredTree(t, tx, before)
}

func TestRecoveryRejectsSymlinkInDestinationPath(t *testing.T) {
	for _, tc := range []struct {
		name      string
		installed bool
	}{
		{"after backup", false},
		{"after installation", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := testTransaction(t)
			root := tx.root.Name()
			before := treeSnapshot(t, filepath.Join(root, ".skill"))
			writeTestFile(t, root, "personal/owned.md", "Independent file")
			if tc.installed {
				installTestChanges(t, tx, 1)
			} else {
				interruptAfterBackup(t, tx)
			}
			if err := tx.root.Rename(".skill", "moved-skills"); err != nil {
				t.Fatal(err)
			}
			symlinkTest(t, filepath.Join(root, "personal"), filepath.Join(root, ".skill"))
			interrupted := treeSnapshot(t, root)

			if err := recoverTransaction(tx.root); err == nil || !strings.Contains(err.Error(), "symbolic link") {
				t.Fatalf("expected rollback to report the symbolic link, got %v", err)
			}
			requireTreeUnchanged(t, root, interrupted)

			if err := tx.root.Remove(".skill"); err != nil {
				t.Fatal(err)
			}
			if err := tx.root.Rename("moved-skills", ".skill"); err != nil {
				t.Fatal(err)
			}
			if err := recoverTransaction(tx.root); err != nil {
				t.Fatal(err)
			}
			requireRollback(t, root, before)
			requireContents(t, root, "personal/owned.md", "Independent file")
		})
	}
}

func interruptAfterBackup(t *testing.T, tx *transaction) {
	t.Helper()
	installTestChanges(t, tx, 0)
	if err := tx.root.Rename(tx.changes[0].Path, tx.backupPath(0)); err != nil {
		t.Fatal(err)
	}
}

// Leave the journal in place to simulate an interruption before commit finishes.
func requireSingleStagedFile(t *testing.T, tx *transaction, want string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(tx.root.Name(), tx.dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected only one staged item, got %v", entries)
	}
	requireContents(t, tx.root.Name(), filepath.Join(tx.dir, entries[0].Name()), want)
}

func requireRecoveredTree(t *testing.T, tx *transaction, before map[string]treeEntry) {
	t.Helper()
	if err := recoverTransaction(tx.root); err != nil {
		t.Fatal(err)
	}
	requireTreeUnchanged(t, tx.root.Name(), before)
}

func installTestChanges(t *testing.T, tx *transaction, count int) {
	t.Helper()
	if err := tx.publishJournal(); err != nil {
		t.Fatal(err)
	}
	for i := range count {
		if err := tx.apply(i); err != nil {
			t.Fatalf("apply test change %d: %v", i, err)
		}
	}
}

func requireRollback(t *testing.T, root string, before map[string]treeEntry) {
	t.Helper()
	requireTreeUnchanged(t, filepath.Join(root, ".skill"), before)
	absent(t, root, pendingDirectory)
	absent(t, root, finishedDirectory)
}

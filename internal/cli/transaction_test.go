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
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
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

func testTransaction(t *testing.T) *transaction {
	t.Helper()
	path := t.TempDir()
	writeTestFile(t, path, ".skill/owned.md", "previous")
	tx := openTestTransaction(t, path)
	if err := tx.stageFile(filepath.Join(".skill", "owned.md"), []byte("replacement"), 0o644, true); err != nil {
		t.Fatal(err)
	}
	if err := tx.stageFile(filepath.Join(".skill", "other.md"), []byte("new skill"), 0o644, false); err != nil {
		t.Fatal(err)
	}
	return tx
}

func TestCommitRollsBackWhenInstallingFails(t *testing.T) {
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
	if err := restoreChange(tx.root, last, tx.changes[last]); err != nil {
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
	root := testProject(t)
	symlinkTest(t, filepath.Join(root, "library"), filepath.Join(root, "link-probe"))
	writeTestFile(t, root, configFilename, defaultTestConfig)
	command(t, root, "load", "review")
	before := treeSnapshot(t, root)
	tx := openTestTransaction(t, root)
	cfg, err := readConfig(tx.root)
	if err != nil {
		t.Fatal(err)
	}
	old, err := readState(tx.root)
	if err != nil {
		t.Fatal(err)
	}
	_, items, err := selectItems(cfg, []string{"implement"})
	if err != nil {
		t.Fatal(err)
	}
	placement := itemPlanner{root: tx.root, rootPath: tx.root.Name(), scope: digestWithPermissions, link: cfg.SkillMode == skillModeLink, tx: tx}
	if _, _, err := placement.prepare(old.managedTargets(), cfg.Targets, items); err != nil {
		t.Fatal(err)
	}
	installTestChanges(t, tx, len(tx.changes))
	absent(t, root, ".skill/code-review")
	requireContents(t, root, ".skill/implement/SKILL.md", "Implement skill\n")

	if err := recoverTransaction(tx.root); err != nil {
		t.Fatal(err)
	}
	requireTreeUnchanged(t, root, before)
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
				installTestChanges(t, tx, 0)
				if err := tx.root.Rename(tx.changes[0].Path, backupPath(0)); err != nil {
					t.Fatal(err)
				}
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

// Leave the journal in place to simulate an interruption before commit finishes.
func installTestChanges(t *testing.T, tx *transaction, count int) {
	t.Helper()
	if err := tx.publishJournal(); err != nil {
		t.Fatal(err)
	}
	if err := tx.applyChanges(count); err != nil {
		t.Fatal(err)
	}
}

func requireRollback(t *testing.T, root string, before map[string]treeEntry) {
	t.Helper()
	requireTreeUnchanged(t, filepath.Join(root, ".skill"), before)
	absent(t, root, pendingDirectory)
	absent(t, root, finishedDirectory)
}

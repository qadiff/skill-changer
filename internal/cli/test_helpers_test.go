package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

func openTestRoot(t *testing.T, path string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func readTestState(t *testing.T, root *os.Root) loadState {
	t.Helper()
	state, err := readState(root)
	if err != nil {
		t.Fatal(err)
	}
	if state.file == nil {
		t.Fatal("expected saved load state")
	}
	return state
}

// Fail at setup if the fixture no longer contains the intended edit.
func replaceOnce(t *testing.T, text, old, replacement string) string {
	t.Helper()
	if strings.Count(text, old) != 1 {
		t.Fatalf("expected exactly one %q in fixture:\n%s", old, text)
	}
	return strings.Replace(text, old, replacement, 1)
}

func writeTestFile(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func removeTestFile(t *testing.T, root, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(root, name)); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, root, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func requireContents(t *testing.T, root, name, want string) {
	t.Helper()
	if got := readTestFile(t, root, name); got != want {
		t.Fatalf("%s = %q, want %q", name, got, want)
	}
}

func toggleGroupWrite(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions are required")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, info.Mode().Perm()^0o020); err != nil {
		t.Fatal(err)
	}
}

func requireFilePermissions(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s permissions = %o, want %o", path, got, want)
	}
}

func absent(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be absent, got %v", name, err)
		}
	}
}

func symlinkTest(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && !errors.Is(err, os.ErrExist) {
			t.Skipf("symbolic links unavailable: %v", err)
		}
		t.Fatal(err)
	}
}

func requireSymlinks(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	symlinkTest(t, dir, filepath.Join(dir, "probe"))
}

func command(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	return commandResult(t, cwd, nil, args...)
}

func commandResult(t *testing.T, cwd string, wantErr error, args ...string) string {
	t.Helper()
	var out, stderr strings.Builder
	err := run(cwd, args, &out, &stderr, "")
	if !errors.Is(err, wantErr) {
		t.Fatalf("%v error = %v, want %v, stderr = %q, stdout = %q", args, err, wantErr, stderr.String(), out.String())
	}
	// Git writes progress to stderr even on a successful worktree add.
	if stderr.Len() != 0 && (len(args) == 0 || args[0] != "worktree") {
		t.Fatalf("%v unexpected stderr: %q", args, stderr.String())
	}
	return out.String()
}

func decodeTestJSON[T any](t *testing.T, text string) T {
	t.Helper()
	if !json.Valid([]byte(text)) {
		t.Fatalf("invalid JSON: %q", text)
	}
	var value T
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode JSON: %v\n%s", err, text)
	}
	return value
}

// Compare the public JSON fields independently of the CLI's struct tags.
func requireJSON(t *testing.T, got, want string) {
	t.Helper()
	if !reflect.DeepEqual(decodeTestJSON[any](t, got), decodeTestJSON[any](t, want)) {
		t.Fatalf("got JSON:\n%s\nwant:\n%s", got, want)
	}
}

func requireCommandError(t *testing.T, cwd, message string, args ...string) {
	t.Helper()
	err := run(cwd, args, io.Discard, io.Discard, "")
	if err == nil || !strings.Contains(err.Error(), message) {
		t.Fatalf("%v: got %v, want error containing %q", args, err, message)
	}
}

func requireUnchangedAfterError(t *testing.T, root, message string, args ...string) {
	t.Helper()
	before := treeSnapshot(t, root)
	requireCommandError(t, root, message, args...)
	requireTreeUnchanged(t, root, before)
}

func runConcurrently(t *testing.T, cwd string, commands ...[]string) {
	t.Helper()
	start := make(chan struct{})
	failures := make([]error, len(commands))
	var workers sync.WaitGroup
	for i, args := range commands {
		workers.Go(func() {
			<-start
			if err := run(cwd, args, io.Discard, io.Discard, ""); err != nil {
				failures[i] = fmt.Errorf("%v: %w", args, err)
			}
		})
	}
	close(start)
	workers.Wait()
	if err := errors.Join(failures...); err != nil {
		t.Fatal(err)
	}
}

func assertIncludes(t *testing.T, content string, phrases ...string) {
	t.Helper()
	for _, phrase := range phrases {
		if !strings.Contains(content, phrase) {
			t.Errorf("missing %q in %q", phrase, content)
		}
	}
}

func assertExcludes(t *testing.T, content string, phrases ...string) {
	t.Helper()
	for _, phrase := range phrases {
		if strings.Contains(content, phrase) {
			t.Errorf("unexpected %q in %q", phrase, content)
		}
	}
}

type treeEntry struct {
	mode    fs.FileMode
	content string
}

func treeSnapshot(t *testing.T, root string) map[string]treeEntry {
	t.Helper()
	snapshot := make(map[string]treeEntry)
	if err := fs.WalkDir(os.DirFS(root), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		file := treeEntry{mode: info.Mode()}
		switch {
		case info.Mode().IsRegular():
			file.content = readTestFile(t, root, name)
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(filepath.Join(root, name))
			if err != nil {
				return err
			}
			file.content = target
		}
		snapshot[name] = file
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func requireTreeUnchanged(t *testing.T, root string, before map[string]treeEntry) {
	t.Helper()
	after := treeSnapshot(t, root)
	var changes []string
	for path, want := range before {
		if got, exists := after[path]; !exists || got != want {
			changes = append(changes, path)
		}
	}
	for path := range after {
		if _, existed := before[path]; !existed {
			changes = append(changes, path)
		}
	}
	if len(changes) != 0 {
		slices.Sort(changes)
		t.Fatalf("%s changed at %q", root, changes)
	}
}

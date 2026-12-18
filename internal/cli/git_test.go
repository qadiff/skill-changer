package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestWorktreeAddAndStatusUseIndependentRoles(t *testing.T) {
	root := gitTestProject(t)
	command(t, root, "load", "implement", "backend")

	linked := filepath.Join(t.TempDir(), "review  日本語")
	command(t, filepath.Join(root, "library"), "worktree", "add", "--role", "review", "--role=backend",
		"-b", "review", linked)
	assertIncludes(t, readTestFile(t, linked, overrideAgents), "Run pnpm test.", "Report review findings.")
	assertIncludes(t, readTestFile(t, root, overrideAgents), "Implement the change.")
	absent(t, linked, ".skill/implement")
	absent(t, root, ".skill/code-review")
	status := command(t, linked, "status", "--all")
	for _, tc := range []struct {
		path, roles string
		skills      int
	}{
		{root, "implement backend", 2},
		{linked, "review backend", 3},
	} {
		path, err := gitRevParsePath(tc.path, "--show-toplevel")
		if err != nil {
			t.Fatal(err)
		}
		requireStatusRow(t, status, path, tc.roles, tc.skills)
	}
	if output := gitTest(t, linked, "status", "--porcelain"); output != "" {
		t.Fatalf("load changed tracked state: %s", output)
	}
}

func TestWorktreeRecoversInheritedClaudeImport(t *testing.T) {
	root := gitTestProject(t)
	writeTestFile(t, root, configFilename, testConfig+`
[roles.review.claude]
mode = "import"

[roles.audit.claude]
mode = "import"

[roles.writer.claude]
source = ".skill-changer/review/CLAUDE.md"
mode = "copy"
`)
	writeTestFile(t, root, ".skill-changer/review/CLAUDE.md", "Review instructions\n")
	writeTestFile(t, root, ".skill-changer/audit/CLAUDE.md", "Audit instructions\n")
	command(t, root, "load", "review")
	const review = "@.skill-changer/review/CLAUDE.md"
	requireContents(t, root, claudeFilename, expectedImport(review, "\n"))
	gitTest(t, root, "add", configFilename, claudeFilename, ".skill-changer")
	gitTest(t, root, "-c", "user.name=Skill Changer", "-c", "user.email=skill@example.invalid",
		"commit", "--quiet", "-m", "Track Claude instructions")

	for _, tc := range []struct {
		name string
		args []string
		line string
	}{
		{"disabled", []string{"load", "implement"}, ""},
		{"unload without state", []string{"unload"}, ""},
		{"different import", []string{"load", "audit"}, "@.skill-changer/audit/CLAUDE.md"},
		{"same import", []string{"load", "review"}, review},
	} {
		t.Run(tc.name, func(t *testing.T) {
			linked := filepath.Join(t.TempDir(), "linked")
			gitTest(t, root, "worktree", "add", "--detach", linked)
			absent(t, linked, stateFilename, overrideAgents)
			requireContents(t, linked, claudeFilename, expectedImport(review, "\n"))

			command(t, linked, tc.args...)
			want := ""
			if tc.line != "" {
				want = expectedImport(tc.line, "\n")
				requireStatusVerification(t, linked)
			}
			requireContents(t, linked, claudeFilename, want)
			if tc.line != "" {
				requireUnchangedAfterError(t, linked, "personal instructions", "load", "writer")
			}
			command(t, linked, "unload")
			requireContents(t, linked, claudeFilename, "")
		})
	}
	requireContents(t, root, claudeFilename, expectedImport(review, "\n"))
}

func TestWorktreeAddRejectsIncompleteArguments(t *testing.T) {
	root := t.TempDir()
	const synopsis = "skill-changer worktree add --role <role> [--role <role> ...] <git worktree add arguments>"
	const usageError = "usage: " + synopsis
	assertIncludes(t, command(t, root, "--help"), "\n  "+synopsis+"\n")
	for _, tc := range []struct {
		name, message string
		args          []string
	}{
		{"missing subcommand", usageError, nil},
		{"missing role flag", usageError, []string{"add", "--detach", "linked"}},
		{"missing git arguments", usageError, []string{"add", "--role", "review"}},
		{"missing role name", "--role requires a name", []string{"add", "--role"}},
		{"empty role name", "--role requires a name", []string{"add", "--role=", "linked"}},
		{"git flag after role flag", "--role requires a name", []string{"add", "--role", "--detach", "linked"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireUnchangedAfterError(t, root, tc.message, append([]string{"worktree"}, tc.args...)...)
		})
	}
}

func TestWorktreeAddCanRetryAfterGitError(t *testing.T) {
	root := gitTestProject(t)
	worktrees := t.TempDir()
	linked := filepath.Join(worktrees, "linked")
	requireCommandError(t, root, "git worktree add:", "worktree", "add", "--role", "review", linked, "main")
	absent(t, worktrees, "linked")

	command(t, root, "worktree", "add", "--role", "review", "--detach", linked, "main")
	source := readTestFile(t, linked, "library/code-review/SKILL.md")
	requireContents(t, linked, ".skill/code-review/SKILL.md", source)
}

func TestAddedWorktree(t *testing.T) {
	before := []string{"main", "old"}
	// Existing worktrees can disappear or change order during creation.
	if path, err := addedWorktree(before, []string{"review", "main"}); err != nil || path != "review" {
		t.Fatalf("expected review, got %q, %v", path, err)
	}
	for _, tc := range []struct {
		after   []string
		message string
	}{
		{[]string{"old", "main"}, "0 newly available worktrees"},
		{[]string{"main", "review", "implement"}, "2 newly available worktrees"},
	} {
		t.Run(tc.message, func(t *testing.T) {
			path, err := addedWorktree(before, tc.after)
			if path != "" || err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected no path and error containing %q, got %q, %v", tc.message, path, err)
			}
		})
	}
}

func TestLoadAndStatusHandleGitRootWithTrailingCarriageReturn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows directory names cannot contain carriage returns")
	}
	root := gitTestProject(t)
	path := filepath.Join(t.TempDir(), "project\r")
	if err := os.Rename(root, path); err != nil {
		t.Fatal(err)
	}
	command(t, filepath.Join(path, "library"), "load", "review")
	requireContents(t, path, ".skill/code-review/SKILL.md", "Review skill\n")
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	requireStatusRow(t, command(t, path, "status", "--all"), strconv.Quote(path), "review", 3)
}

func TestConcurrentWorktreeCreationDoesNotMixRoles(t *testing.T) {
	root := gitTestProject(t)
	worktrees := t.TempDir()
	runConcurrently(t, root,
		[]string{"worktree", "add", "--role", "review", "-b", "review", filepath.Join(worktrees, "review")},
		[]string{"worktree", "add", "--role", "implement", "-b", "implement", filepath.Join(worktrees, "implement")},
	)
	review := readTestFile(t, worktrees, "review/"+overrideAgents)
	implementation := readTestFile(t, worktrees, "implement/"+overrideAgents)
	assertIncludes(t, review, "Report review findings.")
	assertExcludes(t, review, "Implement the change.")
	assertIncludes(t, implementation, "Implement the change.")
	assertExcludes(t, implementation, "Report review findings.")
}

func initTestGitRepo(t *testing.T, root string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is required for the worktree integration test")
	}
	// Keep user ignore rules, line endings and hooks out of fixture commits.
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("GIT_CONFIG_PARAMETERS", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	gitTest(t, root, "init", "--quiet", "--template=", "-b", "main")
}

func gitTestProject(t *testing.T) string {
	t.Helper()
	root := testProject(t)
	initTestGitRepo(t, root)
	gitTest(t, root, "add", ".")
	gitTest(t, root, "-c", "user.name=Skill Changer", "-c", "user.email=skill@example.invalid",
		"commit", "--quiet", "-m", "Initial")
	return root
}

func gitTest(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	out, err := gitOutput(cwd, args...)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func requireStatusRow(t *testing.T, output, path, roles string, skills int) {
	t.Helper()
	suffix := " " + strconv.Itoa(skills)
	for line := range strings.SplitSeq(output, "\n") {
		summary, hasPath := strings.CutPrefix(line, path+" ")
		shownRoles, hasCount := strings.CutSuffix(summary, suffix)
		if hasPath && hasCount && strings.TrimSpace(shownRoles) == roles {
			return
		}
	}
	t.Errorf("status lacks roles %q and %d skills for %q: %q", roles, skills, path, output)
}

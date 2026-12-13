package cli

import (
	"io"
	"strings"
	"testing"
)

func TestFlagCommandUsage(t *testing.T) {
	root := t.TempDir()
	before := treeSnapshot(t, root)
	generalHelp := command(t, root, "--help")
	for _, tc := range []struct{ command, options string }{
		{"init", "[--agent codex|claude|both] [--source <directory>] [--mode link|copy] [--gitignore] [--force]"},
		{"roles", "[--verbose] [--json]"},
		{"status", "[--all] [--json] [--verify]"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			synopsis := "skill-changer " + tc.command + " " + tc.options
			assertIncludes(t, generalHelp, "\n  "+synopsis+"\n")
			var stdout, stderr strings.Builder
			err := run(root, []string{tc.command, "--help"}, &stdout, &stderr, "")
			if err != nil || stdout.String() != "usage: "+synopsis+"\n" || stderr.Len() != 0 {
				t.Fatalf("--help: stdout %q, stderr %q, error %v", stdout.String(), stderr.String(), err)
			}
			requireCommandError(t, root, "usage: "+synopsis, tc.command, "extra")
			requireCommandError(t, root, "usage: "+synopsis, tc.command, "--unknown")
			requireTreeUnchanged(t, root, before)
		})
	}
	requireUnchangedAfterError(t, root, "usage: skill-changer roles", "roles", "--verbose", "--json")
}

func TestVersionCommand(t *testing.T) {
	root := t.TempDir()
	for _, flag := range []string{"version", "--version", "-v"} {
		var out strings.Builder
		const version = "v1.2.3"
		if err := run(root, []string{flag}, &out, io.Discard, version); err != nil {
			t.Fatal(err)
		}
		if got, want := out.String(), "skill-changer "+version+"\n"; got != want {
			t.Fatalf("%s returned %q, want %q", flag, got, want)
		}
	}
	requireCommandError(t, root, "usage: skill-changer version", "version", "extra")
}

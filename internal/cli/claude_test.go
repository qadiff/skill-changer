package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// Keep the expected on-disk format independent of the production renderer.
const claudeImportBlock = `<!-- skill-changer:claude-import:begin -->
@AGENTS.override.md
<!-- skill-changer:claude-import:end -->
`

var claudeImportBlockCRLF = strings.ReplaceAll(claudeImportBlock, "\n", "\r\n")

func expectedImport(line, newline string) string {
	block := strings.Replace(claudeImportBlock, "@AGENTS.override.md", line, 1)
	return strings.ReplaceAll(block, "\n", newline)
}

func applyClaudeImport(t *testing.T, root, line string, previous *claudeImportState) *claudeImportState {
	t.Helper()
	tx := openTestTransaction(t, root)
	defer tx.discardStaging()
	state, err := prepareClaudeImport(tx, line, previous)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.commit(); err != nil {
		t.Fatal(err)
	}
	return state
}

func TestPlanClaudeImportPreservesExistingBody(t *testing.T) {
	for _, tc := range []struct{ name, body, newline, separator string }{
		{"empty", "", "\n", ""},
		{"missing final newline", "User instructions", "\n", "\n"},
		{"CRLF", "\r\nUser instructions\r\n  \t\r\n", "\r\n", ""},
		{"CRLF without final newline", "# Notes\r\nUser instructions", "\r\n", "\r\n"},
		{"mixed line endings", "# Notes\r\nUser instructions\n", "\n", ""},
		{"trailing carriage return", "User instructions\r", "\n", "\n"},
		{"trailing blank line", "User instructions\n\n", "\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.body + tc.separator + expectedImport(claudeImportLine, tc.newline)
			wantState := claudeImportState{Line: claudeImportLine, Separator: tc.separator}
			body := tc.body
			var state *claudeImportState
			for _, step := range []string{"add", "reapply"} {
				var err error
				body, state, err = planClaudeImport(body, claudeImportLine, true, state)
				if err != nil || body != want || state == nil || *state != wantState {
					t.Fatalf("%s import = %q, state = %#v, error = %v, want %q and %#v", step, body, state, err, want, wantState)
				}
			}
			body, state, err := planClaudeImport(body, "", true, state)
			if err != nil || body != tc.body || state != nil {
				t.Fatalf("remove import = %q, state = %#v, error = %v, want %q", body, state, err, tc.body)
			}
		})
	}
}

func TestClaudeImportCreatedFileAndUserAdditions(t *testing.T) {
	for _, tc := range []struct{ name, user string }{
		{"managed block only", ""},
		{"user text after the block", "User additions\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			state := applyClaudeImport(t, root, claudeImportLine, nil)
			if state == nil || !state.Created {
				t.Fatal("missing created-file ownership")
			}
			if tc.user != "" {
				writeTestFile(t, root, claudeFilename, claudeImportBlock+tc.user)
			}
			applyClaudeImport(t, root, "", state)
			if tc.user == "" {
				absent(t, root, claudeFilename)
			} else {
				requireContents(t, root, claudeFilename, tc.user)
			}
		})
	}
}

func TestClaudeImportPreservesFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file permissions are required")
	}
	root := t.TempDir()
	writeTestFile(t, root, claudeFilename, "Existing notes\n")
	path := filepath.Join(root, claudeFilename)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	var previous *claudeImportState
	for _, line := range []string{claudeImportLine, ""} {
		previous = applyClaudeImport(t, root, line, previous)
		requireFilePermissions(t, path, 0o600)
	}
}

func TestClaudeImportManualAndInheritedImports(t *testing.T) {
	root := t.TempDir()
	manual := "# Instructions\r\n@AGENTS.override.md\r\n"
	writeTestFile(t, root, claudeFilename, manual)
	if state := applyClaudeImport(t, root, claudeImportLine, nil); state != nil {
		t.Fatal("manual import should remain unmanaged")
	}
	requireContents(t, root, claudeFilename, manual)
	applyClaudeImport(t, root, "", nil)
	requireContents(t, root, claudeFilename, manual)
	writeTestFile(t, root, claudeFilename, claudeImportBlock)
	state := applyClaudeImport(t, root, claudeImportLine, nil)
	if state == nil || state.Created {
		t.Fatal("inherited block must not own the file")
	}
	applyClaudeImport(t, root, "", state)
	requireContents(t, root, claudeFilename, "")
}

func TestInheritedClaudeImportPreservesSurroundingText(t *testing.T) {
	const inherited = `@library/Review\ guide.md`
	const requested = "@library/Audit.md"
	const before = "# Project\r\n"
	const notes = "More notes"
	block := expectedImport(inherited, "\r\n")
	for _, tc := range []struct {
		name, after, line, want string
		state                   *claudeImportState
	}{
		{"unload", notes, "", before + notes, nil},
		{"reuse", notes, inherited, before + block + notes, &claudeImportState{Line: inherited}},
		{"replace", notes, requested, before + notes + "\r\n" + expectedImport(requested, "\r\n"),
			&claudeImportState{Line: requested, Separator: "\r\n"}},
		{"manual import", requested + "\r\n", requested, before + requested + "\r\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, state, err := planClaudeImport(before+block+tc.after, tc.line, true, nil)
			if err != nil || body != tc.want || !reflect.DeepEqual(state, tc.state) {
				t.Fatalf("import = %q, state = %#v, error = %v, want %q and %#v", body, state, err, tc.want, tc.state)
			}
			body, state, err = planClaudeImport(body, "", true, state)
			if want := before + tc.after; err != nil || body != want || state != nil {
				t.Fatalf("remove import = %q, state = %#v, error = %v, want %q", body, state, err, want)
			}
		})
	}
}

func TestClaudeImportRejectsMalformedMarkersWithoutStaging(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"missing end marker", claudeImportBegin},
		{"missing begin marker", claudeImportEnd},
		{"duplicate block", claudeImportBlock + claudeImportBlock},
		{"edited block", claudeImportBegin + "\nUser edit\n" + claudeImportEnd + "\n"},
		{"inline text after path", expectedImport("@a.md additional text", "\n")},
		{"empty path", expectedImport("@", "\n")},
		{"inline marker", "prefix" + claudeImportBlock},
		{"extra marker", claudeImportBlock + "<!-- skill-changer:claude-import:other -->"},
		{"mixed block line endings", strings.Replace(claudeImportBlock, "\n", "\r\n", 1)},
		{"text attached to end marker", strings.TrimSuffix(claudeImportBlock, "\n") + "inline text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, claudeFilename, tc.body)
			tx := openTestTransaction(t, root)
			for _, line := range []string{claudeImportLine, ""} {
				for _, prior := range []*claudeImportState{nil, {}} {
					if _, err := prepareClaudeImport(tx, line, prior); err == nil {
						t.Errorf("accepted malformed markers with line=%q and prior=%+v", line, prior)
					}
				}
			}
			if len(tx.changes) != 0 {
				t.Fatal("staged changes for malformed markers")
			}
			requireContents(t, root, claudeFilename, tc.body)
		})
	}
}

func TestClaudeImportDisabledWithoutStateSkipsDestination(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, claudeFilename), 0o755); err != nil {
		t.Fatal(err)
	}
	applyClaudeImport(t, root, "", nil)
}

func TestClaudeImportRemovalKeepsUserTextAfterBlock(t *testing.T) {
	for _, tc := range []struct{ name, original, separator string }{
		{"LF separator, reformatted block", "Existing notes", "\n"},
		{"CRLF separator", "# Notes\r\nExisting notes", "\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, claudeFilename, tc.original)
			state := applyClaudeImport(t, root, claudeImportLine, nil)
			prefix := tc.original + tc.separator
			addition := "More notes" + tc.separator
			writeTestFile(t, root, claudeFilename, prefix+claudeImportBlockCRLF+addition)

			applyClaudeImport(t, root, "", state)
			requireContents(t, root, claudeFilename, prefix+addition)
		})
	}
}

func TestClaudeImportRecognizesBlockWithoutFinalNewline(t *testing.T) {
	for _, tc := range []struct{ name, newline string }{{"LF", "\n"}, {"CRLF", "\r\n"}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			notes := "Existing notes" + tc.newline
			block := strings.ReplaceAll(strings.TrimSuffix(claudeImportBlock, "\n"), "\n", tc.newline)
			writeTestFile(t, root, claudeFilename, notes+block)

			state := applyClaudeImport(t, root, claudeImportLine, nil)
			requireContents(t, root, claudeFilename, notes+block)
			applyClaudeImport(t, root, "", state)
			requireContents(t, root, claudeFilename, notes)
		})
	}
}

package cli

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func TestLoadMergesSettingDefaults(t *testing.T) {
	for _, tc := range []struct {
		path, defaults, existing, want string
	}{
		{
			".mcp.json",
			`{"optional":true,"mcpServers":{"common":{"url":"default"},"project":{"type":"http","url":"replace"}}}`,
			`{"optional":null,"large":9007199254740993,"mcpServers":{"project":{"command":"keep"}}}`,
			`{"optional":null,"large":9007199254740993,"mcpServers":{"common":{"url":"default"},"project":{"command":"keep"}}}`,
		},
		{
			".claude/settings.json",
			`{"permissions":{"defaultMode":"default","allow":["Write"]},"language":"japanese"}`,
			`{"permissions":{"defaultMode":"keep","allow":[]}}`,
			`{"permissions":{"defaultMode":"keep","allow":[]},"language":"japanese"}`,
		},
		{
			".codex/config.toml",
			`approval_policy = 'default'
[analytics]
enabled = false
[mcp_servers.shared]
url = 'default'
[mcp_servers.project]
url = 'replace'`,
			`approval_policy = 'keep'
[mcp_servers.project]
command = 'keep'`,
			`approval_policy = 'keep'
[analytics]
enabled = false
[mcp_servers.shared]
url = 'default'
[mcp_servers.project]
command = 'keep'`,
		},
	} {
		t.Run(tc.path, func(t *testing.T) {
			root := testSettingsProject(t, tc.path, tc.defaults, tc.existing)

			command(t, root, "load", "review")
			file := readTestFile(t, root, tc.path)
			got, want := parseTestSettings(t, tc.path, file), parseTestSettings(t, tc.path, tc.want)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s = %s, want settings equivalent to %s", tc.path, file, tc.want)
			}
			command(t, root, "load", "review")
			requireContents(t, root, tc.path, file)
		})
	}
}

func testSettingsProject(t *testing.T, path, defaults, existing string) string {
	t.Helper()
	root := configOnlyProject(t, fmt.Sprintf(`source = "library"
[roles.review]
[settings]
%q = "library/defaults"
`, path))
	writeTestFile(t, root, "library/defaults", defaults)
	if existing != "" {
		writeTestFile(t, root, path, existing)
	}
	return root
}

func parseTestSettings(t *testing.T, path, content string) map[string]any {
	t.Helper()
	var settings map[string]any
	if filepath.Ext(path) == ".toml" {
		if err := toml.Unmarshal([]byte(content), &settings); err != nil {
			t.Fatalf("parse TOML in %s: %v", path, err)
		}
		return settings
	}
	if !json.Valid([]byte(content)) {
		t.Fatalf("invalid JSON in %s: %q", path, content)
	}
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	if err := decoder.Decode(&settings); err != nil {
		t.Fatalf("parse JSON in %s: %v", path, err)
	}
	return settings
}

func TestInvalidSettingsLeaveLoadUnapplied(t *testing.T) {
	for _, tc := range []struct{ name, data string }{
		{"multiple objects", `{"x":1} {"y":2}`},
		{"trailing non-JSON whitespace", "{\"x\":1}\u00a0"},
		{"null", `null`},
		{"array", `[]`},
		{"incomplete object", `{"x":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testProjectWithConfig(t, testConfig+`
[settings]
".claude/settings.json" = "good"
".mcp.json" = "bad"
`)
			writeTestFile(t, root, lockFilename, "")
			writeTestFile(t, root, "good", `{}`)
			writeTestFile(t, root, "bad", tc.data)
			requireUnchangedAfterError(t, root, "invalid settings source", "load", "review")
		})
	}
}

func TestLoadPreservesSettingsBytesWhenNoMergeIsNeeded(t *testing.T) {
	for _, tc := range []struct{ name, path, defaults, existing string }{
		{"new JSON file", ".mcp.json", " { \"key\": 9007199254740993 }\r\n\t ", ""},
		{"existing TOML file", ".codex/config.toml", "enabled = true\n", "# Project choice\r\nenabled = false\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testSettingsProject(t, tc.path, tc.defaults, tc.existing)
			command(t, root, "load", "review")
			requireContents(t, root, tc.path, cmp.Or(tc.existing, tc.defaults))
		})
	}
}

func TestLoadPreservesTOMLSettingsCommentsWhenMerging(t *testing.T) {
	const path = ".codex/config.toml"
	for _, tc := range []struct{ name, defaults, existing, want string }{
		{
			name:     "root and table comments with CRLF",
			defaults: "enabled = true\n[features]\nreview = true\n[analytics]\nenabled = false",
			existing: "# Project config\r\nmodel  =  'keep' # project model\r\n\r\n# Feature choices\r\n[features] # local options\r\nother = [\r\n  'example', # array comment\r\n] # keep array\r\n",
			want:     "# Project config\r\nmodel  =  'keep' # project model\r\nanalytics = {enabled = false}\r\nenabled = true\r\n\r\n# Feature choices\r\n[features] # local options\r\nother = [\r\n  'example', # array comment\r\n] # keep array\r\nreview = true\r\n",
		},
		{
			name: "quoted dotted keys and inline tables",
			defaults: `["a.b".nested]
another = true
["a.b".nested."x.y"]
missing = 'default'
["a.b".nested.empty]
allow = true
`,
			existing: `"a.b" . nested . "x.y" = { keep = '# string' } # inline table
"a.b" . nested . empty = {} # empty table
`,
			want: `"a.b" . nested . "x.y" = {missing = 'default', keep = '# string' } # inline table
"a.b" . nested . empty = {allow = true} # empty table
"a.b".nested.another = true
`,
		},
		{
			name: "implicit parent and end of file comment",
			defaults: `[tool]
mode = 'safe'
[tool.options]
timeout = 2
`,
			existing: `[tool.options.flags]
keep = true
[tool] # declared after its descendant
local = true # last line`,
			want: `[tool.options.flags]
keep = true
[tool] # declared after its descendant
local = true # last line
mode = 'safe'
[tool.options]
timeout = 2
`,
		},
		{
			name: "nested dotted keys relative to a quoted table",
			defaults: `["a.b".child]
extra = 2
["a.b".child.nested]
extra = 3
`,
			existing: `["a.b"]
child.nested.keep = 1 # retain
`,
			want: `["a.b"]
child.nested.keep = 1 # retain
child.extra = 2
child.nested.extra = 3
`,
		},
		{
			name: "array of tables",
			defaults: `[tools.settings]
enabled = true
[features]
new = true
`,
			existing: `[features]
local = "yes"
[[tools]]
name = "local"
[tools.settings]
enabled = false # keep array item
`,
			want: `[features]
local = "yes"
new = true
[[tools]]
name = "local"
[tools.settings]
enabled = false # keep array item
`,
		},
		{
			name:     "multiline inline table with comments",
			defaults: "[features]\nnew = true\n",
			existing: "features = {\n  # local choice\n  keep = 1, # number\n} # feature comment\n",
			want:     "features = {new = true,\n  # local choice\n  keep = 1, # number\n} # feature comment\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testSettingsProject(t, path, tc.defaults, tc.existing)
			for range 2 {
				command(t, root, "load", "review")
				requireContents(t, root, path, tc.want)
			}
		})
	}
}

func TestLoadPreservesWorktreeWhenExistingSettingsAreInvalid(t *testing.T) {
	const path = ".codex/config.toml"
	root := testProjectWithConfig(t, testConfig+fmt.Sprintf("\n[settings]\n%q = 'defaults'\n", path))
	writeTestFile(t, root, "defaults", "enabled = true\n")
	command(t, root, "load", "review")
	writeTestFile(t, root, path, "[incomplete\n")
	requireUnchangedAfterError(t, root, "invalid settings destination", "load", "implement")
}

func TestLoadRejectsOverlappingSettings(t *testing.T) {
	for _, tc := range []struct{ name, target, defaults, message string }{
		{"skill target", ".mcp.json", "defaults", "overlaps skill target"},
		{"settings source", ".skill", ".mcp.json", "overlaps managed output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := fmt.Sprintf("target = %q\n%s\n[settings]\n\".mcp.json\" = %q\n", tc.target, testConfig, tc.defaults)
			root := testProjectWithConfig(t, cfg)
			writeTestFile(t, root, lockFilename, "")
			writeTestFile(t, root, tc.defaults, "{}")
			requireUnchangedAfterError(t, root, tc.message, "load", "review")
		})
	}
}

func TestSettingsSourceCannotDependOnRemovedSkills(t *testing.T) {
	for _, target := range []string{".skill", ".new-skills"} {
		t.Run(target, func(t *testing.T) {
			root := testProject(t)
			writeTestFile(t, root, "library/backend/defaults.json", "{}")
			command(t, root, "load", "backend")
			cfg := fmt.Sprintf("target = %q\n", target) + testConfig + `
[settings]
".mcp.json" = ".skill/backend/defaults.json"
`
			writeTestFile(t, root, configFilename, cfg)
			requireUnchangedAfterError(t, root, `settings source for ".mcp.json" overlaps managed output`, "load", "implement")
		})
	}
}

func TestLoadRejectsSettingsSourceScheduledForUpdate(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "review")
	const defaults = "{\"example\":true}\n"
	writeTestFile(t, root, claudeFilename, defaults)
	const settings = "\n[settings]\n'.mcp.json' = 'CLAUDE.md'\n"
	writeTestFile(t, root, configFilename, "claude = true\n"+testConfig+settings)
	requireUnchangedAfterError(t, root, `settings source for ".mcp.json" overlaps managed output`, "load", "implement")

	writeTestFile(t, root, configFilename, testConfig+settings)
	command(t, root, "load", "implement")
	requireContents(t, root, claudeFilename, defaults)
	requireContents(t, root, ".mcp.json", defaults)
}

func TestLoadRejectsSettingsUpdateToAnInstructionSource(t *testing.T) {
	root := testProject(t)
	command(t, root, "load", "review")
	const existing = "{\"existing\":true}\n"
	writeTestFile(t, root, ".mcp.json", existing)
	writeTestFile(t, root, "defaults", `{"additional":true}`)
	cfg := replaceOnce(t, testConfig, `"instructions/implement.md"`, `".mcp.json"`)
	writeTestFile(t, root, configFilename, cfg+"\n[settings]\n'.mcp.json' = 'defaults'\n")
	requireUnchangedAfterError(t, root, `settings destination ".mcp.json" overlaps instruction source`, "load", "implement")

	writeTestFile(t, root, "defaults", `{"existing":false}`)
	command(t, root, "load", "implement")
	requireContents(t, root, ".mcp.json", existing)
	assertIncludes(t, readTestFile(t, root, overrideAgents), existing)
}

func TestLoadUpdatesSettingsBesideSharedInstructions(t *testing.T) {
	root := testProject(t)
	writeTestFile(t, root, ".codex/guidance.md", "Shared Codex guidance.\n")
	writeTestFile(t, root, "defaults", "enabled = true\n")
	cfg := replaceOnce(t, testConfig, `"instructions/common.md"`, `".codex"`)
	writeTestFile(t, root, configFilename, cfg+"\n[settings]\n'.codex/config.toml' = 'defaults'\n")

	command(t, root, "load", "review")
	requireContents(t, root, ".codex/config.toml", "enabled = true\n")
	assertIncludes(t, readTestFile(t, root, overrideAgents), "Shared Codex guidance.")
}

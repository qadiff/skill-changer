package cli

import (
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
			root := testSettingsProject(t, tc.path, tc.defaults)
			writeTestFile(t, root, tc.path, tc.existing)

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

func testSettingsProject(t *testing.T, path, defaults string) string {
	t.Helper()
	root := testProject(t)
	writeTestFile(t, root, "defaults", defaults)
	writeTestFile(t, root, configFilename, testConfig+fmt.Sprintf("\n[settings]\n%q = 'defaults'\n", path))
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
			root := testProject(t)
			writeTestFile(t, root, lockFilename, "")
			writeTestFile(t, root, "good", `{}`)
			writeTestFile(t, root, "bad", tc.data)
			writeTestFile(t, root, configFilename, testConfig+`
[settings]
".claude/settings.json" = "good"
".mcp.json" = "bad"
`)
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
			root := testSettingsProject(t, tc.path, tc.defaults)
			want := tc.defaults
			if tc.existing != "" {
				writeTestFile(t, root, tc.path, tc.existing)
				want = tc.existing
			}
			command(t, root, "load", "review")
			requireContents(t, root, tc.path, want)
		})
	}
}

func TestLoadPreservesWorktreeWhenExistingSettingsAreInvalid(t *testing.T) {
	const path = ".codex/config.toml"
	root := testSettingsProject(t, path, "enabled = true\n")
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
			root := testProject(t)
			writeTestFile(t, root, lockFilename, "")
			writeTestFile(t, root, tc.defaults, "{}")
			cfg := fmt.Sprintf("target = %q\n%s\n[settings]\n\".mcp.json\" = %q\n", tc.target, testConfig, tc.defaults)
			writeTestFile(t, root, configFilename, cfg)
			requireUnchangedAfterError(t, root, tc.message, "load", "review")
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
	cfg := strings.Replace(testConfig, `"instructions/implement.md"`, `".mcp.json"`, 1)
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
	cfg := strings.Replace(testConfig, `"instructions/common.md"`, `".codex"`, 1)
	writeTestFile(t, root, configFilename, cfg+"\n[settings]\n'.codex/config.toml' = 'defaults'\n")

	command(t, root, "load", "review")
	requireContents(t, root, ".codex/config.toml", "enabled = true\n")
	assertIncludes(t, readTestFile(t, root, overrideAgents), "Shared Codex guidance.")
}

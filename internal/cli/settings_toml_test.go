package cli

import "testing"

func TestMergeTOMLDefaultsPreservesFormatting(t *testing.T) {
	const path = ".codex/config.toml"
	const project = "# Project config\r\nmodel  =  'keep' # project model\r\n"
	const features = "\r\n# Feature choices\r\n[features] # local options\r\n" +
		"other = [\r\n  'example', # array comment\r\n] # keep array\r\n"
	for _, tc := range []struct{ name, defaults, existing, want string }{
		{
			name:     "root and table comments with CRLF",
			defaults: "enabled = true\n[features]\nreview = true\n[analytics]\nenabled = false",
			existing: project + features,
			want:     project + "analytics = {enabled = false}\r\nenabled = true\r\n" + features + "review = true\r\n",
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
			defaults := parseTestSettings(t, path, tc.defaults)
			merged, err := settingsTOML.mergeDefaults(path, []byte(tc.existing), defaults)
			if err != nil {
				t.Fatal(err)
			}
			if string(merged) != tc.want {
				t.Fatalf("merged TOML = %q, want %q", merged, tc.want)
			}
			if again, err := settingsTOML.mergeDefaults(path, merged, defaults); err != nil || again != nil {
				t.Fatalf("second merge = %q, %v, want no change", again, err)
			}
		})
	}
}

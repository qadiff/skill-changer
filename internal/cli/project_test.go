package cli

import "testing"

const runtimeIgnore = `!/.skill-changer/
/.skill-changer/state.json
/.skill-changer/load.lock
/.skill-changer/sync.json
/.skill-changer/pending
/.skill-changer/finished
`

const testConfig = "skill_mode = \"copy\"\n" + defaultTestConfig

const multiTargetTestConfig = `targets = [".agents/skills", ".claude/skills"]
claude = true
` + testConfig

const defaultTestConfig = `
source = "library"
agents_base = "instructions/common.md"

[roles.backend]
skills = ["./backend"]

[roles.review]
skills = ["backend", "code-review", "review-checklist.md"]
instructions = "instructions/review.md"

[roles.implement]
skills = ["implement"]
instructions = "instructions/implement.md"

[roles.db-debug]
skills = ["db-debug"]
`

func configOnlyProject(t *testing.T, config string) string {
	t.Helper()
	root := t.TempDir()
	writeTestFile(t, root, configFilename, config)
	return root
}

func testProject(t *testing.T) string {
	t.Helper()
	return testProjectWithConfig(t, testConfig)
}

func testProjectWithConfig(t *testing.T, config string) string {
	t.Helper()
	root := configOnlyProject(t, config)
	files := map[string]string{
		"library/backend/SKILL.md":            "Backend skill\n",
		"library/backend/references/notes.md": "Nested content\n",
		"library/code-review/SKILL.md":        "Review skill\n",
		"library/review-checklist.md":         "Review checklist\n",
		"library/implement/SKILL.md":          "Implement skill\n",
		"library/db-debug/SKILL.md":           "DB debug skill\n",
		"instructions/common.md":              "# Common\n\nRun npm test.\n\nKeep examples current.\n",
		"instructions/review.md":              "Report review findings.\n",
		"instructions/implement.md":           "Implement the change.\n",
		folderAgents:                          "# Common\n\nRun pnpm test.\n\nKeep examples current.\n",
		".gitignore":                          "/.skill/\n" + runtimeIgnore + "/AGENTS.override.md\n",
	}
	for name, content := range files {
		writeTestFile(t, root, name, content)
	}
	return root
}

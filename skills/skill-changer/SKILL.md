---
name: skill-changer
description: Use the skill-changer CLI to list or apply project roles, create a Git worktree with role-specific Agent Skills and instructions, or verify which roles a worktree has loaded.
license: Apache-2.0
---

# Use skill-changer

- Run `skill-changer --help` and `skill-changer --version` to verify the CLI is available and check its version. If it is missing, use the project's installation instructions or the [official releases](https://github.com/qadiff/skill-changer/releases).
- If the project does not have `skill-changer.toml` yet, initialize one with `skill-changer init` (for example, `skill-changer init --agent codex --gitignore` or `--agent both --gitignore`). Run `skill-changer roles` (`--verbose` or `--json`) from the project to inspect configured roles, skills, and instruction sources.
- Apply a requested role in the current worktree with `skill-changer load review`, or create and configure a separate worktree with `skill-changer worktree add --role review -b review-fix ../review-fix`. Substitute the project's role name and the requested branch and path. When setting up a role for a new session, launch the agent from the configured worktree after loading. Use `skill-changer unload` to safely remove managed skills and instruction files, generated `AGENTS.override.md`, and the managed `CLAUDE.md` import while checking for local skill edits and preserving edited instruction sections.
- Inspect saved roles with `skill-changer status --json` or `skill-changer status --all --json`. The output reports each worktree's applied roles, skill names, `target`, and (when loaded) `targets`. Add `--verify` to check files and links on disk. Inspect `verification.issues` on each worktree before retrying. Any finding, including a local instruction edit, results in exit code 1. If Git created the worktree and role setup failed, fix the reported issue and run `skill-changer load` there with the requested roles.

During setup, use `.agents/skills` as `target` for Codex, `.claude/skills` for Claude Code, or `targets = [".agents/skills", ".claude/skills"]` (instead of `target`) for multi-agent repositories. The CLI links to the selected skills by default. Editing a linked skill updates the source. Edits to the generated `AGENTS.override.md` stay in the worktree. Set `mode = "copy"` under `[defaults]` for independent files. Override individual skills with `skills = ["backend", { name = "frontend", mode = "link" }]`.

To manage whole instruction files, set a library-relative `source` and optional `mode` under `[instructions.agents]` or `[instructions.claude]`. Use `mode = "import"` only for Claude to preserve a handwritten `CLAUDE.md`. For generated instructions, use `agents_base` and `claude = true` in place of the respective instruction tables.

For a declared role such as `[roles.review]`, put optional `AGENTS.md`, `CLAUDE.md` and supplemental `instructions.md` in `.skill-changer/review/`. Use `claude = { mode = "import" }` to reference the role file while preserving personal notes. An explicit role source such as `agents = { source = "review/AGENTS.md" }` selects a library file ahead of the role directory. Combined roles must agree on the source and mode for each destination. Commit the role files to share them across worktrees. Keep runtime files out of Git.

Use `sync --dry-run` to preview changes when distributing a source library to a project. If the CLI reports a conflict with local files, inspect it before retrying.

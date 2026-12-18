# skill-changer

[日本語](README.ja.md)

![A puzzled robot at a desk as someone adds another stack of paperwork](docs/media/too-many-skills.jpg)

When you hand off a task, do you include unnecessary instructions?

“Give Codex or Claude Code every skill and let it choose.” With a limited context window, I kept wondering about that approach. For review, I want to give the agent the project's review criteria. For implementation, I want it to have the project's change and test procedures. Those skills vary from project to project.

Would the work improve if I narrowed the choices first? I haven't seen many teams switch skills as part of their everyday workflow, so I built skill-changer to try it. It applies the selected role's skills and instructions to the working directory, so each Git worktree can use a different role.

Try reviewing the same diff with your usual setup and with a review role. Tell me whether the findings or the follow-up work changed. If you've already tried switching skills this way, I'd like to hear what you found.

[![Watch the terminal recording on YouTube](docs/media/skill-changer-demo.gif)](https://youtu.be/8vL4caAbwSM)

## Install

Download the archive for your platform and put `skill-changer` on your PATH. [GitHub Releases](https://github.com/qadiff/skill-changer/releases/latest)

With Go 1.25 or later, run the following.

```sh
go install github.com/qadiff/skill-changer/cmd/skill-changer@latest
```

## Try the demo

With Git installed, run either command from the extracted release or from a source checkout with `skill-changer` on your PATH. Use Git Bash on Windows.

```sh
bash examples/quickstart/demo.sh codex
bash examples/quickstart/demo.sh claude
```

The demo creates separate review and implementation worktrees. If Windows blocks symbolic links, prefix the command with `SKILL_CHANGER_DEMO_MODE=copy`.

## Use your own skills

Put your skills at `library/<skill>/SKILL.md` and run these commands from the project root.

```sh
skill-changer init --agent codex --gitignore
skill-changer load default
skill-changer status
```

`init` puts discovered skills in the `default` role in `skill-changer.toml`. `--gitignore` adds entries for generated paths to `.gitignore`. Use `--agent claude` or `--agent both` to choose targets. For a Dev Container, use `--mode copy`. [Sample configuration](examples/quickstart/project/skill-changer.toml)

Use `skill-changer sync` to copy and update a shared library. Run `skill-changer --help` for all commands, or give your coding agent the CLI's skill. [Agent skill](skills/skill-changer/SKILL.md)

## Choose how to install skills and instructions

In this `skill-changer.toml`, `skill-changer load implement` links `backend`, copies `frontend` to both targets, links the project's `AGENTS.md` to `library/_shared/AGENTS.md`, and adds `@library/_shared/CLAUDE.md` to `CLAUDE.md`.

```toml
source = "library"
targets = [".agents/skills", ".claude/skills"]

[defaults]
mode = "link"

[instructions.agents]
source = "_shared/AGENTS.md"

[instructions.claude]
source = "_shared/CLAUDE.md"
mode = "import"

[roles.implement]
skills = ["backend", { name = "frontend", mode = "copy" }]
```

- Skill names and both instruction sources are relative to the library. An item's `mode` overrides the value in `[defaults]`. Both fall back to `link`. The legacy `skill_mode` key still overrides the default for skills only. Selected roles must agree on the mode for each skill.
- `link` lets you edit the source through the installed path. `copy` installs an independent file or directory. Both modes require a free or previously managed destination. Local changes to a copy can block updates and removal.
- Only `CLAUDE.md` supports `import`. Even in a new worktree that inherits the file, `load` and `unload` update or remove only the marked reference and preserve personal notes.
- To share Codex instructions with Claude, set `claude = true` and omit `[instructions.claude]`. This imports `@AGENTS.override.md` when the CLI generates it, or `@AGENTS.md` when the project or role provides that file directly. Loading skills alone leaves the project's `AGENTS.md` live without generating a copy.
- Use `[instructions.agents]` to install a single file or `agents_base` to merge shared guidance with the project's `AGENTS.md`. For a directory or two files with no matching nonblank lines, the project instructions follow the shared guidance. When the files share lines, local edits take priority during the merge. The CLI keeps the original comparison point across `unload`.

### Choose instruction files per role

Put optional files for each role declared in `skill-changer.toml` under `.skill-changer/<role>/` in the project root. `init` creates an empty directory for each starter role. Create directories for additional roles as needed.

```text
skill-changer.toml
.skill-changer/
  review/
    AGENTS.md
    CLAUDE.md
  implement/
    instructions.md
```

Add this role to the example above. Running `skill-changer load review` links the reviewer's `AGENTS.md` and adds `@.skill-changer/review/CLAUDE.md` to the project's `CLAUDE.md`. A role can select instructions without any skills.

```toml
[roles.review]
claude = { mode = "import" }
```

- For each file, the role's explicit `source` takes priority, followed by the matching file in the role directory, then the shared setting. For example, `agents = { source = "review/AGENTS.md" }` selects a library file. Paths starting with `.skill-changer/` are relative to the project. Role files inherit their mode from `[defaults]`.
- To supplement an existing `AGENTS.md`, put `instructions.md` in the role directory. `load` includes the common instructions in `AGENTS.override.md` because [Codex prefers the override](https://developers.openai.com/codex/guides/agents-md/). An explicit `instructions` path takes precedence. Run `load` again after editing the source to refresh that file.
- You can combine roles that select different destinations. If roles disagree on the source or mode for the same destination, the command stops before installing anything.
- Run `skill-changer roles --verbose` or `skill-changer roles --json` to inspect the files and modes each role selects on its own.

Commit the source files in each role directory to share them across worktrees. If `load` manages the root `AGENTS.md`, add `/AGENTS.md` to `.gitignore`. If an older `.gitignore` excludes `/.skill-changer/`, use the [sample ignore rules](examples/quickstart/project/.gitignore) to exclude only runtime data. The names `state.json`, `load.lock`, `sync.json`, `pending` and `finished` are reserved for that data.

## Check a worktree

`skill-changer status` reports the last applied roles. Use `skill-changer status --verify` to check copies, symbolic links, generated instructions and managed Claude imports on disk. It also reports an unexpected `AGENTS.override.md` that hides a directly installed `AGENTS.md`. To check every worktree in a script, run `skill-changer status --all --verify --json`. Each result includes `verification.ok` and `verification.issues`. The command exits with code 1 if it finds any differences, including advisory notices for local instruction edits.

By default, editing a linked skill changes the library. Edits to the generated `AGENTS.override.md` stay in the worktree. The CLI restores common edits by source file and supplemental edits by role. If the saved state is missing, `load` recovers sections from the generated file and prompts you to check them against the source. When using `init --agent claude` or `both`, omit `--gitignore` and review the suggested entries if you want to track a handwritten `CLAUDE.md`.

`sync` skips nested `.git` and `.skill-changer` entries in the source. It stops if replacing an item would discard local metadata. It treats LF and CRLF as equivalent in UTF-8 text without NUL bytes. Unchanged files keep their line endings and updated files use the source bytes.

## License

Copyright 2026 Qadiff LLC. The CLI, docs, and quickstart use the Apache License 2.0. [LICENSE](LICENSE) · [NOTICE](NOTICE) · [Third-party notices](THIRD_PARTY_NOTICES)

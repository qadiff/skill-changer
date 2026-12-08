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

## License

Copyright 2026 Qadiff LLC. The CLI, docs, and quickstart use the Apache License 2.0. [LICENSE](LICENSE) · [NOTICE](NOTICE) · [Third-party notices](THIRD_PARTY_NOTICES)

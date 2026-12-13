# skill-changer

[English](README.md)

![人間が書類の束を追加し、机の前でどれを読めばよいか困っているロボット](docs/media/too-many-skills.jpg)

仕事を頼むとき、必要のない手順まで渡しますか？

「スキルは全部渡して、AI に選ばせる」。Codex や Claude Code を使う中で、私はこの渡し方が気になっていました。コンテキストには上限があります。レビューならそのプロジェクトのレビュー基準を、実装なら変更やテストの手順を渡したい。プロジェクトが変われば、渡したいスキルも変わります。

初めから仕事に合う候補に絞ったら、結果も変わるんじゃないか。この切り替えを普段の運用に取り入れている例を、僕はまだあまり見かけません。そこで skill-changer を作りました。選んだ role のスキルと指示を作業ディレクトリに適用でき、Git worktree ごとに role を変えられます。

同じ差分を、いつもの設定とレビュー用の role でそれぞれレビューさせてみてください。指摘の内容や、やり直しの手間に違いが出たか教えてほしいです。すでにスキルを切り替えて試した人の結果も聞かせてください。

[![ターミナルの操作動画を YouTube で観る](docs/media/skill-changer-demo.gif)](https://youtu.be/8vL4caAbwSM)

## インストール

環境に合うアーカイブを取得し、`skill-changer` を PATH の通った場所に置きます。 [GitHub Releases](https://github.com/qadiff/skill-changer/releases/latest)

Go 1.25 以降でもインストールできます。

```sh
go install github.com/qadiff/skill-changer/cmd/skill-changer@latest
```

## デモを試す

Git を入れ、展開したリリースのルートで実行します。ソースから試す場合は、`skill-changer` を PATH に置いてリポジトリのルートで実行します。Windows では Git Bash を使います。

```sh
bash examples/quickstart/demo.sh codex
bash examples/quickstart/demo.sh claude
```

レビュー用と実装用の worktree が作られます。Windows でシンボリックリンクを作れない場合は、コマンドの前に `SKILL_CHANGER_DEMO_MODE=copy` を付けます。

## 自分のスキルを使う

`library/<スキル名>/SKILL.md` にスキルを置き、プロジェクトのルートで実行します。

```sh
skill-changer init --agent codex --gitignore
skill-changer load default
skill-changer status
```

`init` は見つけたスキルを `skill-changer.toml` の `default` role に登録します。`--gitignore` は、スキルの配置先などの生成パスを `.gitignore` に追記します。Claude Code は `--agent claude`、両方使う場合は `--agent both` を指定します。Dev Container 向けに実ファイルをコピーするには `--mode copy` を使います。 [設定例](examples/quickstart/project/skill-changer.toml)

共有ライブラリのコピーと更新には `skill-changer sync` を使います。コマンド一覧は `skill-changer --help` で確認でき、エージェントから使う場合は専用スキルを渡せます。 [エージェント向けスキル](skills/skill-changer/SKILL.md)

## スキルと指示書の配置方法を選ぶ

次の `skill-changer.toml` で `skill-changer load implement` を実行すると、両方の配置先に `backend` をリンクし、`frontend` をコピーします。プロジェクトの `AGENTS.md` は `library/_shared/AGENTS.md` へのリンクになり、`CLAUDE.md` には `@library/_shared/CLAUDE.md` が追加されます。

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

- スキル名と各指示書の `source` はライブラリからの相対パスです。個別の `mode` を省略すると `[defaults]` の `mode` が適用されます。どちらも省略した場合は `link` です。従来の `skill_mode` はスキルの既定値だけを上書きします。同じスキルを複数のロールで選ぶ場合は配置方法をそろえてください。
- `link` では配置先から元ファイルを編集できます。`copy` は独立したファイルやディレクトリを作ります。どちらも管理外の既存ファイルは上書きしません。コピーに手元の変更があると、更新や削除を中止することがあります。
- `import` は `CLAUDE.md` 専用です。`CLAUDE.md` の手書き部分を残し、目印の付いた参照だけを管理します。ロールごとに生成した指示を参照する場合は `[instructions.claude]` を省き、従来の `claude = true` を使います。合成が不要で `AGENTS.md` を直接配置するときは、こちらも `@AGENTS.md` を参照します。
- 共通の指示書をそのまま配置する場合は `[instructions.agents]`、手元の指示書と合成する場合は従来の `agents_base` を使います。ロールに `instructions = "…"` を指定すると、[Codex が優先する](https://developers.openai.com/codex/guides/agents-md/) `AGENTS.override.md` に共通部分も含めます。元ファイルを編集したら、再度 `load` して合成結果を更新してください。

### ロールごとに指示書を切り替える

上の設定に次のロールを追加すると、`skill-changer load review` でレビュー用の2ファイルに切り替わり、`skill-changer load implement` で共通設定に戻ります。スキルを指定せずに指示書だけを選ぶこともできます。

```toml
[roles.review]
agents = { source = "review/AGENTS.md", mode = "link" }
claude = { source = "review/CLAUDE.md", mode = "import" }
```

- `agents` と `claude` は片方だけでも指定できます。省略した側には共通設定が適用されます。ロールで指定した側は `agents_base` や `claude = true` よりも優先され、`mode` を省略すると `[defaults]` に従います。
- 複数のロールを選ぶ場合、片方のロールで `agents`、もう片方で `claude` を指定できます。同じ配置先に異なる `source` や `mode` を指定すると、配置前にエラーになります。
- `skill-changer roles --verbose` または `roles --json` で、各ロールを単独で選んだときの指示書と配置方法を確認できます。

## 適用状態を確認する

`skill-changer status` は最後に適用した role を表示します。`skill-changer status --verify` でコピーしたスキル、シンボリックリンク、生成した指示、Claude 用の参照を実ファイルと照合できます。全 worktree をまとめて確認するには `skill-changer status --all --verify --json` を使います。結果は各 worktree の `verification.ok` と `verification.issues` に入ります。指示の手編集に関する注意も含め、差異があれば終了コードは 1 です。

既定のリンク方式でスキルを編集するとライブラリにも反映されます。`AGENTS.override.md` は生成ファイルで、セクションの編集はその worktree に保存されます。管理状態がない場合、`load` は生成ファイルのセクションを復元し、元の指示との照合を促すメッセージを表示します。手書きの `CLAUDE.md` を Git で管理したい場合、`init --agent claude` や `both` では `--gitignore` を省き、表示された除外候補を確認してください。

`sync` はコピー元の各階層で `.git` と `.skill-changer` を除外します。同期先のスキル内にこれらがある場合は、削除を防ぐため処理を停止します。NUL を含まない UTF-8 テキストの LF と CRLF は同じ改行として比較します。改行だけの違いなら同期先を維持し、更新が必要な場合はコピー元の内容をそのまま配置します。

## ライセンス

Copyright 2026 Qadiff LLC。CLI、ドキュメント、サンプルは Apache License 2.0 で配布します。 [LICENSE](LICENSE) · [NOTICE](NOTICE) · [第三者のライセンス表記](THIRD_PARTY_NOTICES)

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

- この例のスキル名と指示書の `source` はライブラリからの相対パスです。個別の `mode` を省略すると `[defaults]` の `mode` が適用されます。どちらも省略した場合は `link` です。従来の `skill_mode` はスキルの既定値だけを上書きします。同じスキルを複数のロールで選ぶ場合は配置方法をそろえてください。
- `link` では配置先から元ファイルを編集できます。`copy` は独立したファイルやディレクトリを作ります。どちらも管理外の既存ファイルは上書きしません。コピーに手元の変更があると、更新や削除を中止することがあります。
- `import` は `CLAUDE.md` 専用です。新しい worktree に引き継いだファイルでも、`load` と `unload` は目印の付いた参照だけを更新・削除し、手書き部分を残します。
- Claude にも Codex と同じ指示を渡すには `[instructions.claude]` を省き、`claude = true` を使います。合成した指示があれば `@AGENTS.override.md`、なければ既存の `AGENTS.md` やロールで配置した `AGENTS.md` を直接参照します。スキルだけを選んだ場合、手元の `AGENTS.md` からコピーを生成しません。
- 共通の指示書をそのまま配置する場合は `[instructions.agents]`、手元の `AGENTS.md` と合成する場合は `agents_base` を使います。ディレクトリを指定した場合や、ファイル同士で空行以外に一致する行がない場合は、共通の指示の後に手元の指示を加えます。一致する行がある場合は、手元の編集を優先して共通の指示の更新を取り込みます。`unload` 後も次回の合成に必要な比較元を保存します。

### ロールごとに指示書を切り替える

`skill-changer.toml` に定義したロールの専用ファイルは、プロジェクト直下の `.skill-changer/<ロール名>/` に置きます。`init` は初期ロールごとに空のフォルダを作ります。後から追加したロールには、必要に応じてフォルダを作ってください。

```text
skill-changer.toml
.skill-changer/
  review/
    AGENTS.md
    CLAUDE.md
  implement/
    instructions.md
```

上の設定に次のロールを追加すると、`skill-changer load review` はレビュー用の `AGENTS.md` をリンクし、プロジェクトの `CLAUDE.md` に `@.skill-changer/review/CLAUDE.md` を追加します。指示書だけのロールも作れます。

```toml
[roles.review]
claude = { mode = "import" }
```

- ファイルごとに、ロールで明示した `source`、ロールフォルダの同名ファイル、共通設定の順で選びます。`agents = { source = "review/AGENTS.md" }` はライブラリを参照します。`.skill-changer/` で始まるパスはプロジェクトからの相対パスです。`mode` を省略するとロール専用ファイルには `[defaults]` が適用されます。
- 既存の `AGENTS.md` に指示を足したい場合は、ロールフォルダに `instructions.md` を置きます。`load` は共通の指示と合成して [Codex が優先する](https://developers.openai.com/codex/guides/agents-md/) `AGENTS.override.md` を生成します。ロールに `instructions` を明示した場合はそのパスが優先されます。元ファイルを編集したら再度 `load` してください。
- 複数のロールを選ぶ場合、片方のロールで `agents`、もう片方で `claude` を指定できます。同じ配置先に異なる `source` や `mode` を指定すると、配置前にエラーになります。
- `skill-changer roles --verbose` または `roles --json` で、各ロールを単独で選んだときの指示書と配置方法を確認できます。

別の worktree でも使う指示書はロールフォルダ内の元ファイルを Git にコミットしてください。ルートの `AGENTS.md` を `load` で切り替える場合は、`.gitignore` に `/AGENTS.md` を追加してください。以前の `.gitignore` に `/.skill-changer/` がある場合は、[サンプルの除外設定](examples/quickstart/project/.gitignore) に合わせて管理用の項目だけを除外します。`state.json`、`load.lock`、`sync.json`、`pending`、`finished` はロールフォルダ名には使えません。

## 適用状態を確認する

`skill-changer status` は最後に適用した role を表示します。`skill-changer status --verify` でコピーしたスキル、シンボリックリンク、生成した指示、Claude 用の参照を実ファイルと照合できます。直接配置した `AGENTS.md` が後から追加された `AGENTS.override.md` に隠れている場合も報告します。全 worktree をまとめて確認するには `skill-changer status --all --verify --json` を使います。結果は各 worktree の `verification.ok` と `verification.issues` に入ります。指示の手編集に関する注意も含め、差異があれば終了コードは 1 です。

既定のリンク方式でスキルを編集するとライブラリにも反映されます。生成した `AGENTS.override.md` の編集はその worktree に保存されます。共通部分の編集は指示書の参照元ごとに、ロールの追加指示の編集はロールごとに復元します。管理状態がない場合、`load` は生成ファイルのセクションを復元し、元の指示との照合を促すメッセージを表示します。手書きの `CLAUDE.md` を Git で管理したい場合、`init --agent claude` や `both` では `--gitignore` を省き、表示された除外候補を確認してください。

`sync` はコピー元の各階層で `.git` と `.skill-changer` を除外します。同期先のスキル内にこれらがある場合は、削除を防ぐため処理を停止します。NUL を含まない UTF-8 テキストの LF と CRLF は同じ改行として比較します。同じスキル内でも、改行だけが違うファイルは同期先の改行を維持し、内容が変わったファイルはコピー元の内容をそのまま配置します。

## ライセンス

Copyright 2026 Qadiff LLC。CLI、ドキュメント、サンプルは Apache License 2.0 で配布します。 [LICENSE](LICENSE) · [NOTICE](NOTICE) · [第三者のライセンス表記](THIRD_PARTY_NOTICES)

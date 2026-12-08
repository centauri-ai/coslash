<p align="center"><a href="README.md">English</a> | 日本語</p>

<p align="center">
  <a href="https://coslash.io"><img src="frontend/public/brand/coslash-logo.svg" alt="coSlash" height="72"></a>
</p>

<p align="center"><strong>エージェントセッションを検索し、その場から再開。</strong></p>

<p align="center">
  <a href="https://github.com/centauri-ai/coslash/actions/workflows/ci.yml?query=event%3Amerge_group"><img src="https://github.com/centauri-ai/coslash/actions/workflows/ci.yml/badge.svg?event=merge_group" alt="CI"></a>
  <a href="collector/go.mod"><img src="https://img.shields.io/badge/Go-1.26.10-00ADD8?logo=go" alt="Go 1.26.10"></a>
  <a href="frontend/.nvmrc"><img src="https://img.shields.io/badge/Node-24.21.0-339933?logo=node.js&logoColor=white" alt="Node 24.21.0"></a>
  <a href="https://github.com/centauri-ai/coslash/releases"><img src="https://img.shields.io/github/v/release/centauri-ai/coslash" alt="Latest release"></a>
  <a href="https://github.com/centauri-ai/coslash/releases"><img src="https://img.shields.io/github/downloads/centauri-ai/coslash/total.svg" alt="Downloads"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/centauri-ai/coslash" alt="License"></a>
</p>

coSlash はコーディングエージェントのセッションを 1 つのボードにまとめます。**あらゆるエージェントハーネス、あらゆるマシンを、ローカルでもリモートでも。** どのエージェントが対応を待っているかひと目でわかり、何が変わったかを追い、文脈ごと作業を再開できます。

coSlash は [MIT ライセンス](LICENSE) のもとで公開されている、フリーでオープンソースのソフトウェアです。

```sh
brew install centauri-ai/tap/coslash && coslash
# or on macOS / Linux: curl -fsSL https://coslash.io/install.sh | bash
```

Windows およびサーバー向けのセットアップは[はじめに](#はじめに)にあります。Claude Code、Codex、Cursor、OpenCode、Pi をすでに使っていますか？ coSlash は初回起動時に既存のローカルトランスクリプトを読み込みます。5 件のセッションを解析すると [AMBTI ページ](#ambti-エージェントとの付き合い方)が解放されます（スコア対象外のセッションなどではタイプが出ないことがあります）。モデルの呼び出しやアップロードは行われません。

セッションの中身をアプリで全期間さかのぼって検索できるほか、`coslash search "why did we choose the merge queue"` を実行すると、セッションと意思決定を関連度順に表示します。検索はローカルだけで完結し、モデルも API キーも使いません。

![サンプルセッションを表示したテーブルとボードの画面、続くリポジトリ検索](docs/media/list-and-board.gif)

## なぜ coSlash なのか

- **どこを見ればいいかひと目でわかる。** どのセッションが動いていて、どれがあなたの回答を待っていて、どれが終わっているかを、エージェント、マシン、リポジトリ、ブランチを横断して確認できます。SSH 設定からリモートホストを追加すると、そのセッションも同じリストに並びます。
- **トランスクリプト全体を読まずに把握できる。** セッションを開けば、目的、意思決定、変更されたファイル、サブエージェント、トークンとコストの内訳がわかります。各意思決定からは、その元になったターンに飛べます。
- **中断したところから再開できる。** 元のセッションをそのまま再開する、ハンドオフ資料で新しく始める、または作業を別のインストール済みエージェントに送る、のいずれかを選べます。

**対応エージェント:** Claude Code、Codex / ChatGPT、Cursor、OpenCode、Pi、Grok Build、Antigravity CLI（`agy`、収集と同期のみ）。

**早期プレビュー:** macOS、Linux（amd64 と arm64）、Windows 11 amd64。エージェントの対応機能はプラットフォームによって異なります。デスクトップ、CLI、SSH の対応状況と再開時の制限については[対応表](docs/install.md#supported-agents-and-platforms)を参照してください。

## AMBTI: エージェントとの付き合い方

AMBTI（Agent Management Behavior Type Indicator）は、コーディングエージェントの履歴にあるパターンを 4 文字のタイプに変換します。各文字を展開すると、どの指標がその判定につながったかを確認でき、典型的なセッションを合成したリプレイも再生できます。

![AMBTI の結果カード（文字と 4 つのディメンション）、続く典型的なセッションのリプレイ](docs/media/ambti.gif)

対応エージェントのセッションをすでにお持ちですか？ coSlash Local をインストールして AMBTI を開いてください。初回起動時に既存のローカルトランスクリプトを読み込みます（5 件のセッションを解析するとページが解放されます。スコア対象外のセッションなどではタイプが出ないことがあります。モデルの呼び出しやアップロードは行われません）。[各ディメンションの計算方法](docs/session-archetype.md)を確認したり、4 文字のタイプを [Discussions](https://github.com/centauri-ai/coslash/discussions/699) で共有したりできます。

## はじめに

coSlash にはアカウントも、Go や Node のインストールも不要です。

**macOS / Linux**

```sh
curl -fsSL https://coslash.io/install.sh | bash
```

**macOS（Homebrew）**

```sh
brew install centauri-ai/tap/coslash && coslash
```

**Windows**

```powershell
irm https://coslash.io/install.ps1 | iex
```

スクリプトによるインストールが終わったら、表示された起動コマンドを実行してください（macOS と Linux では `coslash`）。coSlash はローカル UI をブラウザで開きます。ヘッドレスサーバー、リリースアーカイブ、アップデートについては[インストールガイド](docs/install.md)を参照してください。

coSlash には、対応エージェントのセッションが少なくとも 1 件必要です。セッションが表示されない場合は、リポジトリ内でエージェントに 1 ターン作業させるか、`coslash doctor` で診断を実行してください。セットアップ時のエラーは[トラブルシューティング](docs/troubleshooting.md)を参照してください。

## エージェントやターミナルから使う

プラグインをインストールすると、Claude Code や Codex が過去の作業を探したり、作業を引き継いだりできるようになります。

```sh
claude plugin marketplace add centauri-ai/coslash#stable && claude plugin install coslash@centauri-ai
```

```sh
codex plugin marketplace add centauri-ai/coslash --ref stable && codex plugin add coslash@centauri-ai
```

その他のエージェントについては[エージェントスキル](docs/agents.md#agent-skills)を参照してください。coSlash が起動していれば、同じコマンドはどのターミナルからでも実行できます。

```sh
coslash search "why did we choose the merge queue"   # ranked sessions and decisions
coslash sessions --agent codex --limit 5             # recent Codex sessions
coslash handoff claude:<session-id>                  # print a session's handoff
coslash send claude:<session-id> --to codex -- "Finish the open items"
coslash review claude:<session-id> --with codex      # read-only review of the session
```

`send` は相手のエージェントにハンドオフとタスクを渡します。相手はセッションのリポジトリで、自身のツールを使って作業できます。`review` は読み取り専用のレビュアーにセッションの文脈とリポジトリへのアクセスを与えます。プロンプトには、記録されたファイル編集とコミット参照が含まれます。ローカルの OpenCode、Cursor、Pi、Grok によるレビューでは、ステータスとステージング済み・未ステージング差分を限定して含むスナップショットも渡されます（コミットの差分は含まれません）。Claude Code と Codex には Git スナップショットは追加されません。詳細は[コマンドリファレンス](docs/agents.md#command-reference)を参照してください。Claude Code や Codex の内部ではセッション ID を省略すると現在のセッションが使われます。たとえば `coslash send --to codex -- "Finish the open items"` のように実行します。

## あなたのデータ

coSlash にはアカウントが不要で、テレメトリーも送信しません。トランスクリプトを変更せずに読み取ります。

AI 合成はデフォルトでオフです。有効にすると、coSlash はセッションから抽出した事実を、選択したエージェント CLI とそのアカウントを通じて送信します。有料モデルでは課金が発生することがあります。マシンの外に出るデータ、ローカルストレージ、削除の制御については[データとプライバシー](docs/data-and-privacy.md)を参照してください。

## その他

- [インストール、アップデート、アンインストール](docs/install.md)
- [エージェントスキルと CLI コマンド](docs/agents.md)
- [Hub CLI と Hub へのエージェント接続](docs/hub-cli.md)
- [AMBTI: タイプ、リプレイ、メトリクス](docs/session-archetype.md)
- [AI 合成とモデルの選択肢](docs/synthesis.md)
- [トラブルシューティング](docs/troubleshooting.md)
- [コントリビュートとソースビルド](CONTRIBUTING.md)
- [セキュリティポリシー](SECURITY.md) · [MIT ライセンス](LICENSE)

バグ報告は [Issues](https://github.com/centauri-ai/coslash/issues) からお寄せください。投稿の前に、トランスクリプト、プロンプト、プライベートなパスをマスクしてください。ソースビルドとコントリビューションのポリシーは [Contributing](CONTRIBUTING.md) を参照してください。AMBTI やセッション検索が思ったより役に立った場合は、リポジトリに ⭐ を付けて、4 文字のタイプを [Discussions](https://github.com/centauri-ai/coslash/discussions/699) で共有してください。

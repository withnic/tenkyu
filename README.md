# tenkyu（天球）

![tenkyu（天球）— 複数アプリのプロジェクトを、ひとつの天球で一元管理](docs/assets/banner.jpg)

Windows と WSL2（Ubuntu）にまたがる reifu プロジェクトを横断して、仕様と進捗を一覧・検索・更新するデスクトップアプリ（Windows 11 用、Wails v3 + WebView2）。

リポジトリの実ファイルを正本とし、手元の索引（SQLite）は消しても作り直せる。通常の利用はオフラインで完結する。

## できること

- 登録したルートの下から reifu プロジェクト（直下に `.reifu.jsonc` を持つディレクトリ）を見つけ、環境別のツリーとカード・テーブルの一覧に出す
- プロジェクトごとに概要、技術タグ、最終更新、Git（ブランチ・最終コミット）、進捗を表示する
- 文書を目次付きで読む（Markdown を安全に表示。生 HTML・スクリプト・外部リソースは使わない）
- Ctrl+K または検索バーで全文検索する（日本語 2 文字からの部分一致）。結果を選ぶと文書内の一致行へ移動する
- 文書のチェック項目（`- [ ]` / `- [x]`）をアプリから切り替える。元の文書は該当の 1 バイトだけを書き換え、改行やほかのバイトは保持する

索引に入るのは、プロジェクト直下の `CORE.md`・`BASE.md`・`SPEC.md`・`README.md` と `docs/**/*.md`。

## 必要なもの

- Windows 11（WebView2 ランタイム入り）
- Go（`Taskfile.yml` の `GOTOOLCHAIN` の版）
- [Task](https://taskfile.dev/)
- pnpm 12.29.0（Node.js）
- Git（プロジェクトの Git 情報を表示する場合）

## ビルド

```powershell
pnpm --dir frontend install --frozen-lockfile
task build
```

`build\tenkyu.exe` ができる。`task build` は ADR-010 のパッチを当てた Wails を `third_party/` に用意してから Go をビルドする（`task deps:wails`）。

### 配布物を作る

エクスプローラーで `packaging\` の次のファイルをダブルクリックすると、ビルドから配布物の作成まで行い、`dist\` に出力する。

| ファイル | 出力 | 備考 |
| --- | --- | --- |
| `make-installer.cmd` | `tenkyu-<版>-setup.exe` | ユーザー単位のインストーラー（管理者権限不要、`%LOCALAPPDATA%\Programs\tenkyu` に入る）。[Inno Setup 6](https://jrsoftware.org/isinfo.php) が必要（`winget install JRSoftware.InnoSetup`） |
| `make-portable.cmd` | `tenkyu-<版>-portable.zip` | `tenkyu.exe` だけを入れた zip。展開した場所から起動できる |

- 版は `packaging\VERSION` に書く。
- ポータブル版も、設定と索引は「データの保存先」の場所に保存する。アンインストールしても設定と索引は消さない。

## 使い方

1. `build\tenkyu.exe` を起動する。初回は空の設定ファイルが作られ、空の一覧が出る。
2. 設定ファイル `%APPDATA%\tenkyu\config.jsonc` の `roots` に、走査してよいディレクトリを書く。

   ```json
   {"version":1,"roots":["C:\\Users\\me\\projects","\\\\wsl.localhost\\Ubuntu\\home\\me\\projects"]}
   ```

   - 指定できるのはローカルの絶対パスと `\\wsl.localhost\...` の UNC パス。
   - 重複したルートや、片方がもう片方の中にあるルートは受け付けない。設定が不正なときは理由を表示し、直すまで走査しない。
3. もう一度起動する（または「再スキャン」ボタンを押す）と、索引を作って一覧を表示する。次回からは前回の索引をすぐに表示し、差分だけを走査する。

| 操作 | キー・場所 |
| --- | --- |
| 検索を開く | Ctrl+K または検索バー |
| 検索を閉じる | Esc |
| チェック項目を切り替える | 文書内のチェックボックス |
| 外部で編集・削除した内容を反映する | 「再スキャン」ボタン |

### プロジェクト一覧の画像

画像のパスは各プロジェクトのルートからの相対パスです。複数の worktree をまとめたプロジェクトでは、代表の worktree を基準にします。

カード・テーブル・ツリーのプロジェクト名の横に出すアイコンは、上から順に探し、最初に見つかった画像を使います。

1. `src-tauri/icons/128x128.png`
2. `src-tauri/icons/icon.png`
3. `docs/assets/icon.png`
4. `assets/icon.png`
5. `icon.png`

カード上部のバナーは、プロジェクト直下の `README.md` にある Markdown 画像のうち、プロジェクト内のファイルを指す最初の有効な画像です。たとえば、このリポジトリでは `![バナー](docs/assets/banner.jpg)` で `docs/assets/banner.jpg` を参照しています。対応形式は PNG・JPEG・GIF・WebP で、1 枚あたり最大 5 MiB です。

画像を追加・変更したら「再スキャン」で一覧に反映できます。

### 気をつけること

- 外部のエディタで同じ文書を変えた後に古い画面から更新すると、競合として断り、再読み込みを求める（元の文書は変えない）。
- WSL2 の文書は、安全に保存できる構成を確認できていないため、読み取り専用になる（ADR-004）。
- `.git` がファイルになっているディレクトリ（git worktree）は Git 情報を読まず、「worktree は対象外」と表示する。
- `.git`・`node_modules`・`target`・`dist`・`build`・`vendor`・`third_party`・`gopath` / `GOPATH`・`.venv`・`__pycache__` の下は走査しない。`.env` などの認証情報も開かない。

### データの保存先

| 内容 | 既定の場所 | 差し替える環境変数 |
| --- | --- | --- |
| 設定 | `%APPDATA%\tenkyu\config.jsonc` | `TENKYU_CONFIG_PATH` |
| 索引（SQLite） | `%LOCALAPPDATA%\tenkyu\tenkyu.db` | `TENKYU_DB_PATH` |

索引は消しても、次の起動で作り直す。環境変数は、テストや隔離した実行で使う。

## 開発

- 検証: `reifu hook verify`（機密スキャンの後に `task verify` で、整形・vet・lint・Go テスト・bindings の一致・TS の型と lint・依存検査・Vitest・配布ビルドを回す）
- IPC を変えたら `task bindings` で `frontend/bindings` を作り直す
- 設計: `docs/design/`、設計判断: `docs/adr/`、仕様とテスト設計: `docs/specs/`
- エージェント向けの決まり: `CORE.md`
- 実機での検収の手順と記録: `docs/acceptance/initial_mvp.md`（MVP の検収はまだ済んでいない）

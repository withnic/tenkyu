# tenkyu の構成と検証

## 1. 実行環境とビルド

Windows 11 上の Wails v3（pkg/application）に WebView2 と埋め込み HTML/CSS/TypeScript（ES2022）を組み合わせる。Taskfile.yml で pnpm・Vite による bundle、bindings 生成、embed.FS を使う Go ビルドを順序付ける。プリセットは minimal。Phase 1 で Wails CLI とライブラリを同じ版に固定し、要求される Go ツールチェーンで最小 exe を確かめる。go.mod/go.sum、pnpm-lock.yaml と使用ツールの版を保存する。依存取得は事前準備時に行い、キャッシュからの再ビルドを検証する。

### Phase 01a のツールと再現手順

| 用途 | 使用する版 |
| --- | --- |
| Go（Windows amd64） | 1.27.4 |
| Wails CLI、Go ライブラリ、`@wailsio/runtime` | 3.0.0 |
| Node.js、pnpm | 26.13.0、12.29.0 |
| Task、golangci-lint | 3.54.0、2.15.0 |
| Vite、TypeScript、Biome | 8.4.2、6.0.3、2.6.10 |
| dependency-cruiser、Vitest、jsdom | 18.9.1、5.1.2、31.2.0 |
| `modernc.org/sqlite` | v1.62.0 |
| `github.com/yuin/goldmark` | v1.7.17 |
| `github.com/tailscale/hujson` | v0.0.0-20260727124030-b80ff77dac4f |

Go のビルド依存は `go.mod` と `go.sum`、フロントエンドの依存は `frontend/package.json` と `frontend/pnpm-lock.yaml` に固定する。SQLite、goldmark、hujson は使用するフェーズで上表の版を Go の依存に追加する。

Windows の PowerShell で固定版の実行ファイルを PATH に置き、リポジトリ直下から以下を実行する。キャッシュは事前に用意する。画面試験には WebView2 を実行できる対話セッションを使う。

```powershell
$store = (Resolve-Path '.reifu/phase-01a-deps/store').Path
$pnpmDir = (Resolve-Path '.reifu/phase-01a-deps/cli/node_modules/pnpm').Path
$env:Path = "$pnpmDir;$env:Path"
pnpm --dir (Resolve-Path frontend).Path install --offline --frozen-lockfile --store-dir $store
task deps:wails
task bindings
task build
task test:build
```

`task deps:wails` はキャッシュの Wails v3.0.0 から ADR-010 のパッチ済みツリーを `third_party/wails-v3.0.0-tenkyu/`（gitignore 対象、`go.mod` の replace 先）に作る。Go を扱うタスクはこれに依存する。`task bindings` は `frontend/bindings` を更新する。`task build` は保存した bindings を使って `build/tenkyu.exe` を作る。 exe のアイコンと manifest（Common Controls 6・Per-Monitor V2 の DPI 対応・asInvoker）は `cmd/tenkyu/rsrc_windows_amd64.syso` に入っており、Go のビルドが自動で埋め込む。元は `packaging/windows/` の `icon.ico`（16〜256px、`docs/assets/icon.png` から作成）と `tenkyu.exe.manifest` で、変えたら `task icon`（固定版の `wails3 generate syso`）で .syso を作り直してコミットする。インストーラーは同じ icon.ico をセットアップの exe のアイコンに使う。`task test:build` は一時ディレクトリに同じ設定で exe をビルドし、起動した PID のメインウィンドウが5秒以内に開くことを確認する。初期タイトルは `tenkyu` で、埋め込み JS が生成 bindings で Go を呼び、タイトルを `tenkyu（天球）` に更新する遷移を待つ（初期値を期待値にしないため、bindings の実行失敗はタイムアウトとして検出される）。その後 `CloseMainWindow` で閉じて5秒以内の終了とコード 0 を確認する。配布 exe の PID と計測値は `pwsh -NoProfile -File cmd/tenkyu/build_smoke.ps1 (Resolve-Path build/tenkyu.exe).Path` で記録できる。

画面試験は `TENKYU_WEBVIEW_DATA_DIR` で WebView2 のユーザーデータを一時ディレクトリに分離する。2026-12-12 の制限付き Windows セッションでは、WebView2 158.0.4370.61 の GPU プロセスがアクセス拒否で終了し、画面試験を完了できなかった。pnpm の空ディレクトリへの復元もユーザー領域のストア操作ロックで拒否されたため、準備済みの依存ツリーを使ってビルドを確認した。

同日の対話 PowerShell では固定版の Wails v3.0.0 と WebView2 158.0.4370.61 で `task test:build` が成功した（パッケージ実行時間 2.035 秒）。埋め込みアセットの表示、生成 bindings の応答、ウィンドウ開閉、終了コード 0、一時プロファイルの後片付けを確認した。

対話 PowerShell の pnpm 12.29.0 は `install --offline --frozen-lockfile` が成功し、依存は最新と報告した。frontend のインストール記録は準備済みのローカルストアを指している。

## 2. 入口と機能別の3層

依存方向は Presentation → Core ← Infra。cmd で実装を組み立てる。Core はデータとルールを持ち、外部 I/O が必要な箇所だけ小さな interface を定義する。Infra がそれを実装する。

| 機能 | Presentation | Core | Infra |
| --- | --- | --- | --- |
| scan | ScanService.TriggerScan()、起動時の走査、SettingsService（GetRootSettings・AddRoot・RemoveRoot・PickFolder） | ルート別の差分判定・削除可否・再試行、config と hayate のルートの合成、追加・削除の検査、bare 構成の worktree のまとめと代表の決定 | hujson 設定・hayate 設定の読込、config.jsonc の roots の置換保存、FS 列挙、ADR-006 の UNC 子による列挙・読込、Git メタデータ、SQLite 更新 |
| project | ProjectService.ListProjects()、GetProjectDetail(id, worktree)、OpenOrigin(id)、GetImage(imageId)、環境別ツリー、worktree の切り替え、プリセット・タグの絞り込み、文書のツリー | 概要・進捗集計（代表の worktree）、worktree の一覧、文書の表示モデル | SQLite 読み出し、goldmark による見出し・タスクと本文行の対応付け |
| task | ProjectService.ToggleTask(request)、チェック操作 | バージョン照合、希望状態への遷移 | ローカルまたは UNC 子での安全なファイル置換、再索引 |
| search | SearchService.Search(query)、Ctrl+K | 文字数・件数制限、結果と表示位置 | SQLite FTS5 と2文字照合 |

IPC メソッドの変更と同じ差分で wails3 generate bindings 相当を実行し、UI は生成型を使う。一覧の生成型には ADR-005 の git_missing_reason を含める。GetProjectDetail は一覧概要と文書ごとの revision、目次、Go が同じ原本の goldmark AST から作るブロック列を返す。文書詳細の `editable` と、ToggleTask の能力拒否応答にも使う `edit_reason_code` を TS bindings の生成型に含める。理由コードの型は 02 §5 の値を共有し、詳細と ToggleTask は同じ能力判定を使う。TS はそのコードを同節の共通文言へ変換する。段落・見出し・リスト・コード・タスクに種別、プレーンテキスト、原本の1始まりの開始/終了行を持たせる。見出しはレベル、タスクは文書 ID、done、原本先頭からの0始まりの marker_offset（記号のバイト位置）を含む。TS は表示される一致行を該当ブロックへ対応させる。一致行が表示されない場合は現在の文書選択とスクロール位置を維持する。更新には受領した位置と revision を渡す。詳細の生成型には再照合待ちを示す update_pending を含める（02 §5）。TriggerScan は走査完了時にルート別結果を返す非同期 UI 呼び出しとし、画面をブロックしない。

## 3. ディレクトリ

```text
cmd/tenkyu/                 Wails 初期化前の --unc-worker 分岐、通常起動・終了・依存の組み立て
internal/presentation/      Wails サービス
internal/features/          scan, project, task, search ごとの service.go, model.go, repository.go
internal/shared/            複数機能で使う DB 接続・パス境界などの I/O
internal/shared/uncworker/  scan・task 共用の Infra（子起動、パイプ、実体境界検査、取消・回収）
internal/archtest/          Go AST による依存検査
internal/shared/safereplace/  task のローカル Infra と UNC 子で共用する1バイト置換（同一性・リンク数・競合検査、ACL 保持）
frontend/src/features/      project, task, search, scan, settings の表示・操作
frontend/                   埋め込みアセットを公開する Go パッケージと Vite の出力先
Taskfile.yml                生成・ビルド・品質検査
```

04 §5 に沿い Phase 1 から Core の禁止 import と標準出力、Presentation の SQL・プロセス依存を機械検査する。対象ゼロや禁止依存のサンプルを通さない。フロント側も同節の TS 依存検査を使う。

## 4. 入出力の境界

- 現在ユーザー権限で動く。ローカル絶対パスと指定された wsl.localhost UNC だけ許可する。デバイスパス、一般 UNC、代替データストリーム、親参照、末尾ドット/空白の要素、予約デバイス名（CON・PRN・AUX・NUL・COM1〜9・LPT1〜9 など）を拒否。ルートを解決し、各アクセスで最終パスが同じボリューム・ルート内にあることを要素単位で確認する。配下のリンク・ジャンクションをたどらない。書き戻しでは親の差し替えと複数ハードリンクも検査する。
- 設定は既定で `%APPDATA%\tenkyu\config.jsonc`。`TENKYU_CONFIG_PATH` で保存先を差し替える（テスト・隔離実行用）。初回は空の roots で原子的に作成し、不正な既存設定は走査・更新を止めて理由を返す。設定画面の追加・削除は ADR-011 に従い roots だけを置き換えて原子的に保存し、保存と走査の設定再読込を直列化する。
- hayate の設定は既定で `%USERPROFILE%\.hayate.jsonc`。`TENKYU_HAYATE_PATH` で差し替える（テスト・隔離実行用）。読むだけで書き換えない。フォルダ選択ダイアログは Go 側で開き、選ばれたパスの文字列だけを返す（そのパスを開かない）。
- DB は既定で `%LOCALAPPDATA%\tenkyu\tenkyu.db`。`TENKYU_DB_PATH` で保存先を差し替える（テスト・隔離実行用）。アプリ専用のローカル NTFS パスのみ許可し、登録ルート配下および非ローカルパス（一般 UNC・wsl.localhost 等）を拒否する。
- .git、node_modules、target、dist、build、vendor、third_party、gopath、GOPATH、.venv、__pycache__ は枝ごと除外する。bare 構成の `.bare` も列挙せず、ADR-012 が決めたファイルだけを読む。索引対象は入力仕様の許可リストに限定し、.env 系・認証情報の領域は開かない。Git の環境・設定の制限と WSL 欠測は ADR-005 に従う。Git は信頼する実行ファイルに固定引数と作業ディレクトリを渡す。シェル・ネットワーク・対話を使わず、Git 不在やタイムアウトでも一覧を返す。
- 書き戻しは同じディレクトリの排他的な一時ファイルに保存・同期し、元のアクセス制御を保持して置換する。置換直前まで元ファイルの同一性・内容と競合を確認し、OS 側でも競合する書き手を排除できる置換手段を検証する。WSL の書き込み能力判定と読取専用への切替は ADR-004 に従う。共有や権限で安全に置換できないときは元を保持し失敗を返す。WSL の置換結果が不明な場合は設計 02 §4・§5 の未確定更新として扱う。エラー時の一時ファイルを片付ける。
- Markdown は許可した AST 要素から描画し、生 HTML、スクリプト、外部リソースの読み込み、外部ナビゲーションを無効にする。画像はプロジェクトの中の PNG・JPEG・GIF・WebP だけを ADR-014 の GetImage で data: URL にして表示し、外部の画像は出さない。TS は型ごとに固定の DOM 要素を作り、textContent で本文を表示する。WebView2 の埋め込みアセットに CSP（default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; object-src 'none'; frame-src 'none'; base-uri 'none'; form-action 'none'）を適用する。ホストは初期のアプリ URL だけを許可し、外部へのトップレベル遷移とすべての新規ウィンドウを拒否する。Phase 10a で 01a が固定した Wails v3 の公開 API が `NavigationStarting` の取り消しと `NewWindowRequested` の処理済み化に使えるか確認し、対応するフックを使う。フックが足りない場合は、固定版の Windows WebView2 アダプターに不足分のコールバックを公開する最小パッチを適用する。固定版の公開 API では足りないため、ADR-010 の最小パッチで `WindowsWindow.NavigationStarting` / `NewWindowRequested` を公開し、`cmd/tenkyu` の `hostNavigationGuard` が `http://wails.localhost/` 以外の遷移を取り消し、新規ウィンドウをすべて処理済みにする。10b で CSP を `frontend.WithContentSecurityPolicy`（Wails の AssetOptions.Middleware、全応答のヘッダー）と `frontend/index.html` の meta の両方に同じ値で適用し、Go テストで一致を検査する。フロントは `installNavigationGuards` で a/area の click・auxclick と drop・submit の既定動作を捕捉段階で取り消す。Go のブロック列・Git 件名・パスは固定タグの要素に textContent で入れ、a 要素を作らず、img は ADR-014 の data: URL の画像だけに作る（外部リンクは操作できない文字列として残る）。抜粋・Git 件名・ファイル名もテキストとして表示する。外部を開く経路は ADR-013 の OpenOrigin だけで、開く URL は Go が DB から読み再検査したもの（クライアントから URL を受け取らない）。設定・DB 以外の任意パスを指定できる IPC は公開しない（ルートの追加はパス検査を通した文字列を config.jsonc に書くだけで、そのパスを開かない）。

## 5. テスト戦略

Go 標準 testing で純粋な集計・状態遷移と境界判定を検証する。一時領域の DB・架空の Git 履歴・CRLF/LF 文書を使い、発見→索引→検索→更新→再起動の結合テストを行う。エラー注入で列挙中断・競合・置換失敗・索引更新失敗を再現する。時計・Git・待ち時間は差し替え、長い sleep を使わない。模擬 UNC のテストと Windows/WSL2 実機での確認結果を区別する。

完成した exe でバインディング、キーボード操作、HTML 無害化、終了・ポート待受、01 の性能条件を確認する。開発中は変更範囲の軽量テストだけを回す。実装の完了ゲートには gofmt、go vet、golangci-lint、Go テスト、TS 型・依存検査、ビルドをまとめた Task を用意する。Phase 01a で Vitest・jsdom・dependency-cruiser・TS リンター・golangci-lint を含む版とキャッシュを確認し固定する。UI テストは jsdom 上で生成 bindings モジュールを vi.mock し、生成型に適合する fixture と遅延 Promise で IPC の成功・失敗・到着順を制御する。

Phase 01b で `.reifu.jsonc` の `hooks.verify_command` を `reifu hook verify` とし、OS 別の上書きは空のままにする。`workflow.verify_steps` に `[["task", "verify"]]` を登録して `reifu sync` する。機密スキャンの成功後に Taskfile の `verify` を実行する。`workflow.gate_steps` は空とし、runner の追加ゲートで同じ全体検証を重ねない。`frontend/dist` は `.gitignore` 対象なので、ゲートは最初に `task build:frontend` を実行し、その後に gofmt 差分、go vet、golangci-lint、go test ./...（internal/archtest を含む）、bindings の一致検査、TS 型検査・lint・depcruise・Vitest、配布ビルドを実行して各工程の終了値を伝播する。クリーンなチェックアウトでも Go の `embed` 解決が `dist` 不在で失敗しないようにする。一致検査は固定版で空の一時出力先に再生成し、リポジトリに保存する bindings ディレクトリと相対パスの集合および各ファイルのバイト列を照合する。コミット前はそのコミットに含める作業ツリーの版を使い、コミット済みのクリーンなチェックアウトでも差分ゼロを要求する。追加・削除・内容変更があればパスを報告して非ゼロで終了する。比較とゲート内の配布ビルドはリポジトリ側の bindings を書き換えない。開発時の生成は IPC を変更したフェーズで明示的に行う。Task と Go テストからゲートを再帰呼出ししない。T-GATE-03 は依存違反と古い bindings の fixture を対応工程だけで検査し、正常系には完了時の `reifu hook verify` 1回分のログを使う。

## 6. 環境制約メモ

- 2026-12-18　配色（22）: 色・影・角丸・余白は `frontend/src/style.css` の `:root` のトークン（`--color-*`・`--shadow-*`・`--radius-*`・`--space-*`）だけで指定し、色と影はダークの値も定義する。`theme.test.ts` が直書きの色・未定義のトークン・コントラスト不足を落とす。Vitest は既定で CSS を `?raw` でも空にするため、`vite.config.ts` の `test.css.include` で style.css を対象にしている。
- 2026-12-18　画像の表示（23）: 画像の結果は `service.ts` の `createImageStore` が失敗も含めて画像 ID ごとに覚える。索引の ID は再スキャンで別の画像に振り直されうるため、再スキャンと設定の編集の後に捨てる。一覧・テーブル・ツリーは `components/image.ts` の監視の列が画面に入った要素だけを読み、描画し直すたびに前の要素の監視をやめる。jsdom に IntersectionObserver はないので、テストは `testing/visibility.ts` の偽の実装を使う。
- 2026-12-16　Wails v3.0.0 の Windows アダプターは NavigationStarting の引数を捨て、NewWindowRequested を登録しない。ADR-010 のパッチ済みツリーを `task deps:wails` で作ってから Go をビルドする（未生成だと `replacement directory ... does not exist` で失敗する）。実機確認は `go test -tags=desktoptest ./cmd/tenkyu -run '^TestHostNavigation10a$'`（約13秒）。WebView2 の既定のポップアップは別プロセス（msedgewebview2）のトップレベルウィンドウになるため、ウィンドウ数はプロセスツリーで数える。
- 2026-12-16　ToggleTask（09b-1）は走査と共有する文書ロックの下で、pending 検査→能力判定→DB の revision・marker_offset 照合の順に拒否し、通過後に pending_updates を記録して置換する。置換されていないことが確かな失敗（競合・境界・能力・未着手の取消）は pending を消して元の応答を返し、結果不明（ローカルの ReplaceFile 失敗、UNC 子の io_error・応答なし・パイプ断）は pending と前回索引を保持して `io_error`（`replace_outcome_unknown`）を返す。置換後は書き込んだバイト列（WSL は同じ子の Read）を再解析し、revision 不一致や DB 確定失敗は pending を残して `saved_pending_index` とする。走査は読み込み後・確定前にだけ文書ロックを取るため、09b-2 で scan の `UpdateTracker` を足した。書き込みの開始・終了で文書ごとの世代を進め、走査は読む前の世代と確定時（ロック下）の世代が違う文書の upsert を捨てて前回の行と pending を残す。
- 2026-12-16　WSL の置換と直後の再読込は `DefaultWSLReplaceTimeout`（30秒、時計は注入）で打ち切り、子を `Abort("replace_timeout")` で止める。以後の応答は client が破棄し、`io_error`（`replace_outcome_unknown`）を返す。置換子の `Exited()`（Wait の完了）までは `UpdateTracker` が文書を保持し、その間の走査は当該文書を読まず索引と pending を残す。回収後の走査で mtime/size にかかわらず再照合し、読取失敗なら pending を残す。T-TASK-02 は偽の子実行器（インメモリのパイプ）と偽時計で、走査は原本ディレクトリを写す偽の RootOpener で確かめる。
- 2026-12-16　ADR-004 の属性組は、UNC 子が境界検査済みの読み取りハンドルから取る3項目（FileRemoteProtocolInfo のプロトコル番号 `wnnc:0x…`、その版 `major.minor.revision`、GetVolumeInformationByHandle のファイルシステム名）とする。照会失敗は attributes_unavailable、空の項目は attributes_missing。ローカル NTFS では FileRemoteProtocolInfo が失敗するため、模擬 WSL のテストは属性照会と許可リストをパッケージ内のテスト用フックで差し替える。詳細表示の判定は文書ごとに UNC 子を1つ起動する（多数の WSL 文書を持つ詳細は遅くなりうる）。

- 2026-12-17　worktree のまとめ（15）: ローカルの ListDir も UNC 子の List も `.git` を枝ごと捨て、ReadFile も `.git` を含むパスを拒否するため、走査は `.git` ファイルを列挙で見られない。worktree の `.git` は RootSession の任意インターフェース `GitFileReader.ReadGitFile(relDir)`（UNC 子は `read_git_file`）で、指定ディレクトリ直下の `.git` だけを通常ファイル・リンクなし・1 KiB 以下に限って読む。`.bare/HEAD`・`.bare/worktrees/<名前>/HEAD` は通常の ReadFile（256 バイト上限）で読む。DocumentKey に worktree 名を足し、同じ相対パスの文書でも worktree ごとに排他・世代を分ける。v2 の documents は worktree_id を必須とするため、テストで行を直接入れるときは worktrees の行を先に入れる。
- 2026-12-17　worktree の Git（16）: ADR-012 の安全条件は Core の `IsWorktreeGitSafe`（`WorktreeGitFacts` を受け取る純粋関数）で判定し、Infra の `LocalGitExtractor.ExtractWorktreeGitWithStats` が走査ルートの `ResolvedRoot.Resolve` で `.git`・`<gitdir>/gitdir`・`commondir`・`.bare/config`・`config.worktree` を読み、alternates と `.bare/commondir` の不在を確かめる。`<gitdir>/gitdir` と `commondir` は gitdir からの相対として解決する。`extensions.worktreeConfig` は ADR-005 の危険な設定のため、`.bare/config` でこれを有効にした構成は `config.worktree` の中身に関係なく `worktree_unsupported` になる。単独プロジェクトと worktree は stamp 確定後の起動・再検査（`fetchGitMetadata`）を共有する。
- 2026-12-17　ルートの設定（13）: hujson の `Value.Standardize()` は `Parse` に渡したバイト列をその場で書き換える（コメントを空白にする）。config.jsonc の revision（SHA-256）と roots の置換に使う原本は、解析の前に複製して残す。保存は `RootSettingsStore` の排他の下で、読込→revision 照合→roots の置換→同じディレクトリの一時ファイル（原本が保護 DACL なら本文より先に適用）→`Sync`→原本の再読込と SHA-256 照合→`os.Rename`（MoveFileEx の置換）の順に行う。走査の ConfigLoader も同じ排他を取る。hayate の設定エラーは `ConfigError`（kind `hayate`）として走査を止め、索引を保持する。
- 2026-12-17　設定画面（14）: SettingsService の AddRoot・RemoveRoot は保存後に TriggerScan を同期で呼び（実行中なら合流）、`RootEditResult{settings, scan, scan_error}` を返す。保存の成否と再スキャンの成否は分け、再スキャンだけの失敗は `scan_error` に入れて要求自体は成功とする。拒否の IPCError には相手のルート（なければ入力パス）を `detail` に入れ、UI はこれと `reason_code` から文言を作る（`message` は出さない）。Wails の Windows フォルダダイアログはキャンセルを `cancelled by user` のエラーで返すため、`cmd/tenkyu` の picker でこの文言を空文字に変える。
- 2026-12-17　検収（12）: `tools/acceptance` はリポジトリの Go モジュール内の CLI（generate・mutate・median・dist）。generate の Git はユーザー・システム設定を読まず（`GIT_CONFIG_NOSYSTEM`・`GIT_CONFIG_GLOBAL`）、作者・日時を固定する。M-SCAN の mutate は計測対象の1文書の末尾に回ごとの1行を足すので、前回の走査後の索引がそのまま次の回の基準になる。配布 exe は `production` タグなしのため WebView2 の DevTools が使え、検収者は印をコンソール、TriggerScan の `duration_ms`・`reparsed_docs` を Network の IPC 応答で読む。Git の起動回数は IPC に出さないので、プロセストレースで数える。最小化されたバンドルでは bindings のメソッド ID が16進リテラルになるため、T-ACCEPT-02 は10進と16進の両方で照合する。
- 2026-12-17　M-IPC の印（11）: 生成 bindings の ListProjects・Search を呼ぶ直前と解決直後の `performance.now()` の差を、`performance.mark("tenkyu:ipc:list" / "tenkyu:ipc:search", {detail:{operation, ms, count, queryChars}})` で出す（検索語そのものは出さない）。12 はこの detail を収集する。
- 2026-12-17　チェック操作の UI（11）: 置換結果不明・保存済み未同期・update_pending_reconcile の各失敗は、文書を再取得して update_pending が false になるまで文書単位で保持し、結果不明の間は失敗直前の文書表示を出し続ける。競合・権限・offline などは次の再取得で消える。検索結果の一致行が表示ブロックにないときは再描画せず、文書選択とスクロール位置を保つ。
- 2026-12-16　M-PAINT の印（10b）: 起動後に最初の ListProjects の結果を DOM に反映した直後に `performance.mark("tenkyu:list-dom-applied", {detail:{projects:件数}})`、その2回後の requestAnimationFrame で `tenkyu:list-frame` を打つ（ページ読込ごとに1回）。前者が DOM 反映、後者はその反映を含むフレームの描画後の目安。WPR で WebView2（Chromium）の ETW トレースに blink.user_timing の印が載るか、画面トレースのどのフレームに対応するかは 12 で実機確認する（10b では未確認）。
- 2026-12-13　本リポジトリの Codex 実装作業は、Windows の制限付きセッションで WebView2 GPU・pnpm ストア・Go キャッシュが拒否されるため、ADR-008 の例外として `danger-full-access` を使う。承認ポリシーは `on-request`、Reifu のレビューエージェントは `read-only` とし、アプリ本体の実行権限とは分ける。
- 2026-12-11　登録済み WSL2 ルートは起動時・手動走査時とも UNC にアクセスする。停止中の Ubuntu がこれにより自動起動することを許容し、事前に wsl.exe で起動状態を調べない。未導入・登録解除・共有障害などで到達できなければ offline とする。WSL2 のファイルアクセスは遅延・切断しうる。DB は Windows の NTFS に置き、WSL の切断を削除と判定しない。
- 2026-12-11　配布ビルドは CGO 無効。並行更新の変更時に行う race 検査は対応ツールチェーンを備えた開発環境で別に行う。
- 2026-12-11　trigram の MATCH は2文字を候補にできない。短文検索にも独立した性能測定を設ける（ADR-002）。

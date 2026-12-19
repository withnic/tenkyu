# tenkyu 初回 MVP 検収記録

docs/specs/001_initial_mvp.md の「実機確認」の記録先。Phase 12（配布ビルドと検収の準備）の完了と、MVP 検収の完了は別に記録する。

## 1. 状態

| 対象 | 状態 | 備考 |
| --- | --- | --- |
| Phase 12 の実装（tools/acceptance・T-ACCEPT-01・T-ACCEPT-02） | 完了（2026-12-17） | §2 |
| MVP 検収（M-E2E・M-WSL・M-NET・M-EXIT・M-PAINT・M-IPC・M-SCAN） | 未確認 | 検収者が実機で実施する。§4 以降 |

## 2. 自動テストの結果（Phase 12）

| ID | 実行方法 | 結果（2026-12-17、Windows 11） |
| --- | --- | --- |
| T-ACCEPT-01 | `go test -mod=readonly -count=1 ./tools/acceptance` | 合格。50プロジェクト×10文書（各 4096 バイト、LF）、全文書に「進捗」、各プロジェクト1文書に「開発進捗表」、各文書のタスク 4件（完了2）、同じ seed で同一内容。generate は既存データのある出力先を拒否し、各プロジェクトに1コミット。mutate は計測対象の1文書だけを変え、`--commit` のときだけそのプロジェクトに1コミット。median は条件ごとに 1〜5 回がそろわない入力を拒否し、昇順の第3値を返す |
| T-ACCEPT-02 | `task test:dist` | 合格。pnpm のオフライン復元（frozen lockfile）→ フロントのビルド → bindings 一致検査 → 空の一時ディレクトリへ `GOPROXY=off`・`-mod=readonly`・`CGO_ENABLED=0` で配布ビルド。exe の build info が `CGO_ENABLED=0`・`-trimpath=true`・`GOOS=windows`、frontend/dist の全3ファイルがバイト列として埋め込まれ、生成 bindings の6メソッド ID がすべてバンドルから呼ばれている |

実際の Git で `generate`（約9秒）と `mutate --commit` を一時領域で試し、作者・日時が固定のコミットが各1件、mutate 後は project-01 だけ2件になることを確認した。

## 3. 準備

### 3.1 記録する環境

| 項目 | 値 |
| --- | --- |
| 配布 exe の SHA-256（`Get-FileHash build\tenkyu.exe`） | 未記録 |
| Windows の版 | 未記録 |
| Ubuntu（WSL2）の版、`wsl --version` | 未記録 |
| WebView2 Runtime の版 | 未記録 |
| CPU・ストレージ | 未記録 |

### 3.2 検収データの生成

リポジトリ直下で実行する。出力先は空か存在しないディレクトリに限る（既存データがあれば拒否する）。

```powershell
# Windows（NTFS）
go run ./tools/acceptance generate --root C:\tenkyu-accept --seed 1

# Ubuntu 用: Windows で Linux 版を作り、Ubuntu 内の一時領域に Ubuntu の Git で生成する
$env:GOOS='linux'; $env:GOARCH='amd64'; go build -o build/acceptance-linux ./tools/acceptance; Remove-Item Env:GOOS, Env:GOARCH
wsl -d Ubuntu -- ./build/acceptance-linux generate --root /tmp/tenkyu-accept --seed 1
```

どちらも 50プロジェクト（`project-01`〜`project-50`）×10文書、全ファイルの mtime と各1コミットの日時は 2026-01-01T00:00:00Z。Git はユーザー・システム設定を読まずに実行する（改行変換や署名の影響を受けない）。

専用ユーザー、または `TENKYU_CONFIG_PATH`・`TENKYU_DB_PATH`・`TENKYU_WEBVIEW_DATA_DIR` を一時領域に向けた状態で、config.jsonc に対象ルートだけを登録する。

```json
{"version":1,"roots":["C:\\tenkyu-accept","\\\\wsl.localhost\\Ubuntu\\tmp\\tenkyu-accept"]}
```

起動して索引構築と走査終了（再スキャンが押せる状態）を確認する。性能は環境ごとに測るので、Windows と WSL2 で登録を分けて計測してもよい。

### 3.3 計測値の採取と中央値

配布 exe は `production` タグなしでビルドするため、WebView2 の DevTools（F12）を開ける。計測点の値はコンソールと Network タブで読む。

- M-PAINT: `performance.getEntriesByName("tenkyu:list-dom-applied")`・`performance.getEntriesByName("tenkyu:list-frame")`（10b）
- M-IPC: `performance.getEntriesByName("tenkyu:ipc:list")`・`performance.getEntriesByName("tenkyu:ipc:search")` の `detail.ms`・`detail.count`・`detail.queryChars`（11。検索語そのものは出さない）
- M-SCAN: 再スキャンの IPC（`/wails/runtime` への要求）の応答 `duration_ms`（手動走査開始から最終索引トランザクション確定まで、Go の単調時計）と `reparsed_docs`（06b）

測定値は次の列の CSV に1行ずつ書き、条件ごとに 1〜5 回をそろえる。

```csv
環境,ID,操作,回,経過 ms
windows,M-IPC,list,1,12.4
```

`go run ./tools/acceptance median --input <測定CSV>` が条件ごとに昇順の第3値（中央値）と全測定値を出す。回の欠け・重複は拒否される。閾値は Windows の中央値に適用し、WSL2 は別表にする。

## 4. M-E2E

手順は 001 の表のとおり。Windows ローカルと WSL2 の両ルートでツリー→テーブル・カード→Ctrl+K と検索バー→一致行、Windows 文書のチェック更新と再起動、別エディタで変更後に古い画面から更新、HTML・外部画像・リンクの fixture でのクリック・新規ウィンドウ要求を試す。

| 確認項目 | 期待値 | 実測値 | 合否 |
| --- | --- | --- | --- |
| 選択文書・一致行 | 同じ文書・行へ移動 | 未確認 | 未確認 |
| 編集前後のバイト差・再起動後の集計 | 対象1バイトのみ・集計一致 | 未確認 | 未確認 |
| 競合時の原本 | 不変 | 未確認 | 未確認 |
| スクリプト実行・外部要求・外部遷移・新規ウィンドウ | すべて0 | 未確認 | 未確認 |
| WSL2 文書 | M-WSL の配布版の拒否結果 | 未確認 | 未確認 |

## 5. M-WSL

09a-2 の隔離テスト（`go test -tags wslmanual ./internal/shared/uncworker -run '^TestManualReplace$' -count=1 -args -root '<隔離した WSL UNC ルート>' -prepare`、続けて `-prepare` なし）で候補構成の置換成功を確認する。配布 exe では同じルートで次を確認する。

| 確認項目 | 期待値 | 実測値 | 合否 |
| --- | --- | --- | --- |
| 候補構成の置換（タグ付き隔離テスト） | 1バイト差・stat/getfacl 不変、拒否条件で変更ゼロ | 未確認 | 未確認 |
| 配布版の詳細の理由 | `configuration_not_allowlisted`「この WSL 構成では安全な保存を確認できていません」（属性取得・境界検査が失敗する構成ではその理由コード） | 未確認 | 未確認 |
| 直接 IPC（ToggleTask） | `permission_denied` と同じ理由コード | 未確認 | 未確認 |
| 原本 | 不変 | 未確認 | 未確認 |
| 閲覧・検索 | 継続できる | 未確認 | 未確認 |

## 6. M-NET

起動・操作・走査・終了の各時点で、親子 PID ごとに `Get-NetTCPConnection -State Listen -OwningProcess <PID>` と `Get-NetUDPEndpoint -OwningProcess <PID>` を照合し、TCP/IP の ETW イベントも採る。

| 時点 | PID・生成時刻 | TCP Listen | UDP | 合否 |
| --- | --- | --- | --- | --- |
| 起動 | 未確認 | 未確認 | 未確認 | 未確認 |
| 操作 | 未確認 | 未確認 | 未確認 | 未確認 |
| 走査 | 未確認 | 未確認 | 未確認 | 未確認 |
| 終了まで（ETW） | 未確認 | 未確認 | 未確認 | 未確認 |

## 7. M-EXIT

WSL 走査中にウィンドウを閉じ、プロセストレースで exe と Git・FS（`--unc-worker`）・WebView2 の子孫を追う。遅延時はアプリのログの `unreaped unc worker: pid=… started=… reason=… elapsed=…` とトレースを照合する。

| 確認項目 | 期待値 | 実測値 | 合否 |
| --- | --- | --- | --- |
| 閉じた時刻・走査取消・親子の終了時刻 | 記録 | 未確認 | 未確認 |
| 終了後の残存 PID | 0（未回収記録に一致する UNC 子だけ例外） | 未確認 | 未確認 |

## 8. 性能（M-PAINT・M-IPC・M-SCAN）

### 8.1 手順

- M-PAINT: 索引を保持して exe を完全終了し、WPR でプロセス開始・描画・アプリの印を同じ QPC 時間軸で採る。Process Start から `tenkyu:list-dom-applied` を含むフレームの提示までを測る（`tenkyu:list-frame` は目安。ETW に user timing が載るかは未確認）。
- M-IPC: 索引構築後に一覧、「進捗」（2文字）、「進捗表」（3文字）を個別に実行し、§3.3 の印の `detail.ms`・`detail.count` を記録する（検索結果は上限の50件、「進捗表」も50件）。
- M-SCAN: 各回、走査していない状態で `go run ./tools/acceptance mutate --root <ルート> --round <回>` を実行し（条件B は `--commit` を付ける）、再スキャンを押して応答の `duration_ms`・`reparsed_docs` を記録する。変更されるのは `project-01/docs/progress.md` の1文書だけで、末尾に「計測ラウンド <回> の追記。」が足される。確定後にこの文言で検索できることを確かめる。Git の起動回数はプロセストレース（git.exe の生成）で数える。Ubuntu の回は Linux 版の mutate を Ubuntu 内で実行する。前回の走査完了後の索引と、計測対象の1文書以外は変わらない生成データが次の回の基準になる。

### 8.2 期待値

| ID | 条件 | 合格条件 |
| --- | --- | --- |
| M-PAINT | Windows | 中央値 ≤ 500 ms |
| M-IPC | Windows の list・2文字・3文字 | 各中央値 ≤ 100 ms |
| M-SCAN | Windows A（履歴不変） | reparsed_docs=1、Git 起動0回、中央値 ≤ 1500 ms |
| M-SCAN | Windows B（1コミット追加） | reparsed_docs=1、Git 起動は project-01 だけ、一覧の件名・日時が新コミットと一致、中央値 ≤ 1500 ms |
| M-SCAN | WSL2 A・B | reparsed_docs=1、Git 起動0回・Git 欠測（値は別表に記録） |

### 8.3 結果（median の出力を貼る）

| 環境 | ID | 操作 | 件数 | 中央値 ms | 測定値 ms | 合否 |
| --- | --- | --- | --- | --- | --- | --- |
| windows | M-PAINT | 起動→一覧 | 未確認 | 未確認 | 未確認 | 未確認 |
| windows | M-IPC | list | 未確認 | 未確認 | 未確認 | 未確認 |
| windows | M-IPC | search-2 | 未確認 | 未確認 | 未確認 | 未確認 |
| windows | M-IPC | search-3 | 未確認 | 未確認 | 未確認 | 未確認 |
| windows | M-SCAN | A | 未確認 | 未確認 | 未確認 | 未確認 |
| windows | M-SCAN | B | 未確認 | 未確認 | 未確認 | 未確認 |

WSL2（別表）

| 環境 | ID | 操作 | 件数 | 中央値 ms | 測定値 ms | 稼働状態 |
| --- | --- | --- | --- | --- | --- | --- |
| wsl2 | M-IPC | list | 未確認 | 未確認 | 未確認 | 未確認 |
| wsl2 | M-IPC | search-2 | 未確認 | 未確認 | 未確認 | 未確認 |
| wsl2 | M-IPC | search-3 | 未確認 | 未確認 | 未確認 | 未確認 |
| wsl2 | M-SCAN | A | 未確認 | 未確認 | 未確認 | 未確認 |
| wsl2 | M-SCAN | B | 未確認 | 未確認 | 未確認 | 未確認 |

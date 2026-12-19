# Phase 19　一覧のフェーズ表示・絞り込み・origin を開く IPC
* **レビュー**: full（固定）

見積もり 15 分（IPC・bindings 約5分、UI・テスト約6分、完了ゲート約4分）。

## 参照と引き継ぎ

`CORE.md`、`docs/design/` の 01〜04、`docs/adr/012_worktree_groups.md`・`docs/adr/013_open_origin_url.md`、`docs/specs/003_worktree_groups.md`・`docs/specs/004_phase_progress_filters_tree_origin.md` を読む。 起点は `internal/presentation/projectservice.go`、`cmd/tenkyu/main.go`（サービスの組み立て）、`frontend/src/features/project/components/list.ts`・`detail.ts`・`viewer.ts`、`frontend/src/features/project/{schema,service}.ts` と、それぞれの既存テスト。

## 今回の実装

- IPC: 一覧・詳細・worktree の一覧にフェーズの総数・完了数・数えた種類（phases／tasks）、プリセット、origin（表示用の `host/path` と有無）を出す。
- IPC: `OpenOrigin(projectId)` を足す（ADR-013）。DB の URL を読んで再検査し、presentation の interface（既定のブラウザで開く。`cmd/tenkyu` で Wails の Browser.OpenURL を渡す）に渡す。URL がなければ `not_found`、検査に落ちたら `invalid_input`。クライアントから URL を受け取らない。
- IPC の変更と同じ差分で bindings を生成する（`task bindings`）。
- UI: 進捗を「フェーズ 25/25（100%）」「タスク 21/33（64%）」の形で出す（一覧の 3 つの表示、詳細、worktree の切り替えの選択肢）。
- UI: 一覧の上にプリセットの選択と技術タグの複数選択を置き、004「プリセットと絞り込み」のとおり TS で絞り込む。0 件の案内と解除。
- UI: 詳細の概要に origin のボタン（`host/path`）。a 要素は作らない。押すと OpenOrigin を呼び、失敗は既存のエラー表示に出す。

## 作成するテスト

- T6（結合・セキュリティ）`TestProjectPhasesAndOrigin`・`TestOpenOrigin`
- T7（単体）`filters.test.ts`・`origin.test.ts`

各ケースは 004 のテスト設計の表に従う。ブラウザを開く処理は偽の実装を注入し、テストで実際に開かない。実装中は `go test -mod=readonly ./internal/presentation -count=1` と `pnpm --dir frontend exec vitest run src/features/project` だけを回す。

## 完了条件と報告

004 の T6・T7 を通し、結果を ID 別に報告する。既存のテスト（CSP・ナビゲーションの制限・XSS を含む）を緩めずに通す。仕上げに `reifu hook verify` を 1 回通す。

失敗時は CORE.md §3 の局所修正→周辺修正→代替設計の3段階、各3回・計9回まで。同じ失敗の早期打ち切りと FAIL_REASON の規則に従う。テスト改ざん（削除・緩和・スキップ）を禁止する。上限で未解決なら `BLOCKED_REPORT.md` に原因・試行結果を記録して停止する。

終了時に変更ファイル一覧、実行したテスト・ゲートの結果、未確認事項を報告する。

# Phase 17　worktree の切り替えと閲覧専用の表示
* **レビュー**: light

見積もり 15 分（IPC・bindings 約5分、UI・テスト約6分、完了ゲート約4分）。

## 参照と引き継ぎ

`CORE.md`、`docs/design/` の 01〜04、`docs/adr/012_worktree_groups.md`、`docs/specs/003_worktree_groups.md` を読む。起点は `internal/presentation/projectservice.go`（GetProjectDetail・ListProjects・ToggleTask）、`internal/features/task`（能力判定と ToggleTask の拒否順）、`frontend/src/features/project/components/detail.ts`・`list.ts`、`frontend/src/features/task/service.ts`（理由コードの文言）と、それぞれの既存テスト。

## 今回の実装

- `GetProjectDetail(id, worktree)`: 空文字は代表。応答に worktree の一覧（名前・ブランチ名・代表か・進捗・Git 情報）、表示した worktree、`worktree_fallback` を足す。名前は DB のそのプロジェクトの worktree と完全一致したときだけ使う。
- `ListProjects` の各行に worktree の数を足す。
- 理由コード `worktree_read_only` を足す。代表以外の worktree の文書は詳細で `editable=false`、ToggleTask は文書の所有関係の検証の段（pending・能力判定・置換より前）で `permission_denied` を返し、原本・pending を変えない。
- IPC の変更と同じ差分で bindings を生成する（`task bindings`）。
- UI: 詳細画面の上部に worktree の切り替え（`<名前>（<ブランチ名>）`・進捗・代表の印。worktree が 1 つなら出さない）。選ぶと詳細を取り直し、プロジェクトを開いている間だけ選択を覚える。fallback の案内、閲覧専用の案内（既存の `.notice` を使う。文書表示のグリッドの中では 2 列にまたがる）。一覧に worktree の数。

## 作成するテスト

- T8（結合）`TestProjectDetailWorktrees`・`TestToggleTaskWorktreeReadOnly`
- T9（単体）`worktree.test.ts`
- M1 の手動確認の手順を `docs/acceptance/worktree_groups.md` に残す

各ケースは 003 のテスト設計の表に従う。UI テストは生成 bindings を vi.mock する。実装中は `go test -mod=readonly ./internal/presentation ./internal/features/task -count=1` と `pnpm --dir frontend exec vitest run src/features/project` だけを回す。

## 完了条件と報告

003 の T8・T9 を通し、結果を ID 別に報告する。既存の T-TASK・T-PROJ・UI のテストを緩めずに通す。仕上げに `reifu hook verify` を 1 回通す。

失敗時は CORE.md §3 の局所修正→周辺修正→代替設計の3段階、各3回・計9回まで。同じ失敗の早期打ち切りと FAIL_REASON の規則に従う。テスト改ざん（削除・緩和・スキップ）を禁止する。上限で未解決なら `BLOCKED_REPORT.md` に原因・試行結果を記録して停止する。

終了時に変更ファイル一覧、実行したテスト・ゲートの結果、未確認事項（M1）を報告する。

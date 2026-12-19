# Phase 20　詳細画面の文書のツリー
* **レビュー**: light

見積もり 10 分（UI・テスト約6分、完了ゲート約4分）。

## 参照と引き継ぎ

`CORE.md`、`docs/design/` の 01〜04、`docs/adr/012_worktree_groups.md`・`docs/adr/013_open_origin_url.md`、`docs/specs/003_worktree_groups.md`・`docs/specs/004_phase_progress_filters_tree_origin.md` を読む。 起点は `frontend/src/features/project/components/detail.ts`（`document-list`）、`frontend/src/style.css`、`frontend/src/features/project/viewer.test.ts` と既存の UI テスト。

## 今回の実装

- 004「文書のツリー」に従い、詳細画面の文書の一覧を相対パスの階層のツリーにする。並び順、開閉（クリック・Enter・Space）、最初に開いているフォルダ（選択中の文書を含むフォルダと 1 階層目）。
- ツリーを縦に並べ、文書表示（目次・本文）の左の列に置く。狭い幅では文書表示の上に置く。
- 文書の選択・一致行への移動など既存の操作は変えない。IPC は変えない。

## 作成するテスト

- T8（単体）`tree.test.ts`
- M1 の手動確認の手順を `docs/acceptance/phase_progress_filters_tree_origin.md` に残す

実装中は `pnpm --dir frontend exec vitest run src/features/project` だけを回す。

## 完了条件と報告

004 の T8 を通し、結果を報告する。既存の UI テストを緩めずに通す。仕上げに `reifu hook verify` を 1 回通す。

失敗時は CORE.md §3 の局所修正→周辺修正→代替設計の3段階、各3回・計9回まで。同じ失敗の早期打ち切りと FAIL_REASON の規則に従う。テスト改ざん（削除・緩和・スキップ）を禁止する。上限で未解決なら `BLOCKED_REPORT.md` に原因・試行結果を記録して停止する。

終了時に変更ファイル一覧、実行したテスト・ゲートの結果、未確認事項（M1）を報告する。

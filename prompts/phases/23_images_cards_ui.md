# Phase 23　本文の画像と一覧のカード
* **レビュー**: light

見積もり 15 分（UI・テスト約10分、完了ゲート約5分）。

## 参照と引き継ぎ

`CORE.md`、`docs/design/` の 01〜04、`docs/adr/012_worktree_groups.md`・`docs/adr/014_project_images.md`、`docs/specs/005_images_modern_theme.md` を読む。 起点は `frontend/src/features/project/components/` の `list.ts`・`detail.ts`・`viewer.ts`、`frontend/src/features/project/{schema,repository,service}.ts`、`frontend/src/style.css`（Phase 22 のトークン）と既存の UI テスト。

## 今回の実装

- 詳細: `image` ブロックを img（data: URL の src と alt だけ）で描画し、列の幅に収める。GetImage の失敗は代わりの文字。a・srcset は作らない。
- 一覧のカード: 005「一覧のアイコンとバナー」「配色と一覧の見た目」のとおりに組み替える（バナー 16:9、アイコンと名前、概要 2 行、プリセット・タグのチップ、進捗バーとフェーズ・タスクの区別、環境・状態の印を文字つきで、ホバーで少し浮く）。バナー・アイコンがなければグラデーション・頭文字。
- テーブル・ツリー: 名前の左にアイコン（小）。
- 画像は画像 ID ごとに結果を覚える（合計 50 MiB まで、古いものから捨てる）。一覧は画面に入ったカードだけを読む（IntersectionObserver）。
- IPC は変えない。M1 の手動確認の手順を `docs/acceptance/images_modern_theme.md` に残す。

## 作成するテスト

- T6（単体）`images.test.ts`・`cards.test.ts`
- M1 の手動確認の手順を残す

実装中は `pnpm --dir frontend exec vitest run src/features/project` だけを回す。

## 完了条件と報告

005 の T6 を通し、結果を報告する。既存の UI テスト（絞り込み・ツリー・worktree の切り替えを含む）を緩めずに通す。仕上げに `reifu hook verify` を 1 回通す。

失敗時は CORE.md §3 の局所修正→周辺修正→代替設計の3段階、各3回・計9回まで。同じ失敗の早期打ち切りと FAIL_REASON の規則に従う。テスト改ざん（削除・緩和・スキップ）を禁止する。上限で未解決なら `BLOCKED_REPORT.md` に原因・試行結果を記録して停止する。

終了時に変更ファイル一覧、実行したテスト・ゲートの結果、未確認事項（M1）を報告する。

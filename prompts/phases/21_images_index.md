# Phase 21　画像の参照の索引と GetImage
* **レビュー**: full（固定）

見積もり 15 分（実装・局所テスト約10分、完了ゲート約5分）。

## 参照と引き継ぎ

`CORE.md`、`docs/design/` の 01〜04、`docs/adr/012_worktree_groups.md`・`docs/adr/014_project_images.md`、`docs/specs/005_images_modern_theme.md` を読む。 起点は `internal/features/scan` の `extract.go`（goldmark の抽出）・`sync.go`・`repository.go`、`internal/features/project` のブロック列を作る処理、`internal/shared/db/migrate.go`、`internal/presentation/projectservice.go`、`internal/shared/uncworker`（ReadFile）と、それぞれの既存テスト。

## 今回の実装

- scan: 005「文書の中の画像」の規則で、索引する文書の画像の宛先を worktree の中の相対パスに解決する（Core の純粋な関数）。005「一覧のアイコンとバナー」に従い、列挙で得たファイルからアイコン、README.md の最初の画像からバナーを選ぶ。
- db: スキーマ v4（02 §2 の images・document_images・worktrees の icon_image_id・banner_image_id）。v3 からは索引の表を作り直す移行を足す。
- project: 詳細のブロック列に `image`（代わりの文字・画像 ID・行）を足す。段落の中の画像は段落の後ろに出し、段落の文字から代わりの文字を除く。外部の画像はどこにも出さない。一覧・worktree のモデルにアイコン・バナーの画像 ID を足す。
- presentation: `GetImage(imageId)` を足す（ADR-014）。DB の相対パスを境界検査つきの ReadFile（MaxImageBytes = 5 MiB、上限+1 で打ち切り）で読み、先頭のバイト列で形式を判定して data: URL を返す。失敗は理由コード（not_found・offline・too_large・unsupported）。
- IPC の変更と同じ差分で bindings を生成する（`task bindings`）。UI はこのフェーズでは変えない。

## 作成するテスト

- T1（単体・セキュリティ）`TestResolveImageRef`
- T2（単体）`TestImageBlocks`
- T3（結合）`TestSyncImages`
- T4（単体）`TestMigrateV3ToV4`
- T5（結合・セキュリティ）`TestGetImage`

各ケースは 005 のテスト設計の表に従う。画像は数十バイトの最小の PNG・JPEG・GIF・WebP をテストの中で作る。実装中は変更したパッケージだけを回す。

## 完了条件と報告

005 の T1〜T5 を通し、結果を ID 別に報告する。既存のテスト（XSS・境界・CSP を含む）を緩めずに通す。仕上げに `reifu hook verify` を 1 回通す。

失敗時は CORE.md §3 の局所修正→周辺修正→代替設計の3段階、各3回・計9回まで。同じ失敗の早期打ち切りと FAIL_REASON の規則に従う。テスト改ざん（削除・緩和・スキップ）を禁止する。上限で未解決なら `BLOCKED_REPORT.md` に原因・試行結果を記録して停止する。

終了時に変更ファイル一覧、実行したテスト・ゲートの結果、未確認事項を報告する。次フェーズには、ブロックとモデルに足した項目の名前と GetImage の応答の形を引き継ぐ。

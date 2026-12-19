# Phase 18　フェーズの進捗・プリセット・origin の読み取りと索引スキーマ v3
* **レビュー**: full（固定）

見積もり 15 分（実装・局所テスト約10分、完了ゲート約5分）。

## 参照と引き継ぎ

`CORE.md`、`docs/design/` の 01〜04、`docs/adr/012_worktree_groups.md`・`docs/adr/013_open_origin_url.md`、`docs/specs/003_worktree_groups.md`・`docs/specs/004_phase_progress_filters_tree_origin.md` を読む。 起点は `internal/features/scan` の `worktree.go`・`extract.go`（`ParseReifuMetadata`・`BuildProjectMetadata`）・`sync.go`・`repository.go`、`internal/shared/db/migrate.go`、`internal/features/project` の model・repository・service と、それぞれの既存テスト。

## 今回の実装

- scan: 004「フェーズの進捗」に従い、走査の列挙で得た `prompts/phases/*.md` から総数、completed.json（mtime・サイズが変わったときだけ ReadFile）から完了数を worktree ごとに出す。壊れた completed.json は完了数 0 と警告。
- scan: `ParseReifuMetadata` で `project.preset` を読む（004「プリセットと絞り込み」の検査）。
- scan: 004「origin の URL」に従い、単独のプロジェクトは `.git/config`（`.git` が通常のディレクトリのときだけ）、まとめたプロジェクトは `.bare/config` を RootSession の ReadFile（64 KiB 上限）で読み、`[remote "origin"]` の最初の url を正規化する。正規化は Core の純粋な関数にし、userinfo をどこにも残さない。
- db: スキーマ v3（02 §2）。v2 からは索引の表を作り直す移行を足す。
- project: 一覧・詳細・worktree の一覧のモデルにフェーズの総数・完了数、プリセット、origin を足す。進捗・百分率・状態はフェーズがあればフェーズ、なければタスクで出し、どちらで数えたかを持たせる（02 §3）。
- IPC・bindings・UI はこのフェーズでは変えない。

## 作成するテスト

- T1（単体）`TestPhaseProgress`
- T2（単体・セキュリティ）`TestNormalizeOriginURL`
- T3（単体）`TestParseOriginFromGitConfig`
- T4（結合）`TestSyncPhasesPresetOrigin`
- T5（単体）`TestMigrateV2ToV3`

各ケースは 004 のテスト設計の表に従う。実装中は `go test -mod=readonly ./internal/features/scan ./internal/shared/db ./internal/features/project -count=1` など変更したパッケージだけを回す。時計は既存の偽時計を使う。

## 完了条件と報告

004 の T1〜T5 を通し、結果を ID 別に報告する。既存のテストを緩めずに通す（スキーマ v3 に合わせた fixture の書き換えは可）。仕上げに `reifu hook verify` を 1 回通す。

失敗時は CORE.md §3 の局所修正→周辺修正→代替設計の3段階、各3回・計9回まで。同じ失敗の早期打ち切りと FAIL_REASON の規則に従う。テスト改ざん（削除・緩和・スキップ）を禁止する。上限で未解決なら `BLOCKED_REPORT.md` に原因・試行結果を記録して停止する。

終了時に変更ファイル一覧、実行したテスト・ゲートの結果、未確認事項を報告する。次フェーズには、一覧・詳細のモデルに足した項目の名前を引き継ぐ。

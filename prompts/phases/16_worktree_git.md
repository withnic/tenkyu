# Phase 16　bare 構成の worktree の Git 情報
* **レビュー**: full（固定）

見積もり 10 分（実装・局所テスト約6分、完了ゲート約4分）。

## 参照と引き継ぎ

`CORE.md`、`docs/design/` の 01〜04、`docs/adr/005_git_metadata.md`・`docs/adr/012_worktree_groups.md`、`docs/specs/003_worktree_groups.md` を読む。起点は Phase 15 の worktree の判定結果、ADR-005 の Git 取得（`internal/features/scan` の Git メタデータの Core と Infra、`IsGitConfigSafe`・`FormatGitStamp`）と、それぞれの既存テスト。

## 今回の実装

- ADR-012 の安全条件（`gitdir` の往復一致、`commondir`、リンクなし、`.bare/config` と `config.worktree` の検査、alternates なし）を Core の判定として足し、Infra でファイルを読む。条件を満たさなければ Git 起動 0 回で `worktree_unsupported`。
- 条件を満たす Windows ローカルの worktree は、worktree のディレクトリを作業ディレクトリにして ADR-005 と同じ実行ファイル・環境・固定引数で Git を起動し、worktrees 表に保存する。
- stamp は `<gitdir>/HEAD`、それが指す `.bare` の loose ref、`.bare/packed-refs`、`<gitdir>/logs/HEAD` で作り、未変更なら起動 0 回。WSL は起動 0 回で `wsl`。
- 単独のプロジェクトの Git の扱いは変えない。IPC と UI は変えない。

## 作成するテスト

- T6（単体・セキュリティ）`TestWorktreeGitSafety`
- T7（結合）`TestWorktreeGitMetadata`

各ケースは 003 のテスト設計の表に従う。Git は既存の注入口の偽の実行器とタイマーを使い、実際の git.exe を起動しない。実装中は `go test -mod=readonly ./internal/features/scan -count=1` だけを回す。

## 完了条件と報告

003 の T6・T7 を通し、結果を ID 別に報告する。既存の T-GIT のテストを緩めずに通す。仕上げに `reifu hook verify` を 1 回通す。

失敗時は CORE.md §3 の局所修正→周辺修正→代替設計の3段階、各3回・計9回まで。同じ失敗の早期打ち切りと FAIL_REASON の規則に従う。テスト改ざん（削除・緩和・スキップ）を禁止する。上限で未解決なら `BLOCKED_REPORT.md` に原因・試行結果を記録して停止する。

終了時に変更ファイル一覧、実行したテスト・ゲートの結果、未確認事項を報告する。

# Phase 15　bare 構成の worktree のまとめと索引スキーマ v2
* **レビュー**: full（固定）

見積もり 15 分（実装・局所テスト約10分、完了ゲート約5分）。

## 参照と引き継ぎ

`CORE.md`、`docs/design/` の 01〜04、`docs/adr/005_git_metadata.md`・`docs/adr/012_worktree_groups.md`、`docs/specs/003_worktree_groups.md` を読む。起点は `internal/features/scan/worktree.go`（応急処置の `KeepMainWorktrees`。このフェーズで置き換える）、`internal/features/scan/discover.go`（`walkRootSession`・`ClassifyEntries`）、`internal/features/scan/sync.go`、`internal/shared/db/migrate.go`、`internal/features/search`・`internal/features/project` の repository と、それぞれの既存テスト。

## 今回の実装

- scan: 003「bare 構成と worktree の判定」「代表の worktree」に従い、走査で worktree をまとめる。`.bare` は列挙せず、`.bare/HEAD`・`.bare/worktrees/<名前>/HEAD`・worktree の `.git` だけを RootSession の ReadFile（上限付き）で読む。`gitdir` のパスは比較にだけ使う。`KeepMainWorktrees` と、それを前提にしたテスト（`worktree_test.go`）は新しい判定に置き換える（テストのケースは T1 に引き継ぎ、緩めない）。
- scan の結果モデルに worktree（名前・パス・HEAD のブランチ名・代表か・文書）を足す。単独のプロジェクトは名前が空文字の代表 1 つ。
- db: 02 §2 のスキーマ v2（worktrees 表、documents.worktree_id、代表の部分一意索引）。v1 からは索引の表を作り直して空にする移行を順序付き移行一覧に足す。
- scan の索引更新（sync）を worktree 単位にする。消えた worktree の文書・タスクの削除、代表の付け替え、列挙失敗の範囲の保持。Git の列は worktrees 表に移すが、まとめたプロジェクトの worktree の Git 取得は 16 で足す（このフェーズでは単独のプロジェクトの Git を従来どおり取り、まとめた worktree は `worktree_unsupported`）。
- search・project の repository: 検索は代表の worktree の文書だけ、一覧の進捗・最終更新・Git 情報は代表から、一覧に worktree の数を足す。IPC と UI はこのフェーズでは変えない（一覧の worktree の数は 17 で IPC に出す）。

## 作成するテスト

- T1（単体・セキュリティ）`TestGroupWorktrees`
- T2（単体）`TestWorktreeBranchFromHead`
- T3（結合）`TestSyncWorktreeGroups`
- T4（単体）`TestMigrateV1ToV2`
- T5（結合）`TestSearchRepresentativeOnly`・`TestListRepresentative`

各ケースは 003 のテスト設計の表に従う。実装中は `go test -mod=readonly ./internal/features/scan ./internal/shared/db ./internal/features/search ./internal/features/project -count=1` など変更したパッケージだけを回す。時計は既存の偽時計を使い、実時間を待たない。

## 完了条件と報告

003 の T1〜T5 を通し、結果を ID 別に報告する。既存の T-DISC・T-SYNC・T-SEARCH・T-PROJ のテストを緩めずに通す（スキーマ v2 に合わせた fixture の書き換えは可、アサーションの緩和は不可）。仕上げに `reifu hook verify` を 1 回通す。

失敗時は CORE.md §3 の局所修正→周辺修正→代替設計の3段階、各3回・計9回まで。同じ失敗の早期打ち切りと FAIL_REASON の規則に従う。テスト改ざん（削除・緩和・スキップ）を禁止する。上限で未解決なら `BLOCKED_REPORT.md` に原因・試行結果を記録して停止する。

終了時に変更ファイル一覧、実行したテスト・ゲートの結果、未確認事項を報告する。次フェーズには、worktree の判定結果（親・`gitdir`・HEAD）と worktrees 表の Git 列の書き込み口を引き継ぐ。

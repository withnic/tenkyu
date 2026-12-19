# ADR-008: Codex 実装エージェントのサンドボックス例外

Date: 2026-12-13

## Status

Accepted

## Context

Reifu から起動する Codex の `workspace-write` では、Windows の制限付きトークンにより WebView2 の GPU プロセス、pnpm ストアの操作ロック、Go ビルドキャッシュへのアクセスが拒否され、T-BUILD-01 と関連検証を完了できない。

画面試験だけを対話 PowerShell に分ける案はサンドボックス境界を保てるが、実装と検証が人手の工程で分断され、Reifu の再開が `incomplete` で止まる。書き込み可能なルート追加だけでは GPU プロセスの制限を解消できず、Reifu の設定項目にもない。現状の Codex の既存権限では、本プロジェクトで必要十分な実装・検証が難しいため、このリポジトリの Codex 実装作業を例外とする。

## Decision

`.reifu.jsonc` の実装エージェントは `sandbox.mode = "danger-full-access"`、`approval_policy = "on-request"` とし、`reifu sync` で `.codex/config.toml` に反映する。例外はこのリポジトリの Codex 実装作業に適用し、Reifu のレビューエージェントは `read-only` のままとする。tenkyu アプリ本体の実行権限は変更しない。

`.env` 系・認証情報の閲覧禁止、破壊的コマンドと push の禁止、検証フックは運用ルールとして維持する。

## Consequences

サンドボックス起因のファイル・プロセス制限を避け、WebView2・pnpm・Go キャッシュを使う検証を Reifu から実行できる。人手の対話セッションへ切り替える工程を減らせる。

Codex は OS アカウントがアクセスできるワークスペース外も読み書きでき、サンドボックスによる強制境界は失われる。Reifu の deny 設定は安全策の一部にすぎない。誤操作やプロンプトインジェクションの影響がワークスペース外へ及ぶリスクを受け入れる。

非対話セッションでは GUI 試験が成立しない場合がある。その場合は従来どおり対話 PowerShell で実施し、未確認として記録する。

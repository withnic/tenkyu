# Phase 01b　依存方向検査と完了ゲート

見積もり 24 分（依存キャッシュ準備済み、完了ゲートを含む）。

## 参照と引き継ぎ

`CORE.md`、`docs/design/` の 01〜04、`docs/specs/000_source_spec.md`、`docs/specs/001_initial_mvp.md` を読む。Phase 0 の設計と ADR-001 を受け取る。

依存不足時は対象名・互換版・用途・取得コマンドと実行ディレクトリを BLOCKED_REPORT.md に記録し、そのステップを未完了で終了する。次のランでキャッシュをオフライン確認して再開する。

## 今回の実装

01a の最小 exe と固定済みツールを使い、04 §5 の Go AST・TS 依存検査を実際の配置に導入する。03 §5 の全工程を Taskfile.yml の verify に定義する。verify は最初に `task build:frontend` を実行し、生成された `frontend/dist` を使ってから Go の検査へ進む。クリーンなチェックアウトで Go の `embed` 解決が `dist` 不在で失敗しないようにする。`.reifu.jsonc` の `hooks.verify_command` を `reifu hook verify` とし、`hooks.verify_command_windows` と `hooks.verify_command_unix` は空にする。`workflow.verify_steps` に `[["task", "verify"]]` を登録して `reifu sync` する。機密スキャンの成功後に全体検証を実行し、`workflow.gate_steps` は空として runner の追加ゲートでの二重実行を防ぐ。同期後の Claude Code のフック有無と `CLAUDE.md` の手動・自動検証の指示を照合し、食い違いがあれば入口の指示を同期結果に合わせる。固定版で bindings を空の一時出力先に再生成し、コミット対象の保存版と相対パスの集合・各ファイルのバイト列を照合する工程を、TS 検査・配布ビルドの前に置く。差分パスを報告して失敗させ、一致検査とゲート内の配布ビルドが保存版を書き換えないようにする。正常系・違反 fixture の検出と実行ログを確認する。

## 作成するテスト

- T-GATE-01（単体） 許可・禁止 import と対象ゼロを小さな入力で判定する。
- T-GATE-02（セキュリティ） Core の OS API・標準出力、Presentation の SQL・プロセス呼び出しを含むダミー入力が依存検査で落ちる。
- T-GATE-03（結合） 違反 fixture は archtest・depcruise の該当工程だけに渡し、各終了値が非ゼロになることを確認する。古い bindings（内容不一致・生成ファイルの欠落・余分なファイル）の fixture を一致検査工程へ渡し、各ケースで非ゼロ、差分パスの報告、比較元のファイル構成と内容が実行前後で一致することを確認する。`hooks.verify_command` と `workflow.verify_steps` を照合し、機密スキャンを通過した後の `task verify` が1回だけ動くことを、完了時の `reifu hook verify --force` の出力で確認する。Go テスト、archtest、depcruise、bindings 一致検査、TS 型検査、Vitest、ビルドの各結果を照合する。`workflow.gate_steps` が空であることも確認する。Go テストからゲートを起動しない。

実装中は変更したモジュールの軽量テストのみを実行する。架空データを一時領域に置く。時計・タイマー・待ち時間は差し替え可能にし、偽の時計・モック・短い値で進める。実機の動作確認は短い設定で数分に収め、長時間の実測が必要な項目は人の手動確認に回す。

## 完了条件と報告

001 の T-GATE-01、T-GATE-02、T-GATE-03 をすべて通し、結果を ID 別に報告する。完了時の `reifu hook verify --force` 1回分を T-GATE-03 の正常系と兼ね、各工程の実行ログと Claude Code の検証経路の確認結果を報告する。

失敗時は CORE.md §3 の局所修正→周辺修正→代替設計の3段階、各3回・計9回まで。同じ失敗の早期打ち切りと FAIL_REASON の規則に従う。テスト改ざん（削除・緩和・スキップ）を禁止する。上限で未解決なら `BLOCKED_REPORT.md` に原因・試行結果を記録して停止する。

終了時に変更ファイル一覧、実行したテスト・ビルド・ゲートの結果、未確認事項を報告する。次フェーズには固定した版、ビルドと検証の入口、依存検査の対象パスを引き継ぐ。

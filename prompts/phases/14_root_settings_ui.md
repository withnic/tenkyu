# Phase 14　設定画面と SettingsService
* **レビュー**: light

見積もり 15 分（依存キャッシュ準備済み、実装・局所テスト約10分、完了ゲート約5分）。

## 参照と引き継ぎ

`CORE.md`、`docs/design/` の 01〜04、`docs/adr/011_root_settings_sources.md`、`docs/specs/002_root_settings.md` を読む。13 の合成・検査・保存の Core の入口を使う。起点は `internal/presentation/scan_service.go`・`internal/presentation/errors.go`、`cmd/tenkyu/main.go`（サービス登録）、`frontend/src/features/scan/`・`frontend/src/features/project/components/`（空状態の案内とヘッダー）と、それぞれの既存テスト。

## 今回の実装

- `internal/presentation` に SettingsService を足す。`GetRootSettings()`（ルートの出どころ・環境・パス・状態、hayate のパス・状態・除外理由、config のパス・設定エラー、revision）、`AddRoot(path, revision)`、`RemoveRoot(path, revision)`、`PickFolder()`（フォルダ選択ダイアログ。キャンセルは空文字）。追加・削除の成功後は既存の走査トリガーで再スキャンを始める（実行中なら合流）。エラーは既存の IPC エラー（invalid_input・not_found・conflict・io_error）に変換する。ダイアログは interface で注入し、本番は Wails の `OpenFileDialog`（`CanChooseDirectories`）を使う。
- `cmd/tenkyu` でサービスを登録し、`task bindings` で `frontend/bindings` を作り直す。
- `frontend/src/features/settings/` に設定画面を足す。002「設定画面」に従い、ヘッダーの「設定」ボタンと空状態の案内から開く。hayate のルートには削除ボタンを出さない。文言は日本語。表示は textContent で行い、既存の CSP・ナビゲーション遮断を変えない。

## 作成するテスト

- T7（結合）`TestSettingsService`
- T8（単体）`settings.test.ts`
- M1（手動）手動確認の手順を `docs/acceptance/root_settings.md` に残す（配布 exe で実際の hayate 設定・WSL・フォルダ選択ダイアログを確かめる手順と記録欄。実施は人が行う）

各ケースは 002 のテスト設計の表に従う。実装中は `go test -mod=readonly ./internal/presentation -count=1` と、frontend の該当テストだけを回す。ダイアログはテストで開かない。

## 完了条件と報告

002 の T7・T8 を通し、M1 の手順を残し、結果を ID 別に報告する。`task check:bindings` の一致を確かめる。仕上げに `reifu hook verify` を 1 回通す。

失敗時は CORE.md §3 の局所修正→周辺修正→代替設計の3段階、各3回・計9回まで。同じ失敗の早期打ち切りと FAIL_REASON の規則に従う。テスト改ざん（削除・緩和・スキップ）を禁止する。上限で未解決なら `BLOCKED_REPORT.md` に原因・試行結果を記録して停止する。

終了時に変更ファイル一覧、実行したテスト・ゲートの結果、未確認事項（M1 は未実施として）を報告する。

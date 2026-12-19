# Phase 13　hayate のルートの合成と config.jsonc の保存
* **レビュー**: full（固定）

見積もり 15 分（依存キャッシュ準備済み、実装・局所テスト約10分、完了ゲート約5分）。

## 参照と引き継ぎ

`CORE.md`、`docs/design/` の 01〜04、`docs/adr/011_root_settings_sources.md`、`docs/specs/002_root_settings.md` を読む。起点は `internal/features/scan/repository.go`（設定の読込・初回保存）、`internal/features/scan/model.go`（`NewConfig`・`ConfigError`・`Root`）、`cmd/tenkyu/main.go`（ConfigLoader の組み立て）と、それぞれの既存テスト。

## 今回の実装

- scan の Infra に hayate の設定ローダーを足す。保存先は `%USERPROFILE%\.hayate.jsonc`（`TENKYU_HAYATE_PATH` で差し替え）。ホームディレクトリは引数で注入する。002 の変換規則・ファイルの状態の表に従い、エントリ単位の除外理由を返す。
- scan の Core に config と hayate のルートの合成を足す。config の中の重複・包含は従来の `ConfigError`、hayate が関わる重複・包含は 002「ルートの合成」に従ってまとめ、内側のルートには外側を示す情報を持たせる。合成結果を走査の設定スナップショットとし、hayate の設定エラーでは走査を止めて索引を保持する。
- scan に追加・削除の検査と保存を足す。検査は 002「追加・削除の検査」の表に従う（Core）。保存は hujson で `roots` の値だけを置き換え、revision（原本 SHA-256）の照合、同一ディレクトリの一時ファイルからの原子的な置換、失敗時の後片付けを行う（Infra）。保存と走査の設定再読込を直列化する。
- `cmd/tenkyu` で hayate ローダーを走査の ConfigLoader に組み込む。
- IPC と UI はこのフェーズでは変えない（14 で足す）。

## 作成するテスト

- T1（単体）`TestParseHayateRoots`
- T2（単体）`TestLoadHayateFileStates`
- T3（単体）`TestMergeRoots`
- T4（結合）`TestSyncWithHayateRoots`
- T5（単体・セキュリティ）`TestConfigRootsEdit`
- T6（結合・セキュリティ）`TestSaveConfigAtomic`

各ケースは 002 のテスト設計の表に従う。実装中は `go test -mod=readonly ./internal/features/scan -count=1` など変更したパッケージだけを回す。架空データは一時ディレクトリに置き、実際のホームの `.hayate.jsonc` を読まない。時計は既存の偽時計を使い、実時間を待たない。保存と再読込の直列化を変えるので、仕上げに `go test -race` を scan パッケージに 1 回だけ回してよい（ツールチェーンが対応していなければ未確認として報告する）。

## 完了条件と報告

002 の T1〜T6 をすべて通し、結果を ID 別に報告する。既存の T-CFG・T-SYNC のテストを緩めずに通す。仕上げに `reifu hook verify` を 1 回通す。

失敗時は CORE.md §3 の局所修正→周辺修正→代替設計の3段階、各3回・計9回まで。同じ失敗の早期打ち切りと FAIL_REASON の規則に従う。テスト改ざん（削除・緩和・スキップ）を禁止する。上限で未解決なら `BLOCKED_REPORT.md` に原因・試行結果を記録して停止する。

終了時に変更ファイル一覧、実行したテスト・ゲートの結果、未確認事項を報告する。次フェーズには、設定画面が使う取得（ルートと出どころ・状態・hayate の状態・revision）と追加・削除の Core の入口を引き継ぐ。

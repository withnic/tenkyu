# ADR-010: WebView2 ホストの遷移・新規ウィンドウ遮断を固定版 Wails の最小パッチで接続する

Date: 2026-12-16

## Status

Accepted

## Context

ホストは初期アプリ URL だけを許可し、外部へのトップレベル遷移とすべての新規ウィンドウを拒否する（設計 03 §4）。固定版 Wails v3.0.0 の Windows アダプターを確認した結果は次のとおり。

- `edge.Chromium.NavigationStartingCallback` は sender だけを受け取り、イベント引数（URI・Cancel）を捨てる。`application` もこのイベントを公開しない。
- `NewWindowRequested` は登録されていない（vtable の枠だけがある）。既定動作で WebView2 が別プロセスのポップアップを開く。
- `events.Windows.WebViewNavigationCompleted` は完了後の通知で、取り消しに使えない。

採らなかった案:

- reflect・unsafe で非公開の `chromium` フィールドから `ICoreWebView2` を取り出して自前で登録する案。非公開の構造体配置に依存し、版を上げたときに黙って壊れる。
- CSP とフロントの操作抑止だけに頼る案。ホスト側の最終防衛線がなくなる（CSP とフロントの操作抑止は 10b で追加する）。
- パッチ済みの Wails（約 29 MB）をリポジトリに入れる案。差分が埋もれ、機密スキャンの対象も膨らむ。

## Decision

- `tools/wailspatch`（独立した Go モジュール）が、モジュールキャッシュの `github.com/wailsapp/wails/v3@v3.0.0` から `go.mod`・`LICENSE`・`internal/`・`pkg/`（`_test.go` を除く）を `third_party/wails-v3.0.0-tenkyu/`（gitignore 対象）にコピーする。書き換える 4 ファイルの SHA-256 を照合し、各アンカーがちょうど 1 回現れることを確かめてから最小の追加を行う。
  - edge: `ICoreWebView2NavigationStartingEventArgs`（`GetUri`・`PutCancel`）、`ICoreWebView2NewWindowRequestedEventArgs`（`GetUri`・`PutHandled`）、そのハンドラ、`AddNewWindowRequested` の登録（失敗時は WebView2 の初期化失敗として扱う）。
  - application: `WindowsWindow.NavigationStarting` / `NewWindowRequested` フックと、公開インターフェース `WebviewNavigationStartingEvent`（`URI`・`Cancel`）・`WebviewNewWindowRequestedEvent`（`URI`・`SetHandled`）。
- `go.mod` の `replace github.com/wailsapp/wails/v3 v3.0.0 => ./third_party/wails-v3.0.0-tenkyu` で参照する。Taskfile の `deps:wails` が生成し、Go を扱う各タスクが依存する。生成物の印（`.tenkyu-wails-patch`）がパッチの指紋と一致すれば何もしない。
- `cmd/tenkyu/host_navigation.go` の `hostNavigationGuard` が、URL 判定関数 `isInitialAppURL` で `http://wails.localhost/`（フラグメントだけ違いを許す）だけを許可する。URI を読めない遷移も取り消す。新規ウィンドウは宛先にかかわらず処理済みにし、ウィンドウを渡さない。
- 再現手順: `go mod download github.com/wailsapp/wails/v3@v3.0.0` 済みのキャッシュで `task deps:wails`（または `tools/wailspatch` で `go run . -dest ../../third_party/wails-v3.0.0-tenkyu`）を実行する。ネットワークは使わない。

## Consequences

- 2026-12-16、Windows 11（10.0.26300）、WebView2 Runtime 159.0.4402.55 で `TestHostNavigation10a`（desktoptest）を実行した。ガードありでは初期 URL を許可し、`via=top` の外部遷移を取り消した。`window.open` と `target=_blank` の 2 件を処理済みにし、`window.open` は null を返した。1.5 秒後と 3 秒後のページは `http://wails.localhost/` のままで、プロセスツリーの可視ウィンドウは 1 だった。ガードなしの対照では、ページが外部へ遷移して probe が届かず、可視ウィンドウは 3 になった。
- 新しいワークツリーやクリーンなチェックアウトでは、Go のビルド前に `task deps:wails` が必要になる（Taskfile 経由なら自動）。Wails を上げるときは、ピン留めしたハッシュとアンカーを新しい版で確認し直す。
- 開発サーバー（`FRONTEND_DEVSERVER_URL`）で開始 URL にポートが付くと、初期 URL と一致せずに遷移が止まる。配布 exe は埋め込みアセットだけを使うので、これを受け入れる。
- iframe 内の遷移（FrameNavigationStarting）は対象外とし、10b の CSP（`frame-src 'none'`）で塞ぐ。

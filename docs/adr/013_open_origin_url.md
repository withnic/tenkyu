# ADR-013: origin の URL を既定のブラウザで開く

Date: 2026-12-17

## Status

Accepted

## Context

プロジェクトの origin（GitHub など）をアプリから開きたい。03 §4・ADR-010 は WebView の外部へのナビゲーション・新規ウィンドウ・a 要素をすべて止めており、文書の中のリンクも操作できない文字列にしている。

## Decision

- WebView のナビゲーション制限は変えない。外部を開く経路は IPC `OpenOrigin(projectId)` の 1 つだけにする。
- 開く URL はクライアントから受け取らず、Go が走査で `.git/config`・`.bare/config` の `[remote "origin"]` から作って DB に保存した正規化済みの値を読む。開く直前にスキーム（http/https）・host あり・userinfo なしを再検査し、Wails の Browser.OpenURL で既定のブラウザに渡す。
- 正規化で userinfo を落とし、ssh・scp 形式は https に直す。ほかの形は URL なしにする。
- UI は a 要素を作らず、ボタンで OpenOrigin を呼ぶ。

## 採らなかった案

- 文書の中のリンクも開けるようにする: 任意の URL を開く経路になり、文書の内容しだいで外部を開ける。
- a 要素で外部へ遷移させてホストで拾う: ADR-010 のナビゲーションの止め方に例外を足すことになり、境界が増える。
- git.exe で `remote get-url` を取る: WSL では Git を起動しないので出せず、設定ファイルを読めば足りる。

## Consequences

origin を開けるのはリポジトリの設定に書かれた http/https のホストだけ。insteadOf・include を使う構成では、実際に使われる URL と違うことがある。

# フェーズの進捗・絞り込み・文書のツリー・origin のリンクの手動確認（M1）

docs/specs/004_phase_progress_filters_tree_origin.md の M1（AC05・AC06）の記録先。ツリーの見た目・狭い幅での配置と、既定のブラウザの起動は jsdom（T7・T8）では確かめられないため、配布 exe で人が確かめる。

## 1. 状態

| 対象 | 状態 | 備考 |
| --- | --- | --- |
| M1 | 未確認 | 検収者が実機で実施する |

## 2. 記録する環境

| 項目 | 値 |
| --- | --- |
| 実施日・実施者 | 未記録 |
| 配布 exe の SHA-256（`Get-FileHash build\tenkyu.exe`） | 未記録 |
| Windows の版 | 未記録 |
| 既定のブラウザ | 未記録 |
| WSL のディストリビューション名と版（`wsl -l -v`） | 未記録 |

## 3. 準備

1. `task build` で `build\tenkyu.exe` を作る。
2. 走査するルート（例: `C:\Users\me\projects`）の下に、`docs/design/`・`docs/specs/`・`docs/adr/`・`prompts/` と直下の `CORE.md`・`README.md` を持つプロジェクトを 1 つ用意する（reifu で作ったものでよい）。origin を GitHub の URL（例: `git remote add origin git@github.com:example/sample.git`）にしておく。
3. 比べるために、origin が `https://example.com/org/repo.git` の普通のリポジトリ（`.git` がディレクトリ）と、bare 構成のリポジトリ（`<親>\.bare\config` に origin）を 1 つずつ置く。
4. WSL のルート（例: `\\wsl.localhost\Ubuntu\home\me\src`）の下にも、origin のあるリポジトリを 1 つ用意する。

## 4. 手順と記録

| # | 手順 | 期待する結果 | 結果 |
| --- | --- | --- | --- |
| 1 | `tenkyu.exe` を起動し、2 のプロジェクトを開く | 文書が左の列に縦のツリーで出て、目次・本文がその右に並ぶ。直下の `CORE.md`・`README.md` が先頭、その後に `docs/`・`prompts/`。`docs/` の中はフォルダ（`adr/`・`design/`・`specs/`）が先でファイルが後（AC05） | 未確認 |
| 2 | 開いた直後のフォルダの開閉を見る | 1 階層目（`docs/`・`prompts/`）と、選ばれている文書を含むフォルダだけが開いている。`docs/adr/` などは閉じている（AC05） | 未確認 |
| 3 | `docs/specs/` をクリックして閉じ、もう一度クリックして開く | 中の文書が隠れ・現れ、印（▸／▾）が変わる。本文の表示は変わらない（AC05） | 未確認 |
| 4 | Tab で `docs/adr/` に移り、Enter、続けて Space を押す | Enter で開き Space で閉じる。1 回の押下で 1 回だけ切り替わり、画面がスクロールしない（AC05） | 未確認 |
| 5 | ツリーの文書を選ぶ | 選んだ文書が強調され、右の本文と目次がその文書に変わる。開閉の状態はそのまま（AC05） | 未確認 |
| 6 | 長いファイル名・深い階層の文書を見る | 名前が折り返されて読め、横にはみ出さない。名前にマウスを置くと相対パスが出る | 未確認 |
| 7 | ウィンドウの幅を 720px 以下に狭める | ツリーが文書表示（目次・本文）の上に移る。広げると左の列に戻る（AC05） | 未確認 |
| 8 | 検索で `docs/adr/` の中の文書の一致行を選ぶ | その文書が開き、`docs/adr/` が開いて一致行へ移る | 未確認 |
| 9 | 2 のプロジェクトの詳細で origin のボタン（`github.com/example/sample`）を押す | 既定のブラウザで `https://github.com/example/sample` が開く。アプリの画面は移動しない（AC06） | 未確認 |
| 10 | 3 の普通のリポジトリ・bare 構成のリポジトリ、4 の WSL のリポジトリで origin のボタンを押す | どれも `host/path` が出て、既定のブラウザで開く。userinfo やトークンは表示されない（AC06） | 未確認 |

## 5. 結果の記録

未確認の手順・期待と違った手順があれば、ここに手順の番号・見えたこと・スクリーンショットの置き場所を書く。

# bare 構成の worktree のまとめの手動確認（M1）

docs/specs/003_worktree_groups.md の M1（AC01・AC04・AC06）の記録先。実機の WSL と本物の `git worktree` の構成は模擬（T1〜T9）では確かめきれないため、配布 exe で人が確かめる。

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
| Git の版（`git --version`） | 未記録 |
| WSL のディストリビューション名と版（`wsl -l -v`） | 未記録 |

## 3. 準備

1. `task build` で `build\tenkyu.exe` を作る。
2. 走査するルート（例: `C:\Users\me\projects`）の下に、reifu の bare 構成のリポジトリを 1 つ用意する。`<親>\.bare\` と `<親>\main\`、`reifu worktree add` で作った `<親>\feat-x\`（ブランチ `feat/x`）があり、どの worktree にも `.reifu.jsonc` がある状態にする。
3. `feat-x` の仕様書のタスクを 1 つだけ main と違う状態（チェックの有無）にしてコミットしておく（切り替えで中身と進捗が変わるのを見るため）。
4. WSL のルート（例: `\\wsl.localhost\Ubuntu\home\me\src`）の下にも、同じ形の bare 構成を 1 つ用意する。
5. 比べるために、bare 構成でない普通のリポジトリ（`.git` がディレクトリ）を 1 つ同じルートに置く。

## 4. 手順と記録

| # | 手順 | 期待する結果 | 結果 |
| --- | --- | --- | --- |
| 1 | `tenkyu.exe` を起動し、再スキャンが終わるまで待つ | Windows の bare 構成が一覧に 1 行だけ出て「worktree 2」が添えられる。名前・概要・進捗は main のもの。普通のリポジトリは従来どおり 1 行で、worktree の数は出ない（AC01） | 未確認 |
| 2 | Windows の bare 構成の行を開く | 詳細の上部に `main（main）`・`feat-x（feat/x）` の切り替えが進捗付きで出て、main に「代表・検索対象」が付き、main が選ばれている。Git のブランチ・最終コミットが「worktree は対象外」ではなく実際の値で出る（AC04・AC06） | 未確認 |
| 3 | `feat-x（feat/x）` を選ぶ | 文書・目次・タスクの状態が feat-x のものに変わる。文書ごとに「読み取り専用：代表の worktree 以外は閲覧だけです」が出て、チェックボックスが押せない（AC04・AC05） | 未確認 |
| 4 | 別の文書を選んでから、同じ worktree のまま一覧へ戻らずに「再スキャン」を押す | feat-x が選ばれたままになる | 未確認 |
| 5 | 「← 一覧」で戻り、同じ行をもう一度開く | main（代表）が選ばれた状態に戻る | 未確認 |
| 6 | feat-x を選んだ状態で、ターミナルで `git worktree remove feat-x` を実行してその worktree を消し、「再スキャン」を押す | 「選んでいた worktree が見つからないので代表を表示しています」が出て main が表示される。一覧の worktree の数が消える（AC04・AC07） | 未確認 |
| 7 | WSL の bare 構成の行を開く | 一覧に 1 行だけ出て、切り替えにブランチ名が出る。Git 情報は「WSL のため Git 情報なし」のまま（AC04・AC06） | 未確認 |

## 5. 後片付け

準備で作った worktree やリポジトリが不要なら消す。`git worktree remove` を使い、`.bare` を直接消さない。

## 6. 気づいたこと

（実施時に記入する）

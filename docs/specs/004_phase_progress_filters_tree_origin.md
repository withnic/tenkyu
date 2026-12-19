# 004 フェーズの進捗・プリセットとタグの絞り込み・文書のツリー・origin のリンク

## 背景・目的

- 進捗は文書のチェックボックスの数で出していた。reifu はフェーズを完了にしても仕様書のチェックを付けないので、実装が終わったプロジェクトも 100% にならない。プロジェクトの進み具合は reifu のフェーズの完了数で見たい。
- プロジェクトが増えたので、プリセット（`.reifu.jsonc` の `project.preset`）と技術タグで一覧を絞り込みたい。
- 詳細画面の文書の一覧が横に並んでいて読みにくい。`docs/design/`・`docs/specs/` などの階層のとおりにツリーで見たい。
- Git のリポジトリなら origin の URL を出し、押すと既定のブラウザで開けるようにしたい。

## スコープ

| 対象 | 内容 |
| --- | --- |
| In | フェーズの完了数・総数の読み取りと一覧・詳細・worktree の切り替えでの表示、プリセットの読み取り、プリセットと技術タグによる一覧の絞り込み、詳細画面の文書のツリー表示、origin の URL の読み取り・正規化・表示、既定のブラウザで開く IPC、索引スキーマ v3 |
| Out | フェーズの実行・完了の書き換え、検索結果の絞り込み、絞り込みの保存（再起動で解除）、origin 以外のリモート、ブラウザの指定、文書ツリーの開閉状態の保存 |

## 詳細仕様

### フェーズの進捗

- 総数は worktree（単独のプロジェクトはそのディレクトリ）の `prompts/phases/` 直下の `*.md` の数（`README.md` を除く。大小文字は環境の規則に従う）。走査の列挙で得たファイルから数え、追加の列挙はしない。
- 完了数は `prompts/phases/completed.json`（1 MiB 以下、UTF-8 の JSON）の `phases` のうち、`status` が `"completed"` で、同じ名前の `<名前>.md` が今あるものの数。`version` が 1 以外・文法エラー・型の違いは完了数 0 とし、警告（partial にはしない）を出す。
- completed.json は mtime・サイズが前回と違うときだけ読み直す。
- `prompts/phases/` に `*.md` がないプロジェクトは「フェーズなし」とし、進捗には従来のタスクの数（完了数 / 総数）を出す。
- 一覧の進捗・百分率・状態は、フェーズがあればフェーズで出す。状態は、接続中で未完了のフェーズがあれば active、すべて完了なら idle、切断中は offline を優先（02 §3 のタスクの規則をフェーズに置き換える）。フェーズなしは従来どおりタスクで決める。
- 表示は「フェーズ 25/25（100%）」「タスク 21/33（64%）」のように、何を数えたかを添える。文書ごとのタスクの数は詳細で従来どおり出す。
- まとめたプロジェクト（003）では一覧は代表の worktree、worktree の切り替えの各選択肢にはその worktree のフェーズの進捗を出す。

### プリセットと絞り込み

- プリセットは代表の worktree の `.reifu.jsonc` の `project.preset`（文字列、前後空白を除いて 1〜64 文字、制御文字なし）。それ以外・未指定は空文字。
- 一覧（ツリー・テーブル・カード）の上に、プリセットの選択（「すべて」＋索引にあるプリセットの名前順）と技術タグの選択（複数選択、索引にあるタグの名前順）を置く。
- 条件は「プリセットが一致」かつ「選んだタグをすべて持つ」。何も選ばなければ全件。絞り込みは TS が一覧の取得結果に対して行い、IPC は変えない（一覧にプリセットを足すだけ）。
- 絞り込みで 0 件になったら「条件に合うプロジェクトはありません」と「絞り込みを解除」を出す。選択はアプリを開いている間だけ保つ。

### 文書のツリー

- 詳細画面の文書の一覧を、相対パスの `/` で区切った階層のツリーにする。直下のファイル（CORE.md・README.md など）を先頭に、その後にフォルダ。各階層の中はフォルダ、ファイルの順で、それぞれ名前の昇順（大小文字を畳んで比べ、同じなら元の文字列）。
- フォルダは開閉でき、最初は選択中の文書を含むフォルダと 1 階層目（`docs/`）が開いている。開閉はキーボード（Enter・Space）でもできる。
- ツリーは縦に並べ、文書表示（目次・本文）の左の列に置く。狭い幅では文書表示の上に置く。
- 文書の選択・一致行への移動など、既存の操作は変えない。

### origin の URL

- 読む設定は、単独のプロジェクトは `<プロジェクト>/.git/config`（`.git` が通常のディレクトリのときだけ）、まとめたプロジェクトは `<親>/.bare/config`。64 KiB 以下。走査の RootSession の ReadFile で読むので、WSL でも読める。Git は起動しない。`.git` がファイル（bare 構成でない linked worktree）なら読まない。
- `[remote "origin"]` の最初の `url` を使う。include・insteadOf は解釈しない。
- 正規化（`https://<host>/<path>` にする）:

| 元の形 | 結果 |
| --- | --- |
| `https://[user[:pass]@]host[:port]/path[.git]` | `https://host[:port]/path`（userinfo と末尾の `.git`・`/` を除く） |
| `http://…` | 同じ規則で `http://` のまま |
| `ssh://[user@]host[:port]/path[.git]` | `https://host/path`（ポートを除く） |
| `user@host:path[.git]`（scp 形式） | `https://host/path` |
| それ以外（ローカルパス・`file://`・`git://` など）、host が空、制御文字・空白を含む | URL なし（設定の値は保存しない） |

- userinfo（トークン・パスワードを含みうる）は保存・表示・ログのどこにも残さない。正規化後の URL は 2048 文字以下。
- 一覧の詳細表示と詳細画面に `host/path` を表示し、押すと開く。`a` 要素は作らず、ボタンとして描画する（03 §4）。
- IPC `OpenOrigin(projectId)` を足す。Go は DB に保存した正規化済みの URL を読み、スキームが http/https・host あり・userinfo なしを再検査してから既定のブラウザで開く（Wails の Browser.OpenURL）。クライアントから URL は受け取らない。URL がない・検査に落ちたら `not_found`／`invalid_input`。WebView のナビゲーション制限（ADR-010）は変えない。

### 索引スキーマ v3

- projects に `preset TEXT NOT NULL DEFAULT ''`・`origin_url TEXT`（nullable）、worktrees に `phases_total INTEGER`・`phases_completed INTEGER`（フェーズなしは null）・`phases_stamp TEXT`（completed.json の mtime・サイズ）を足す。
- v2 から v3 へは、v1→v2 と同じく索引の表を作り直して全文書を読み直す（ADR-012 と同じ理由）。

### セキュリティ制約

- 読むファイルは上記の completed.json・`.git/config`・`.bare/config` だけ足す。どれも走査の境界検査・リンクの扱い・サイズの上限を通す。
- 外部を開くのは `OpenOrigin` だけで、開く URL は Go が DB から読み、再検査したもの。プリセット・タグ・フェーズの名前は textContent で表示する。

## 受け入れ基準

- [ ] AC01　フェーズのあるプロジェクトは一覧・詳細に「フェーズ 完了数/総数（百分率）」が出て、すべて完了なら 100%・idle になる。completed.json を変えると次の走査で追従する。フェーズのないプロジェクトは「タスク 完了数/総数」が出る。
- [ ] AC02　まとめたプロジェクトでは一覧は代表の worktree のフェーズ、worktree の切り替えの選択肢には各 worktree のフェーズが出る。
- [ ] AC03　completed.json が壊れている・version が違う・`.md` のない名前を含む場合も走査は止まらず、完了数は規則どおりに数えられる。
- [ ] AC04　一覧をプリセットと技術タグ（複数）で絞り込め、ツリー・テーブル・カードのどれにも効く。0 件なら案内と解除が出る。
- [ ] AC05　詳細画面の文書がフォルダの階層のツリーで縦に並び、開閉でき、選択中の文書のフォルダが最初から開いている。キーボードで開閉できる。
- [ ] AC06　origin のある Git のプロジェクト（通常の .git と bare 構成、Windows と WSL）に origin の `host/path` が出て、押すと既定のブラウザで開く。https・http・ssh・scp 形式が正規化され、userinfo は保存・表示されない。
- [ ] AC07　origin がない・ローカルパスなどの URL では何も出ない。`OpenOrigin` はクライアントから URL を受け取らず、DB の URL が検査に落ちたら開かない。
- [ ] AC08　v2 の索引を開くと v3 に移行し、次の走査で全プロジェクトが索引し直される。

## テスト設計

| ID | 種別 | 受け入れ項目 | 置き場所 | テスト名の案 | 差し替える対象・入力 | 観測する結果 |
| --- | --- | --- | --- | --- | --- | --- |
| T1 | 単体 | AC01・AC03 | internal/features/scan | TestPhaseProgress | `.md` の名前の一覧と completed.json のバイト列 | 総数は README.md を除く `*.md`、完了数は completed かつ `.md` があるものだけ。壊れた JSON・version 違い・型違い・1 MiB 超は 0 と警告。Windows の大小文字 |
| T2 | 単体・セキュリティ | AC06・AC07 | internal/features/scan | TestNormalizeOriginURL | URL の文字列 | 表の各形の結果。userinfo（トークン）が結果に残らない。ローカルパス・file・git・空 host・制御文字・2048 文字超は URL なし |
| T3 | 単体 | AC06・AC07 | internal/features/scan | TestParseOriginFromGitConfig | config のバイト列 | `[remote "origin"]` の最初の url。ほかのリモート・コメント・大小文字の違うセクション名・64 KiB 超・include は使わない |
| T4 | 結合 | AC01・AC02・AC06・AC08 | internal/features/scan | TestSyncPhasesPresetOrigin | 一時の FS と DB、偽時計 | 単独とまとめたプロジェクトでフェーズ・プリセット・origin が保存される。completed.json の変更で次の走査が追従し、変わらなければ読み直さない。`.git` がファイルの worktree では config を読まない |
| T5 | 単体 | AC08 | internal/shared/db | TestMigrateV2ToV3 | v2 の DB | user_version が 3、索引の表が作り直され空。失敗の注入で v2 のまま |
| T6 | 結合・セキュリティ | AC01・AC06・AC07 | internal/presentation | TestProjectPhasesAndOrigin / TestOpenOrigin | 一時 DB、偽のブラウザ | 一覧・詳細にフェーズ・プリセット・origin が出る。OpenOrigin は DB の URL だけを偽のブラウザに渡す。URL なしは not_found、DB に不正な URL を直接入れると invalid_input で開かない |
| T7 | 単体 | AC01・AC02・AC04・AC06 | frontend/src/features/project | filters.test.ts / origin.test.ts | 生成 bindings の vi.mock | フェーズとタスクの表示の区別、プリセットとタグの AND 絞り込み、0 件の案内と解除、3 つの表示の切り替えでも絞り込みが保たれる。origin はボタンで、押すと OpenOrigin が 1 回呼ばれ、a 要素がない |
| T8 | 単体 | AC05 | frontend/src/features/project | tree.test.ts | 文書の fixture | 階層と並び順、選択中の文書のフォルダが開いている、開閉（クリック・Enter・Space）、文書の選択が既存どおり |
| M1 | 手動 | AC05・AC06 | 配布 exe／実機 | — | 実機のプロジェクト（Windows と WSL、GitHub の origin） | ツリーの読みやすさと狭い幅での配置、origin のボタンで既定のブラウザが開くことを確かめる |

- 差し替えるもの: RootSession（既存の memorySession・一時ディレクトリ）、時計（既存の偽時計）、ブラウザを開く処理（presentation の interface で注入し、テストではブラウザを開かない）、移行の失敗（順序付き移行一覧）。
- 手動確認（M1）: 既定のブラウザの起動と見た目は jsdom では確かめられないため、配布 exe で人が行う。記録先は `docs/acceptance/phase_progress_filters_tree_origin.md`。

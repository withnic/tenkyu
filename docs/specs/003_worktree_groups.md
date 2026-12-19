# 003 bare 構成の worktree を 1 つのプロジェクトにまとめる

## 背景・目的

reifu の bare 構成（`<親>/.bare/` ＋ `<親>/main/`・`<親>/feat-x/` などの worktree）では、どの worktree にも `.reifu.jsonc` があり、同じリポジトリが worktree の数だけ一覧に並んでいた。応急処置として main（または master）の worktree だけを数えるようにした（02 §1）が、作業中の worktree の仕様書・タスクは見られない。

- 同じ親の worktree を 1 つのプロジェクトにまとめ、詳細画面で worktree を切り替えて中身を見られるようにする。
- 一覧・検索の代表は main（既定ブランチの worktree）とする。
- worktree のブランチ名と、Windows ローカルでは Git 情報（ブランチ・最終コミット）を出す。

## スコープ

| 対象 | 内容 |
| --- | --- |
| In | bare 構成の検出と worktree のまとめ、代表の worktree の決定、全 worktree の文書の索引、検索・一覧を代表に限ること、詳細画面の worktree の切り替え、worktree のブランチ名の表示、Windows ローカルの worktree の Git 情報（ADR-012）、代表以外の worktree の閲覧専用化、索引スキーマ v2 |
| Out | bare 構成でない linked worktree（通常のリポジトリから `git worktree add` したもの）のまとめ、代表以外の worktree のチェック操作、worktree の作成・削除・切り替えなどの Git 操作、検索での worktree の指定、WSL の Git 情報（従来どおり欠測） |

## 詳細仕様

### bare 構成と worktree の判定

- **bare 構成の親**: 直下に `.bare` という名前の通常のディレクトリ（リンクでない）を持つディレクトリ。`.bare` の中は走査で列挙しない（枝ごと除外し、下記のファイルだけを読む）。
- **worktree**: bare 構成の親の直下の子ディレクトリ `<名前>` のうち、次をすべて満たすもの。
  - 直下に `.reifu.jsonc` と、通常ファイルの `.git`（リンクでない、1 KiB 以下）がある。
  - `.git` の内容が 1 行の `gitdir: <パス>` で、そのパスが `<親>/.bare/worktrees/<名前>` を指す。Windows は区切りと大小文字を畳んで比べ、相対パスは worktree からの相対として解決する。WSL は Linux 側の絶対パス（ルートの UNC から `\\wsl.localhost\<distro>` を除いて `/` 区切りにしたもの）か相対パスで比べる。
  - `<親>/.bare/worktrees/<名前>/HEAD` が読める（256 バイト以下）。
- 条件を満たさない子ディレクトリ（`.git` がディレクトリ、`gitdir` が別の場所を指す、HEAD が読めないなど）は従来どおり単独のプロジェクトとして扱う。
- 親自身が `.reifu.jsonc` を持っていても、worktree が 1 つ以上あれば親はプロジェクトにせず、まとめたプロジェクトだけを作る。worktree が 1 つもなければ親は従来どおり扱う。
- ファイルの読み込みは走査の RootSession の ReadFile（上限付き）を使い、境界検査・リンクの扱いは従来どおり（03 §4）。`gitdir` のパスは比較にだけ使い、そのパスを開かない。

### 代表の worktree

次の順で 1 つ決める。

1. `<親>/.bare/HEAD` が `ref: refs/heads/<B>` のとき、HEAD が `ref: refs/heads/<B>` の worktree（複数あれば名前の昇順で先頭）。
2. 名前が `main`、次に `master` の worktree。
3. 名前の昇順で先頭の worktree。

worktree の HEAD が `ref: refs/heads/<x>` ならブランチ名 `<x>`、それ以外（detached・不正）はブランチ名 null とする。HEAD の解析は既存の `ParseGitHeadRef`・`ValidateGitRefPath` を使う。

### プロジェクトと索引

- まとめたプロジェクトのパスは親ディレクトリ、ID は親の環境込み正規化パスから作る（02 §2 と同じ規則）。名前・概要・技術タグは代表の worktree から取る。
- 単独のプロジェクトも「worktree 1 つ（名前は空文字・代表）」として同じ表に入れる。
- 文書は worktree ごとに数え、MaxDocumentsPerProject・MaxDocumentBytes も worktree ごとに適用する。
- 走査で消えた worktree は、その文書・タスクを索引から除く。代表が変わったら次の走査で付け替える。列挙に失敗した範囲は従来どおり保持する。
- 索引スキーマを v2 にする（02 §2）。v1 からの移行は、索引の表（roots 以外も含む全表）を作り直して空にし、次の走査で全文書を読み直す。索引は原本から作り直せるキャッシュで、pending_updates が消えても全文書を読み直すため再照合と同じ結果になる（ADR-012）。

### 一覧・検索

- 一覧の進捗・最終更新・Git 情報は代表の worktree のもの。まとめたプロジェクトには worktree の数を添える。
- 検索は代表の worktree の文書だけを対象にする。結果を開くと代表の worktree を表示する。

### 詳細画面

- `GetProjectDetail` に表示する worktree の名前（空文字は代表）を渡す。応答には worktree の一覧（名前・ブランチ名・代表か・進捗・Git 情報）と、表示した worktree の名前を含める。
- 指定した worktree がなくなっていたら代表を返し、`worktree_fallback: true` を添える。UI は「選んでいた worktree が見つからないので代表を表示しています」と出す。
- 詳細画面の上部に worktree の切り替え（`<名前>（<ブランチ名>）` と進捗、代表には「代表・検索対象」）を置く。worktree が 1 つのプロジェクトでは出さない。切り替えた worktree は、そのプロジェクトを開いている間だけ覚える（再起動では代表に戻る）。
- 代表以外の worktree の文書は閲覧専用にする。`editable=false`、`edit_reason_code` は新しい `worktree_read_only`（表示文言「代表の worktree 以外は閲覧だけです」）。`ToggleTask` は文書の所有関係を検証する段で拒否し、`permission_denied` と同じ理由コードを返す。置換・pending の記録はしない。

### Git 情報（ADR-012）

- Windows ローカルの worktree は、ADR-005 の安全条件を `.bare` と `<親>/.bare/worktrees/<名前>` に当てはめたうえで Git を起動し、ブランチ・最終コミットを取る。条件を満たさなければ欠測（`worktree_unsupported`）。
- WSL の worktree は従来どおり Git を起動せず欠測（`wsl`）。ブランチ名は HEAD ファイルから取るので WSL でも出る。
- 単独のプロジェクトの Git の扱いは変えない。

### セキュリティ制約

- 読むファイルは `.bare/HEAD`・`.bare/worktrees/<名前>/HEAD` と、ADR-012 の安全条件・stamp に使うファイルだけ。どれも親の配下にあり、走査の境界検査を通す。`.bare` の中を列挙・索引しない。
- `gitdir` が指すパスは比較にだけ使い、開かない。
- IPC が受け取る worktree の指定は名前の文字列だけで、DB にあるそのプロジェクトの worktree の名前と完全一致したときだけ使う。パスは受け取らない。

## 受け入れ基準

- [ ] AC01　bare 構成の親の下の worktree が 1 つのプロジェクトにまとまり、一覧に 1 行だけ出る。worktree の数が添えられる。条件を満たさない子ディレクトリは従来どおり単独のプロジェクトになる。
- [x] AC02　代表は「`.bare/HEAD` の既定ブランチの worktree → main → master → 名前の昇順の先頭」の順で決まる。一覧の名前・概要・技術タグ・進捗・最終更新・Git 情報は代表のもの。
- [x] AC03　検索は代表の worktree の文書だけを返す。
- [ ] AC04　詳細画面で worktree を切り替えると、その worktree の文書・目次・進捗が出る。worktree の一覧にブランチ名が出る（WSL を含む）。なくなった worktree を指定すると代表が出て案内が出る。
- [x] AC05　代表以外の worktree の文書はチェックボックスが無効で「代表の worktree 以外は閲覧だけです」が出る。`ToggleTask` を直接呼んでも `permission_denied`（`worktree_read_only`）で拒否され、原本は 1 バイトも変わらない。
- [ ] AC06　Windows ローカルの worktree の Git 情報（ブランチ・最終コミット）が出る。安全条件を満たさない worktree は「worktree は対象外」のまま。WSL は従来どおり欠測。
- [x] AC07　worktree を足す・消すと次の走査で一覧の数と切り替えの選択肢が追従し、消えた worktree の文書は検索・詳細に残らない。
- [x] AC08　v1 の索引を開くと v2 に移行し、次の走査で全プロジェクトが索引し直される。
- [x] AC09　`.bare` の中は列挙されず、`gitdir` が親の外や別の worktree を指していてもそのパスは開かれない。

## テスト設計

| ID | 種別 | 受け入れ項目 | 置き場所 | テスト名の案 | 差し替える対象・入力 | 観測する結果 |
| --- | --- | --- | --- | --- | --- | --- |
| T1 | 単体 | AC01・AC02・AC09 | internal/features/scan | TestGroupWorktrees | memorySession の DirEntry とファイル内容 | bare 構成の worktree がまとまる。`.git` がディレクトリ・`gitdir` が別の場所・HEAD なし・リンクの子は単独のプロジェクト。代表の決定順（既定ブランチ・main・master・名前順）。Windows の大小文字・区切りの違い、WSL の Linux パスと相対パス。`.bare` の ListDir が呼ばれない。`gitdir` が指すパスの ReadFile が呼ばれない |
| T2 | 単体 | AC02 | internal/features/scan | TestWorktreeBranchFromHead | HEAD の内容 | `ref: refs/heads/feat/x` → `feat/x`、detached・空・不正な ref・256 バイト超は null |
| T3 | 結合 | AC01・AC02・AC03・AC07 | internal/features/scan | TestSyncWorktreeGroups | 一時の FS と DB、偽時計 | 全 worktree の文書が索引され、プロジェクトは 1 つ。worktree を消すと次の走査でその文書が消え、足すと増える。代表の変更で付け替わる。列挙失敗の worktree は前回の文書を保持 |
| T4 | 単体 | AC08 | internal/shared/db | TestMigrateV1ToV2 | v1 の DB を作る | user_version が 2 になり、索引の表が空で作り直され、FTS のトリガーが動く。移行の途中で失敗を注入すると v1 のまま残る |
| T5 | 結合 | AC02・AC03 | internal/features/search・project | TestSearchRepresentativeOnly / TestListRepresentative | 一時 DB に複数 worktree の文書 | 検索は代表の文書だけ。一覧の進捗・最終更新・worktree の数が代表から計算される |
| T6 | 単体・セキュリティ | AC06・AC09 | internal/features/scan | TestWorktreeGitSafety | 一時ディレクトリの bare 構成 | ADR-012 の条件（gitdir の往復一致・commondir・リンク・危険な config・config.worktree・alternates）を 1 つずつ崩すと Git 起動 0 回で `worktree_unsupported` |
| T7 | 結合 | AC06 | internal/features/scan | TestWorktreeGitMetadata | 偽の Git 実行器、架空の履歴 | 条件を満たす worktree で worktree のディレクトリを作業ディレクトリにして固定引数で起動し、ブランチ・日時・件名が保存される。stamp（worktree の HEAD・ref・packed-refs・logs/HEAD）が変わらなければ起動 0 回。WSL は起動 0 回で `wsl` |
| T8 | 結合 | AC04・AC05 | internal/presentation | TestProjectDetailWorktrees / TestToggleTaskWorktreeReadOnly | 一時 DB と FS | 指定した worktree の文書が返る。worktree の一覧と代表の印。なくなった名前・別プロジェクトの名前で代表と fallback。代表以外の文書は editable=false・worktree_read_only。ToggleTask は permission_denied で原本・pending が変わらない |
| T9 | 単体 | AC04・AC05 | frontend/src/features/project | worktree.test.ts | 生成 bindings の vi.mock | 切り替えの表示（1 つなら出ない）、選ぶと詳細を取り直す、fallback の案内、閲覧専用の案内とチェックボックスの無効、一覧の worktree の数 |
| M1 | 手動 | AC01・AC04・AC06 | 配布 exe／実機 | — | 実機の bare 構成（Windows と WSL） | 実際の reifu の bare 構成で一覧が 1 行になり、切り替えで中身が変わり、Windows でブランチ・最終コミットが出ることを確かめる |

- 差し替えるもの: RootSession（既存の memorySession・一時ディレクトリ）、Git の実行器とタイマー（ADR-005 の注入口）、時計（既存の偽時計）、移行の失敗（順序付き移行一覧に失敗する移行を渡す）。
- 手動確認（M1）: 実機の WSL と本物の `git worktree` の構成は模擬では確かめきれないため、配布 exe で人が行う。記録先は `docs/acceptance/worktree_groups.md`。

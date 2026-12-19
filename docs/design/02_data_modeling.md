# tenkyu のデータと状態

## 1. 入力と用語

ルートは利用者が走査を許可した絶対ディレクトリ。プロジェクトは、その配下（自身を含む）で直下に .reifu.jsonc を持つディレクトリ。入れ子は最も近いプロジェクトに属する。bare 構成（親の直下に `.bare/`、子の `.git` ファイルが `<親>/.bare/worktrees/<名前>` を指す worktree）では、同じ親の worktree を 1 つのプロジェクトにまとめ、代表の worktree（既定ブランチ → main → master → 名前順の先頭）を一覧・検索に使う。判定・代表・閲覧専用の詳細は docs/specs/003_worktree_groups.md と ADR-012 に従う。`.bare` の中は列挙しない。設定例は次のとおり。

```json
{"version":1,"roots":["D:\\projects","\\\\wsl.localhost\\Ubuntu\\home\\dev\\projects"]}
```

初回は空の roots で起動し、登録先を画面に案内する。不正文法・未知の版・重複または包含関係のあるルートは理由を表示し、修正まで走査・更新しない。設定ファイルをアプリが作る場合は同一ディレクトリで原子的に保存する。新規テキストは UTF-8 BOM なし・LF。

設定画面からの追加・削除は config.jsonc の `roots` の値だけを置き換え、ほかのバイト列（コメントを含む）を保つ。画面が読んだ原本の SHA-256 を revision とし、保存直前に照合して不一致は conflict。同一ディレクトリの一時ファイルから原子的に置き換える（ADR-011）。

`~/.hayate.jsonc` の `roots[].env`・`path`・`distro` を config.jsonc と同じ時点で読む。windows の `~` はユーザーのホームに展開し、wsl は `\\wsl.localhost\<distro>\<path>` に変換して同じパス検査を通す。ファイルがなければルートゼロ、文法エラーは設定エラー、不正なエントリはそのエントリだけ除外して理由を出す。走査対象は両者の和で、config.jsonc の中の重複・包含だけをエラーとし、hayate が関わる重複は config 側を残して 1 つに、包含は外側だけを走査する。変換規則と画面の表示は docs/specs/002_root_settings.md に従う。

## 2. SQLite スキーマ v4

起動時に外部キーと WAL を有効化し、user_version を読み、既知の旧版からトランザクションで移行する。v1 から v2、v2 から v3、v3 から v4 へは索引の表を作り直して空にし、次の走査で全文書を読み直す（ADR-012）。未知の新版はエラーとして開き直しを案内する。DB、WAL、SHM はローカルのユーザー領域に収める。

| テーブル | キー・列と制約 |
| --- | --- |
| roots | id INTEGER PK、path_key TEXT UNIQUE、display_path、environment（windows/wsl2）、scan_state（ready/offline/partial） |
| projects | id TEXT PK、root_id FK、path_key TEXT UNIQUE（まとめたプロジェクトは親のパス）、root_path、name、summary、tech_stack（JSON 配列）、preset TEXT NOT NULL DEFAULT ''、origin_url（nullable、ADR-013 の正規化済み URL）、indexed_at |
| worktrees | id INTEGER PK、project_id FK、name TEXT（単独のプロジェクトは空文字）、path_key TEXT UNIQUE、root_path、head_branch（nullable、HEAD ファイルから）、is_representative INTEGER CHECK(0 または 1)、git_branch・last_commit_at・last_commit_msg（nullable）、git_missing_reason（nullable、ADR-005 の欠測区分）、git_stamp（nullable、ADR-005・ADR-012 の変更検出値）。UNIQUE(project_id, name)、代表はプロジェクトごとに 1 つ（部分一意索引）。phases_total・phases_completed（nullable、フェーズなしは null）、phases_stamp（completed.json の mtime・サイズ） |
| documents | id INTEGER PK、project_id FK、worktree_id FK、relative_path、mtime_ns INTEGER、size INTEGER、revision TEXT（原本 SHA-256）、body TEXT、headings_json。UNIQUE(worktree_id, relative_path) |
| images | id INTEGER PK、worktree_id FK、rel_path（worktree の中の相対パス）。UNIQUE(worktree_id, rel_path)。worktrees の icon_image_id・banner_image_id（nullable）が参照する |
| document_images | document_id FK、image_id FK、ord INTEGER。PK(document_id, ord) |
| tasks | document_id FK、marker_offset INTEGER（原本のバイト位置）、label TEXT、done INTEGER CHECK(0 または 1)。PK(document_id, marker_offset) |
| documents_fts | FTS5 trigram 外部コンテンツ表（content='documents', content_rowid='id'）、rowid = documents.id、検索対象は本文。追加・更新・削除は文書・タスクと同じトランザクションで反映 |
| pending_updates | document_id INTEGER PK/FK。置換前に確定し、再解析・索引更新と同じトランザクションで削除する。起動時・手動再スキャン時に残っている文書は強制再照合 |

documents の INSERT/UPDATE/DELETE トリガーで FTS を同期する。更新・削除では旧 rowid と旧 body を FTS の delete コマンドに渡し、更新時だけ新本文を登録する。親の連鎖削除にも適用する。移行関数には順序付き移行一覧を渡し、本番の v1 を変更せずテストで失敗を注入する。FK の検索列に索引を付ける。Windows のパスキーは大小文字を区別しない。WSL UNC はサーバー名とディストリビューション名まで大小文字を畳み、それ以降の各要素は大小文字を保存して比較する。プロジェクト ID は環境込み正規化パスの SHA-256 の先頭32桁（hex）。衝突時は別のパスを上書きせずエラー。時刻は IPC では UTC の RFC 3339。見出しは順序・レベル・表示名・本文行を保持する。

## 3. 抽出・表示・入力検証

- 名前は reifu の project.name、未指定ならディレクトリ名。概要は BASE.md、次に README.md の最初の段落。技術タグは workflow.stack と既知のマニフェスト名から抽出する。欠測は空文字・空配列、Git 欠測は null。個別 JSONC が壊れても他プロジェクトを処理する。
- 一覧の最終更新は所属する索引済み文書の最大 mtime_ns（文書なしは null）。技術タグは重複を除き名前順。Git は ADR-005 のローカル読み出しに限り、WSL は null。ローカルの `.git` ファイルは、ADR-012 の条件を満たす bare 構成の worktree だけ Git を起動し、それ以外は参照先を開かず「worktree は対象外」、不在は「未初期化」と一覧に表示する。Go は欠測理由をコード（worktree_unsupported、uninitialized、wsl、unavailable）で返し、TS が表示文言へ変換する。detached HEAD は欠測理由を付けず、ブランチだけ null とし、日時と件名を保持する。ローカルでは初回と ADR-005 の git_stamp 変化時だけ Git を起動する。GitTimeout は起動ごとに2秒、テストで実行器・タイマーを注入する。
- MaxDocumentBytes = 1 MiB（原本バイト）、MaxDocumentsPerProject = 1000。許可された相対パスの昇順でサイズ内の先頭1000件を採用し、境界値は含む。読み取りも上限+1バイトで打ち切る。超過は partial とし件数・理由を通知する。今回上限から外れた既存文書は索引から除き、読み取り失敗で可否不明な範囲は保持する。
- プロジェクトの進捗は `prompts/phases/` の `*.md`（README.md を除く）を総数、completed.json で completed のものを完了数とするフェーズの数で出し、フェーズがなければタスクの数で出す。表示には「フェーズ」「タスク」のどちらかを添え、状態の active/idle もその数で決める（docs/specs/004）。プリセットは `.reifu.jsonc` の `project.preset`、origin は ADR-013 に従う。画像（文書の中・アイコン・バナー）は docs/specs/005 と ADR-014 に従い、MaxImageBytes = 5 MiB。一覧・詳細の IPC は再検査を通った origin だけを `origin_url` と表示用の `origin_label`（`host/path`）で返し、通らない値は出さない。
- goldmark のタスクリスト項目のみを数え、コード例は除く。完了数 / 総数を表示し、百分率は整数に丸める。総数ゼロは「タスクなし」。接続中で未完了ありは active、その他は idle、ルート切断中は offline を優先する。
- IPC に渡す文書・タスク識別子の組は DB で所有関係を検証する。書き込み要求は文書 ID、表示時の revision、marker_offset、希望する done 値。クライアント由来のパス・編集後本文は受け付けない。
- 検索は前後空白除去後の2〜128 Unicode コードポイントのリテラル部分一致（大文字小文字を区別）。範囲外は入力エラー。3文字以上は case_sensitive trigram の引用済みフレーズ、2文字はパラメータ化した instr(body, ?) を使う。抜粋はプレーンテキスト。対象は代表の worktree の文書だけ。各文書の最初の一致を本文行と結び、プロジェクト名・相対パス・ID 順で先頭50文書を返す。

## 4. 状態遷移と整合性

| 契機 | 処理と結果 |
| --- | --- |
| 起動・手動再スキャン | 起動時と新しい手動走査の開始時に設定を再読込し、有効なスナップショットで解除分を処理する。不正なら索引を保持し走査・編集を停止する。同時に1走査。実行中の再要求は既存の走査に合流。変更時刻またはサイズの違う文書だけ再解析し、正常に列挙できた範囲だけ削除を確定。Git の安全条件と stamp を毎回照合し、未変更なら起動0回で前回値を使う。再取得した値と stamp は同じ索引トランザクションで確定 |
| 未接続・部分失敗 | ルート全体の到達不能は offline。途中の列挙・読み取り失敗は partial として警告。影響範囲の前回データを保持し、次の成功時に更新 |
| 設定からのルート解除 | 合成後のルートから消えたルートが対象。hayate の設定エラーで走査を止めたときは解除しない。有効な設定を確認後、対応する索引を閲覧・検索対象から除き削除する。元ファイルは保持 |
| チェック操作 | アプリ内の走査・更新を対象文書単位で直列化。現在の境界、原本ハッシュ、AST 上の位置・記号を検証。対象の1バイトだけ変更し原子的に置換後、再解析・DB 確定して結果を返す |
| 競合・障害 | 不一致は conflict として再読み込み。希望値と現状が同じでも古い revision は常に conflict、原本・DB は変更しない。現在の revision と記号を検証済みで希望値と一致する場合は書き込みなしで成功。置換後に索引更新が失敗したら「保存済み・再同期が必要」を返し、mtime/size を信用せず当該文書を再照合する。異常終了をまたぐ未確定更新は置換前に DB に記録し、次回起動で再照合する。WSL の置換を要求した後に確定応答を受け取れなければ、結果不明の `io_error` を返し、pending_updates と前回の索引を保持する（ADR-007）。停止後に届いた応答は破棄する。次の起動・手動走査で mtime/size にかかわらず原本を読み直し、文書・進捗・FTS の再索引と pending 解除を一括確定する。直前の置換子が同じ実行中に未回収の場合や原本を読めない場合は、当該文書の再照合確定を見送り pending を保持する。文書の排他を取得した直後に pending の有無を検査し、残っていれば ToggleTask を conflict（update_pending_reconcile）で拒否する。この拒否では置換を起動せず原本と DB を保持する |

RootScanTimeout は各ルートの列挙開始から30秒（Git・読込を含む）。親 context はウィンドウ終了で cancel し、ルート期限は子 context に限定する。到達確認前の期限切れは offline、途中は partial。完了していない範囲を削除せず次のルートへ進む。UNC の同期 I/O はADR-006 の専用子プロセスに隔離する。Job 停止から WorkerReapTimeout（3秒）で回収待ちを打ち切る。未回収の子の PID・開始時刻・停止理由・経過時間を記録して Job ハンドルを閉じ、ルート期限なら上記の状態で次へ進み、終了時は再度待たずに親を終了する。遅れて返った結果をコミットしない。

AC02・M-EXIT の「停止後3秒」の起点は Job の停止開始である。通常終了では先に stdin を閉じて最大3秒待つため、強制停止後の回収待ちと合わせて最大6秒となる。取消時は直ちに Job の停止に移る。

## 5. エラーと終了

WSL 文書の編集能力は文書単位の `editable` と nullable な `edit_reason_code` で返す。編集可なら理由は `null`、編集不可なら以下から1件を返す。09a-2 の判定導入前は `capability_unchecked` で拒否する。導入後は境界検査、読み取り専用の属性取得、必須属性の有無、許可リストとの完全一致の順で判定し、最初に失敗した理由を返す。詳細と ToggleTask は同じ判定を使い、更新時は改めて判定する。能力による拒否は IPC の `permission_denied` に同じ `edit_reason_code` を添える。

| 理由コード | 条件 | UI の表示文言 |
| --- | --- | --- |
| `capability_unchecked` | 09a-2 の能力判定の導入前 | WSL の編集能力をまだ確認していません |
| `boundary_check_failed` | 対象が許可境界内にあると確認できない | 文書が許可範囲内にあることを確認できません |
| `attributes_unavailable` | 共有・ボリュームの属性照会が失敗した | WSL の共有またはボリュームの属性を取得できません |
| `attributes_missing` | 属性照会は成功したが、構成の識別に必要な属性が欠けている | WSL の構成を識別するための属性が不足しています |
| `configuration_not_allowlisted` | 属性は揃っているが構成が許可リストにない（初期の空リストを含む） | この WSL 構成では安全な保存を確認できていません |
| `worktree_read_only` | 代表以外の worktree の文書（ローカル・WSL とも。能力判定より先に返す） | 代表の worktree 以外は閲覧だけです |

IPC の invalid_input、not_found、offline、conflict、permission_denied、io_error、saved_pending_index を UI がメッセージに変換する。置換成功を確認できた後の索引失敗は `saved_pending_index` とし、保存済みと再同期の必要を伝える。WSL の置換結果が不明な場合は `io_error` に理由コード `replace_outcome_unknown` を付ける。UI は「保存結果を確認できませんでした。再同期してください」と案内し、文書詳細は pending_updates の有無を update_pending で返す。その文書の再照合と DB 確定が完了し、再取得した詳細で update_pending が false になるまでチェック操作を無効にし、結果不明の案内と直前の確定表示を維持する。別範囲の走査成功や当該文書の部分失敗で解除しない。update_pending_reconcile では再同期を案内する。部分失敗は対象名と原因区分を示す。ログに本文・クエリ・認証情報を記録しない。終了コード 0 は正常終了、1 は初期化不能などの致命的障害。検索ミスや切断はウィンドウ内で処理する。

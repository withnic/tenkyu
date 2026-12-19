# tenkyu 初回 MVP 受け入れチェックリスト

各項目は実測・テストまたは実機確認の結果に基づいてチェックする。測定条件は docs/design/01_project_overview.md §4 に従う。

- [x] AC01　固定した Go・Wails v3・pnpm 依存をキャッシュから復元し、生成 bindings と埋め込みアセットを使う CGO 無効の単一 exe をビルドできる。依存方向検査が Core と Presentation の違反を検出する。
- [ ] AC02　Windows 11 で2ペイン画面が開き、アプリの TCP/UDP 待受はゼロ。閉じると走査を取り消して子を停止し、親が終了する。UNC 子が Job 停止開始後3秒で回収できなければ未回収を記録し、Job ハンドルを閉じて終了を続ける。
- [x] AC03　空設定で登録方法が分かる。Windows・WSL2 ルートの設定を読める。不正な設定では読み書きを開始しない。
- [x] AC04　登録ルート自身と入れ子の reifu プロジェクトを重複なく認識する。README だけのディレクトリや除外ディレクトリをプロジェクトとして数えない。
- [x] AC05　許可した文書だけを収集する。直下の CORE.md と docs 直下・深い階層の Markdown が検索対象になる。
- [x] AC06　SQLite の初期化・再起動・移行失敗時のロールバックを確認する。DB・WAL は Windows のローカル領域にある。
- [x] AC07　起動時と手動操作時に差分同期し、変更なしの文書は再解析しない。正常走査で削除された文書・タスク・FTS 行が消える。
- [x] AC08　未接続・走査途中の失敗では前回の索引を保持し、他のルートを検索できる。復帰後の再走査で差分が反映される。
- [x] AC09　一覧の環境・概要・最終更新・技術タグ・Git 情報・進捗が原本と一致する。WSL の Git 情報は常に欠測として表示する。ローカルの gitfile 形式は「worktree は対象外」と表示する。detached HEAD ではブランチだけ null になり、日時・件名が履歴に一致する。Git 未初期化、タスクゼロ、コード例中のチェック記号を区別する。
- [ ] AC10　ツリー、テーブル・カード切替、文書本文と目次を操作できる。Ctrl+K と検索バーの双方から「進捗」で「開発進捗表」を探し、抜粋から表示される一致箇所へ移動できる。一致行が非表示の場合は文書選択とスクロール位置を維持する。
- [ ] AC11　3文字以上の日本語・引用符・検索演算子もリテラルとして扱う。入力長・件数制限が効く。文書の HTML・外部画像・Git 件名でスクリプト実行や外部通信・外部遷移・新規ウィンドウが起きない。
- [ ] AC12　Windows・WSL2 の模擬データと書き込み対応実機でタスクを更新し、対象の1バイト以外（LF/CRLF を含む）が一致する。更新後の一覧・詳細・再起動時の進捗が一致する。WSL2 実機は ADR-004 に従い、置換保証が成立しない環境では編集無効の理由、IPC の拒否、原本不変と閲覧・検索の継続を確認する。
- [ ] AC13　外部編集・並行更新・古い要求の再送は変更を失わせない。置換失敗時は原本を保持し、置換成功後の DB 失敗は表示と再同期で回復する。WSL の置換結果が不明なときは結果不明を表示し、再同期で原本を照合する。再照合が確定するまで追加更新を拒否し、結果不明の表示を維持する。
- [x] AC14　境界外パス、リンク・ジャンクション、一般 UNC、不正な ID で原本にアクセスできない。テストは一時領域の架空データで完結する。
- [ ] AC15　Windows ローカルで初回描画500ms、一覧・2文字検索・3文字以上検索各100ms、Git の変更判定・必要時の再取得を含む50プロジェクト差分走査1.5秒の各上限を満たす。WSL2 の同条件の値と実機環境を別途記録する。

## テスト設計

各 ID は下記の全ケースを含む。Go は記載パッケージの `*_test.go`、frontend は機能と同じ場所の Vitest を使う。手動 ID は配布候補ごとに記録する。

| ID | 種別 | 受け入れ項目 | 置き場所 | 差し替える対象・入力 | 観測する結果 |
| --- | --- | --- | --- | --- | --- |
| T-BUILD-01 | 結合 | AC01 | cmd/tenkyu・frontend | 一時ビルド先 | 最小ビルドから生成アセットを読み、正常終了を確認する。 |
| T-GATE-01 | 単体 | AC01 | internal/archtest・frontend | 許可・禁止 fixture | 許可・禁止 import と対象ゼロを小さな入力で判定する。 |
| T-GATE-02 | セキュリティ | AC01 | internal/archtest・frontend | 違反 fixture | Core の OS API・標準出力、Presentation の SQL・プロセス呼び出しを含むダミー入力が依存検査で落ちる。 |
| T-GATE-03 | 結合 | AC01 | Taskfile.yml | 固定キャッシュ・依存違反と古い bindings の fixture | 違反 fixture は archtest・depcruise の該当工程だけに渡し、各終了値が非ゼロになることを確認する。古い bindings（内容不一致・生成ファイルの欠落・余分なファイル）の fixture を一致検査工程へ渡し、各ケースで非ゼロ、差分パスの報告、比較元のファイル構成と内容が実行前後で一致することを確認する。`hooks.verify_command` と `workflow.verify_steps` を照合し、機密スキャンを通過した後の `task verify` が1回だけ動くことを、完了時の `reifu hook verify --force` の出力で確認する。Go テスト、archtest、depcruise、bindings 一致検査、TS 型検査、Vitest、ビルドの各結果を照合する。`workflow.gate_steps` が空であることも確認する。Go テストからゲートを起動しない。 |
| T-CFG-01 | 単体 | AC03・AC14 | internal/features/scan | 設定文字列 | 未知版、壊れた設定、重複・包含、WSL 内の大小文字を確認する。 |
| T-CFG-02 | 結合 | AC03 | internal/features/scan | 設定先 | 一時領域を設定保存先に差し替え、初回起動・登録後の再読込を通す。 |
| T-CFG-03 | セキュリティ | AC14 | internal/shared | 一時 FS | 一般 UNC、デバイス名、親参照、代替ストリーム、リンク・ジャンクションによる境界外アクセスを拒否する。 |
| T-DB-01 | 単体 | AC06 | internal/shared | 版番号 | 版番号と未知の新版の扱いを検証する。 |
| T-DB-02 | 結合 | AC06・AC07 | internal/shared | 一時 DB・移行一覧 | 一時 DB で初回作成、再オープン、FTS 更新・削除、移行失敗時の巻き戻しを確認する。 v1 データを確定後、テスト専用 v2 移行で DDL と行変更の直後にエラーを返し、再オープンして user_version=1、スキーマ・行・MATCH 結果が元通りと確認する。 |
| T-DB-03 | セキュリティ | AC06・AC14 | internal/shared | 保存先 | 無効な外部キー・タスク状態を拒否し、登録ルートや一般 UNC に DB を生成しない。 |
| T-DISC-01 | 単体 | AC04・AC05 | internal/features/scan | パス集合 | 入れ子、README 単独、docs 直下・深い階層を分類する。 |
| T-DISC-02 | 結合 | AC04・AC08 | internal/features/scan | 列挙 FS | Windows と模擬 WSL2 のフィクスチャを列挙し、未接続や部分失敗を注入する。 |
| T-DISC-03 | セキュリティ | AC05・AC14 | internal/features/scan | open 記録 FS | 除外枝・機密領域・リンク先でファイルを開かなかったことを観測する。 |
| T-DISC-04 | 単体 | AC05・AC08 | internal/features/scan | サイズ・列挙 FS | 1 MiB と +1 バイト、1000件と1001件を比較し、上限内のみパス順で索引候補、超過は partial と警告になる。 |
| T-EXT-01 | 単体 | AC09・AC12 | internal/features/scan | 原本バイト | 日本語、CRLF/LF、重複ラベル、コード例、空チェックリストを検証する。 |
| T-EXT-02 | 結合 | AC09 | internal/features/scan | Git 実行器 | 一時プロジェクトの文書と架空の Git 履歴を使い、Git 不在・未初期化時にも結果を返す。detached HEAD ではブランチだけ null になり、日時・件名が履歴に一致する。 |
| T-EXT-03 | セキュリティ | AC09・AC14 | internal/features/scan | 環境・タイマー | 特殊文字を含むパスや Git 件名をデータとして扱い、シェル・外部通信を使わない。 実行器で引数・環境を照合し、危険な設定と WSL の起動回数はゼロ、期限切れは null とする。gitfile で参照先 open・Git 起動は0回。作業ディレクトリの偽 git.exe は起動せず、固定先がない場合も欠測になる。 |
| T-SYNC-01 | 単体 | AC07・AC08 | internal/features/scan | 時計 | 差分判定・削除可能範囲を表形式で検証する。 |
| T-SYNC-02a | 結合 | AC07・AC08 | internal/features/scan | FS・偽時計・解析回数 | 初回→変更なし→変更・削除を通し、再解析回数と文書行・タスク行・FTS の MATCH 結果を確認する。1000件の既存索引にパス順先頭の1件を加え、押し出された文書・タスク・FTS ヒットが消えることを確認する。別ケースで既存文書が1 MiBを超えた場合も同じ3点を照合し、比較対象の読取失敗文書では3点とも保持されることを確認する。 |
| T-SYNC-02b | 結合 | AC07・AC08 | internal/features/scan | FS・偽時計・解析回数・Git 実行器 | 初回→変更なし→変更・削除→切断→復帰を通し、再解析回数と各テーブルを確認する。Git に変化がなければ Git 起動は0回、1件の ref 更新ではそのプロジェクトだけ再取得する。Git 取得中に ref が変わった場合と取得が一時失敗した場合を別々に注入し、いずれも保存済み stamp が未確定（null）に戻り、次の走査でもう一度取得して値と stamp を確定することを確認する。04a の到達通知・ディレクトリ end と偽時計を使い、到達前の期限切れは offline で全件保持、列挙途中は partial で end 済み範囲の消失分だけ削除とする。文書行・タスク行・FTS の MATCH 結果を検査し、未完了範囲の既存項目と次ルートの同期成功を確認する。 |
| T-SYNC-03 | セキュリティ | AC03・AC08・AC14 | internal/features/scan | 設定・FS エラー | 部分失敗や壊れた設定で影響範囲の既存索引が消えないことを確認する。有効設定からルートを解除し、そのルートだけが一覧・検索から消え、元ファイルと他ルートの索引が残ることを確認する。 |
| T-SYNC-04 | 単体 | AC02・AC08 | internal/shared/uncworker・cmd/tenkyu | 偽時計・偽の子実行器。起動・Job 登録・停止・終了通知・ハンドル解放を担う実行器を interface で注入する。テストは同じプロトコルをインメモリのパイプで駆動し、テスト exe を再起動しない。 | ブロックする FS で偽時計をルート期限まで進め、子の取消・回収、部分データ保持と次ルートの成功を確認する。親 context の cancel は全走査を終了する。Wait 後に遅延応答が反映されない。停止後も終了しない子を注入し、停止から3秒で未回収記録・Job close・次ルート成功（親取消なら終了）、以後の応答破棄を確認する。 |
| T-SYNC-05 | セキュリティ | AC02・AC14 | internal/shared/uncworker | 通信パイプ・一時 FS・Job 登録に失敗する実行器 | 未知の操作、2 MiB 超の行、応答 id 不一致、途中 EOF、init 前の要求を拒否する。Job 登録失敗では init 送信・FS 操作が0件で、子を直接停止し、起動時のプロセス・パイプ・Job ハンドルを回収する。 |
| T-SYNC-06 | 単体・結合・セキュリティ | AC14 | internal/shared/uncworker | 一時 FS | 子が正常な対象を開き、親参照・除外枝・リンク・ジャンクション・init 後のルートまたは途中要素の差し替えを拒否する。 |
| T-PROJ-01 | 単体 | AC09 | internal/features/project | 集計入力 | 進捗率・ゼロ件・offline 優先・Git 欠測を確認する。Go が worktree_unsupported と uninitialized の理由コードを区別して返すことを検証する。 |
| T-PROJ-02 | 結合 | AC07・AC09・AC10 | internal/presentation | 一時 DB・時計・編集能力判定 | 一時 DB から一覧・目次・本文・revision を取得し、再スキャン後の更新と起動時走査との合流を確認する。 既知の原本 mtime と stack・マニフェストを与え、一覧の最終更新と技術タグの完全一致を照合する。編集可・不可の判定をそれぞれ注入し、詳細に返る編集可否・理由コードが注入値と一致することを確認する。能力未確認の WSL 判定を注入するケースでは、詳細が `editable: false` と `capability_unchecked` を返すことを確認する。 |
| T-PROJ-03 | セキュリティ | AC14 | internal/presentation | ID | 未知 ID、無効入力、登録解除済みプロジェクトをサービス境界で検証する。 |
| T-PROJ-04 | 単体 | AC02 | cmd/tenkyu | 走査・子実行器・偽時計 | ウィンドウ終了ハンドラを呼び、走査 context の Done、Git・FS 子の停止と Wait、終了後の書き込みゼロを確認する。FS 子の未回収時にも停止後3秒で終了処理を抜ける。 |
| T-SEARCH-01 | 単体 | AC11 | internal/features/search | 入力文字列 | Unicode 文字数、引用符、大小文字、無効長、最初の一致行を確認する。 |
| T-SEARCH-02 | 結合 | AC05・AC08・AC10 | internal/features/search | 一時 DB | 「開発進捗表」を「進捗」「進捗表」で検索し、更新・削除・offline の索引を確認する。 |
| T-SEARCH-03 | セキュリティ | AC11 | internal/features/search | ログ収集先 | SQL や FTS の演算子を含む入力がリテラルとして処理され、検索本文をログに残さない。 |
| T-SEARCH-04 | 結合 | AC11 | internal/features/search | 件数 fixture | 2文字・3文字以上それぞれ一致文書49/50/51件で、検索結果一覧が49/50/50件かつ規定順の先頭と一致する。 |
| T-WRITE-01 | 結合 | AC12・AC13 | internal/shared/safereplace | 置換 API・FS エラー | Windows の LF/CRLF 文書で対象1バイトだけが変わる。置換失敗時は原本・権限を保持し一時ファイルを回収する。 |
| T-WRITE-02 | 単体・セキュリティ | AC12・AC13・AC14 | internal/shared/safereplace | リンク数・共有・ACL | 境界・親の差し替え、競合書き手、複数リンクを拒否し、内容・権限を維持する。 |
| T-WRITE-03 | 単体・結合・セキュリティ | AC12・AC13・AC14 | internal/shared/uncworker | 模擬 WSL・属性照会 | 属性取得失敗・属性欠落・許可リスト外・境界検査不成立のそれぞれで設計 02 §5 の理由コードと書込回数ゼロを確認する。テスト用許可リストで LF/CRLF の1バイト更新と失敗時の原本・権限保持を照合する。 |
| T-TASK-01 | 単体 | AC13 | internal/features/task | revision・記号 | 再送、古い revision、同名項目の異なる位置を区別する。 保存成功後に同じ要求を再送し conflict と書き込み回数不変を確認する。 |
| T-TASK-02 | 結合 | AC12・AC13 | internal/features/task | DB・置換失敗点・偽の UNC 子実行器・偽時計 | 保存前後に障害を注入し、CRLF/LF の1バイト差、保存後 DB 障害・再起動・強制再照合を確認する。偽の UNC 子実行器で置換応答を止め、偽時計で期限を過ぎさせる。置換済みと未置換の両ケースで `io_error`（`replace_outcome_unknown`）、pending_updates の保持と索引不変を確認する。停止後に届く成功応答を破棄し、次の走査で mtime/size が同じでも原本から再索引して pending を解除することを確認する。子を未回収にしたケースでは、その間の走査で当該文書の索引と pending を保持し、回収後に原本を再照合する。未回収時と再照合失敗時に更新を再送し、conflict（update_pending_reconcile）、置換起動ゼロ、原本・DB 不変を照合する。確定後は詳細の update_pending が false となり、最新 revision で更新できる。 |
| T-TASK-03 | セキュリティ | AC13・AC14 | internal/features/task | FS・競合書き手 | 競合する書き手、パス差し替え、複数ハードリンク、別文書の ID と位置の組を拒否し、元の内容・アクセス権を守る。同じ能力判定を詳細と ToggleTask に注入し、編集可・不可の両ケースで可否と理由コードが一致することを照合する。 |
| T-TASK-04 | セキュリティ | AC12・AC13・AC14 | internal/presentation | WSL 能力判定・書込記録・DB | 能力不成立の WSL 文書で IPC のサービス入口 `ProjectService.ToggleTask` を直接呼び、`permission_denied` と理由コード、書込回数ゼロ、原本・DB（pending_updates を含む）の変更ゼロを照合する。 |
| T-VIEW-01 | 単体 | AC03・AC09・AC10 | frontend/src/features/project | 表示モデル | 空状態・進捗・見出しから本文位置への対応をテストする。テーブルとカードの両方で Git 欠測区分ごとの文言を検証し、detached HEAD はブランチのみ欠測で日時・件名を表示する。 |
| T-VIEW-02 | 結合 | AC02・AC10 | frontend/src/features/project | bindings | 型付きの模擬データで環境→プロジェクト→文書→目次の操作と一覧切替を確認する。 |
| T-VIEW-03 | セキュリティ | AC11 | frontend/src/features/project | 外部資源・DOM イベント | 生 HTML、外部画像、外部リンク、Git 件名を使い、実行・外部読み込み・ナビゲーションを防ぐ。 |
| T-VIEW-04 | 単体・セキュリティ | AC11 | cmd/tenkyu | URL 判定・偽の WebView2 イベント | 本番のホストハンドラに URL 判定関数を差し込み、偽イベントで初期アプリ URL は許可、外部 URL への遷移は取消、新規ウィンドウは宛先に関係なく処理済みとなることを確認する。 |
| T-UI-01 | 単体 | AC08・AC13 | frontend/src/features | 遅延 Promise | 検索結果の到着順逆転、二重クリック、競合・offline の表示を検証する。読取専用理由とチェック無効化、同じコードを含む直接応答 permission_denied で設計 02 §5 の同じ文言が表示されること、saved_pending_index の保存済み表示と再同期案内を検証する。 `io_error`（`replace_outcome_unknown`）では保存結果不明と再同期を案内し、別範囲の走査成功や対象文書の部分失敗では案内・操作無効・確定表示を維持し、対象文書の再照合後の詳細で update_pending が false になったときに解除することを検証する。 |
| T-UI-02 | 結合 | AC07・AC10・AC12・AC13 | frontend/src/features | bindings | jsdom で Ctrl+K の keydown と検索バー入力を個別に操作し、どちらも「進捗」で同じ結果を選んで同じ文書・一致行へ移動できることを確認する。検索→該当行→チェック→集計更新と、外部編集後の再読込を生成 bindings の契約で通す。非表示の HTML 行だけに一致する結果で文書選択・スクロール位置が変わらないことも確認する。 |
| T-UI-03 | セキュリティ | AC11・AC14 | frontend/src/features | bindings 呼出記録 | 抜粋をテキスト表示し、古い結果や選択変更で別文書へ更新要求が送られないことを確認する。 |
| T-ACCEPT-01 | 単体 | AC15 | tools/acceptance | 固定 seed・測定列 | 測定データの件数・変更文書数・中央値を確認するテストを作る。 |
| T-ACCEPT-02 | 結合 | AC01 | Taskfile.yml | 空の出力先 | 空の出力先へ固定キャッシュから配布ビルドし、生成 bindings、埋め込みアセット、CGO 無効の exe を確認する。 |
| M-E2E | 手動 | AC02・AC10・AC11・AC12・AC13 | 配布 exe／実機 | 架空ルート | 配布 exe の操作と外部編集・外部資源の遮断 |
| M-WSL | 手動 | AC12・AC14 | 09a-2 手動テスト・配布 exe／実機 | 架空ルート | Ubuntu の置換能力と権限・リンク境界 |
| M-NET | 手動 | AC02 | 配布 exe／実機 | 架空ルート | プロセスツリーの TCP/UDP エンドポイント |
| M-EXIT | 手動 | AC02 | 配布 exe／実機 | 架空ルート | 走査中の終了と子の回収 |
| M-PAINT | 手動 | AC15 | 配布 exe／実機 | 架空ルート | プロセス開始から一覧の表示まで |
| M-IPC | 手動 | AC15 | 配布 exe／実機 | 架空ルート | 一覧・2文字・3文字検索の IPC |
| M-SCAN | 手動 | AC15 | 配布 exe／実機 | 架空ルート | 1文書変更後、Git 履歴不変・更新の各条件で索引確定まで |

## 実機確認

Phase 12 で用意する `go run ./tools/acceptance generate --root <空の検収用ルート> --seed 1` を NTFS と Ubuntu のディストリビューション内の一時領域に対して実行する。NTFS 用は Windows で、Ubuntu 用は Ubuntu 内で同じ generate を Linux パス指定で実行し、その環境の Git で各1コミットを作る。既存データのある出力先は拒否する。各環境で同一内容・固定時刻の50プロジェクト×10文書（各約4 KiB、検索語「進捗」「進捗表」と既知のタスクを含む）、各1コミットを作る。専用ユーザーのアプリ設定に対象ルートだけを登録し、索引構築と走査終了を確認する。

記録先は `docs/acceptance/initial_mvp.md`。検収者は各 ID に配布 exe のハッシュ、Windows・Ubuntu・WebView2 の版、CPU・ストレージ、環境、手順、期待値・実測値、合否または未確認の理由を書く。性能は両環境で条件ごとに5回、同じ列構成（環境、ID、操作、回、経過 ms）で記録し、`go run ./tools/acceptance median --input <測定CSV>` で条件別にソートした第3値を併記する。M-SCAN の各回の1文書変更は `go run ./tools/acceptance mutate --root <ルート> --round <回>`（条件B は `--commit`）で行う。T-ACCEPT-02 は `task test:dist` で回す。閾値は Windows の中央値に適用する。WSL は稼働状態をそろえ別表にする。

| ID | 実機を使う理由 | 操作・測定点 | 記録する値と合格条件 |
| --- | --- | --- | --- |
| M-E2E | 配布 WebView2 の bindings・描画・キーボード入力を通すため | Windows 上で配布 exe を起動し、Windows ローカルと WSL2 の両ルートでツリー→テーブル・カード→Ctrl+K と検索バー→表示される一致行を確認する。Windows ローカル文書ではチェック更新と再起動を確認し、別エディタで変更後に古い画面から更新する。WSL2 文書は配布 exe で読取専用表示・拒否を M-WSL に従って確認する。HTML・外部画像・リンクを含む fixture も表示し リンクの通常クリックと新規ウィンドウを要求する操作を試し、WebView2 のネットワーク記録・画面遷移・ウィンドウ数を確認する | 選択文書・行、編集前後のバイト差と再起動後の集計、競合時の原本不変、スクリプト実行・外部要求・外部遷移・新規ウィンドウがすべてゼロ。WSL2 は M-WSL の配布版での拒否結果を記録 |
| M-WSL | 共有プロバイダーによる置換・権限保持は模擬 FS では判定できない | 検収者が隔離フィクスチャで Ubuntu 側の一時文書の stat（所有者・mode・リンク数）と getfacl、原本コピーを採取する。候補構成の契約を確認し、Windows から 09a-2 の `go test -tags wslmanual ./internal/shared/uncworker -run '^TestManualReplace$' -count=1 -args -root '<隔離した WSL UNC ルート>' -prepare` でルート直下に `tenkyu-mwsl-fixture` を作り（既存なら拒否）、Ubuntu 側で stat・getfacl・コピーを採取してから、`-prepare` を外して同じコマンドを実行する。テストは指定ルートの専用 fixture に限り候補の属性組をテスト用リストへ注入する。通常ファイル、ハードリンク、競合書き手、権限不足の各条件でチェック置換を試し、各回で stat・ACL・バイト列を再比較する。候補構成で置換成功を確認するのはこのタグ付き隔離テストとする。配布版では同じルートを開き、属性取得と境界検査が成功する構成では初期の空リストにより `configuration_not_allowlisted` で読取専用になることを確認する | 環境・API 契約と成否、正常時の1バイト差と権限保持、拒否時の変更ゼロ。配布版では設計 02 §5 の理由コード、詳細の表示文言、直接 IPC の `permission_denied` に同じコードが付くこと、閲覧・検索成功を記録する。未実施は未確認 |
| M-NET | WebView2 を含む配布プロセスの実ソケットを確認するため | 起動から操作・走査・終了まで TCP/IP の ETW イベントを採取し、起動・操作・走査の各時点でも親子 PID ごとに Get-NetTCPConnection -State Listen -OwningProcess と Get-NetUDPEndpoint -OwningProcess を照合する | プロセス生成イベントで特定した PID・生成時刻、各時点の TCP Listen 件数・UDP バインド件数、短命な待受も含め各0。採取失敗は未確認 |
| M-EXIT | ウィンドウ終了イベントと OS の子プロセス寿命を確認するため | WSL 走査中にウィンドウを閉じる。プロセストレースで exe と生成された Git・FS・WebView2 の子孫を開始時刻付きで追う | 閉じた時刻、走査取消、親・子の終了時刻、通常時は終了後の残存 PID 数0。停止が遅延した場合は、Job 停止開始から3秒で待ちを打ち切った記録（PID・開始時刻・停止理由・経過時間）と Job close、親終了をトレースと照合し、観測終了時の残存数・後で確認できた終了時刻も記す。未回収の例外は記録に一致する UNC 子だけに適用し、他の残存は不合格 |
| M-PAINT | WebView2 と OS 合成器の初回表示を含めるため | 索引を保持して exe を完全終了。Windows Performance Recorder でプロセス開始・描画・アプリ計測イベントを同じ QPC 時間軸で採る。キャッシュ済み一覧の DOM 反映時に印を出し、対応する WebView の最初の表示フレームを画面トレースで同定する | exe の Process Start から当該フレーム提示までの ms、Windows 中央値 ≤500。フレームを識別できない回は理由を記録して再測定 |
| M-IPC | 配布 bindings と実ストレージの往復時間を含めるため | 索引構築後に一覧、「進捗」、「進捗表」を個別に実行。フロントで生成 bindings を呼ぶ直前と Promise 解決直後の performance.now() の差を採る | 各操作の結果件数と ms、Windows の各中央値 ≤100 |
| M-SCAN | NTFS・WSL の列挙とコミットに要する時間が異なるため | 各回、走査停止中に同じ1文書のサイズを変える。条件Aは Git 履歴を維持し、条件Bはその1プロジェクトだけに環境側で1コミット追加する。各条件を5回ずつ測る。手動走査開始時と最終索引トランザクション確定後に Go の単調時計で計時し、次回前に基準データ・索引を復元する | 両条件で再解析1件、確定後に変更を検索できること。走査中の Git 起動は A で0回、Windows の B では変更プロジェクトだけで、一覧の件名・日時が新コミットと一致する。WSL は両条件で起動0回・Git 欠測。経過 ms を条件別に記録し、Windows は各中央値 ≤1500 |

検収用の計測点は時間・件数・イベント名だけを出す。処理の開始・表示・確定を区別できる計測点と採取方法を、Phase 06b（M-SCAN）、10b（M-PAINT）、11（M-IPC）から 12 に引き継ぐ。

## 対象フェーズと実行順

`prompts/phases/` の全20件を対象とする。`reifu run --dry-run --allow-dirty` の順序は次のとおり。

1. `01_foundation` → `01_foundation_gate` → `02_root_config` → `03_sqlite_schema`
2. `04_boundary_worker` → `04_boundary_worker_paths` → `04_discovery` → `05_extraction` → `06_incremental_sync` → `06_incremental_sync_runtime`
3. `07_project_services` → `08_search` → `09_task_updates` → `09_task_updates_capability` → `09_task_updates_service` → `09_task_updates_service_recovery`
4. `10_host_navigation` → `10_viewer` → `11_interactions` → `12_acceptance`

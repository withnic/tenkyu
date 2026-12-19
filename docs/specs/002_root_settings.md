# 002 ルートの画面設定と hayate 設定の取り込み

## 背景・目的

ルートを登録するには `%APPDATA%\tenkyu\config.jsonc` を手で編集する必要があり、使いにくい。また、利用者は同じプロジェクトの親ディレクトリを hayate（`~/.hayate.jsonc`）にも書いており、二重に管理している。

- 画面からルートを追加・削除できるようにする。
- `~/.hayate.jsonc` の `roots` を起動・再スキャンのたびに読み、Windows と WSL のルートとして config.jsonc のルートと合わせて走査する。

## スコープ

| 対象 | 内容 |
| --- | --- |
| In | 設定画面（ルート一覧・追加・削除）、フォルダ選択ダイアログ、パスの手入力、config.jsonc の roots の書き換え保存、hayate の roots の毎回の読み込みと合成、保存後の自動再スキャン |
| Out | ルートの並べ替え、hayate 連携の ON/OFF、hayate の設定の書き換え、hayate の `actions` などルート以外の項目、ルートごとの除外設定 |

## 詳細仕様

### hayate の設定の読み込み

- 場所は `%USERPROFILE%\.hayate.jsonc`。テスト・隔離実行では `TENKYU_HAYATE_PATH` で差し替える。アプリは hayate の設定を書き換えない。
- 起動時と手動走査の開始時に、config.jsonc と同じ時点で読み直す（02 §4 の設定の再読込と同じ契機）。
- JSONC（コメント・末尾カンマ可、UTF-8、先頭 BOM は無視）として読み、使うのは `roots[].env`・`roots[].path`・`roots[].distro` だけ。`mode`・`markers`・`max_depth`・`actions` などは読み飛ばす。tenkyu はルートの下を再帰的に探して `.reifu.jsonc` を持つディレクトリを見つけるため、hayate の探索モードは使わない。
- 各エントリの変換規則:

| env | path | 変換後のルート |
| --- | --- | --- |
| `windows` | `~` または `~/…`・`~\…` | `%USERPROFILE%` に続きを連結し、区切りを `\` にする |
| `windows` | 絶対パス | そのまま（区切りを `\` にする） |
| `wsl` | `/` で始まる絶対パス（`distro` 必須） | `\\wsl.localhost\<distro>\<path の / を \ に置換>` |

- 変換後のパスは config.jsonc のルートと同じ検査（pathguard）を通す。
- ファイルの状態と扱い:

| 状態 | 扱い |
| --- | --- |
| ファイルがない | hayate のルートはゼロ。エラーにしない |
| 読めない・JSONC の文法エラー・`roots` が配列でない | 設定エラーとして扱う（02 §1 と同じく理由を表示し、索引を保持して走査・更新を止める） |
| 個々のエントリが不正（env が未知、`distro` がない、WSL の path が `/` で始まらない（`~` を含む）、変換後のパスが pathguard で拒否される） | そのエントリだけを使わず、設定画面に「hayate の n 番目: 理由」を出す。ほかのエントリと config.jsonc のルートは走査する |

### ルートの合成

- 実際に走査するルートは「config.jsonc のルート」と「hayate のルート」の和とする。config.jsonc の中の重複・包含は従来どおり設定エラー（02 §1）。
- hayate の中、および hayate と config.jsonc の間の重複・包含はエラーにしない。重複は 1 つにまとめ、包含は外側だけを走査する。内側のルートは設定画面で「<外側のルート> に含まれる」と表示する。重複は config.jsonc 側を残す。
- 合成後のルートから消えたルートは、従来の「設定からのルート解除」（02 §4）と同じく索引から除く。hayate の設定エラーで走査を止めたときは消さない。
- 走査結果・一覧のルートには出どころ（`config` / `hayate`）を区別しない（索引のスキーマは変えない）。出どころは設定画面だけに出す。

### 設定画面

- ヘッダーの「設定」ボタンで開く。空状態の案内（AC03）にも設定画面を開くボタンを置く。
- 一覧の各行: 出どころ（tenkyu / hayate）、環境（Windows / WSL）、パス、状態（走査対象 / 「<外側> に含まれる」）。
- hayate の欄: 読み込んだファイルのパスと状態（読み込み済み・ファイルなし・エラー理由）、使わなかったエントリと理由。
- 追加: 「フォルダを選ぶ」でネイティブのフォルダ選択ダイアログを開き、選んだパスを入力欄に入れる（`\\wsl.localhost\…` もダイアログから選べる）。入力欄に手入力もできる。「追加」で保存する。
- 削除: tenkyu のルートだけに「削除」ボタンを出す。hayate のルートは「hayate の設定で管理」と表示し、削除ボタンを出さない。
- 保存に成功したら再スキャンを始め（実行中なら合流）、一覧を更新する。失敗したら理由を表示し、config.jsonc は変えない。
- config.jsonc が設定エラーのときは理由とファイルのパスを出し、追加・削除を無効にする（壊れたファイルを上書きしない）。

### 追加・削除の検査（IPC の入口で行う）

| 条件 | 結果 |
| --- | --- |
| パスが空、pathguard が拒否するパス（一般 UNC・デバイス名・親参照・代替ストリーム・末尾ドット/空白など） | `invalid_input`（理由） |
| config.jsonc の既存ルートと重複・包含 | `invalid_input`（相手のルート） |
| hayate のルートと重複、または hayate のルートに含まれる | `invalid_input`（「hayate のルート <X> で走査済み」） |
| hayate のルートを含む | 受け付ける（合成で外側だけを走査する） |
| 存在しない・到達できないディレクトリ | 受け付ける（従来どおり走査時に offline） |
| 削除対象が config.jsonc にない | `not_found` |
| 画面が読んだ後に config.jsonc が外部で変わった | `conflict`（再読み込みを案内） |

### config.jsonc の保存

- 設定画面の取得時に config.jsonc の原本 SHA-256 を revision として返し、追加・削除の要求に添える。保存直前に原本を読み直して revision を照合し、違えば `conflict`。
- `roots` の値だけを書き換え、ほかの部分（コメント・`version`・ほかのキー）のバイト列を保つ。新しい要素は JSON 文字列としてエスケープする。
- 同じディレクトリの一時ファイルに書いて `Sync` し、既存ファイルを原子的に置き換える。失敗したら元のファイルを保ち、一時ファイルを消す。UTF-8 BOM なし。改行は既存ファイルに合わせ、新規の部分は LF。
- 保存と走査の設定再読込は直列化する（保存中に走査が半端な内容を読まない）。

### セキュリティ制約

- IPC が受け取るパスはルート候補の文字列だけで、検査は従来の pathguard を通す。設定画面の IPC は config.jsonc 以外のファイルを書かない。hayate の設定は読むだけ。
- フォルダ選択ダイアログは Go 側で開き、選ばれたパスを返すだけにする（そのパスでファイルを開かない）。
- ログに設定ファイルの内容を出さない（パスとエラー区分だけ）。

## 受け入れ基準

- [ ] AC01　`~/.hayate.jsonc` の Windows（`~` を含む）と WSL のルートを、起動時と手動走査の開始時に読み、その下の reifu プロジェクトが一覧に出る。hayate の設定を変えて再スキャンすると追従する。
- [x] AC02　hayate の設定がないときはエラーなしで config.jsonc のルートだけを走査する。文法エラーでは理由を表示して索引を保持し走査を止める。不正なエントリはそのエントリだけを使わず理由を表示する。
- [x] AC03　hayate と config.jsonc の間の重複・包含はエラーにせず、重複は 1 つ、包含は外側だけを走査し、各プロジェクトは 1 回だけ索引される。
- [x] AC04　設定画面にルートの出どころ・環境・パス・状態と hayate の読み込み状態が出る。
- [ ] AC05　設定画面から、フォルダ選択ダイアログまたは手入力で Windows・WSL のルートを追加でき、保存後に自動で再スキャンされる。
- [ ] AC06　tenkyu のルートを削除でき、再スキャンでそのルートの索引だけが消え、元のファイルは残る。hayate のルートには削除操作が出ない。
- [x] AC07　不正なパス・重複・包含・hayate で走査済みのパス・外部での変更は理由付きで拒否され、config.jsonc は 1 バイトも変わらない。
- [x] AC08　保存は roots 以外のバイト列（コメントを含む）を保ち、原子的に置き換え、失敗時は元のファイルを保つ。
- [x] AC09　config.jsonc が設定エラーのとき、設定画面は理由を表示して追加・削除を無効にする。

## テスト設計

| ID | 種別 | 受け入れ項目 | 置き場所 | テスト名の案 | 差し替える対象・入力 | 観測する結果 |
| --- | --- | --- | --- | --- | --- | --- |
| T1 | 単体 | AC01・AC02 | internal/features/scan | TestParseHayateRoots | JSONC 文字列・偽のホームディレクトリ | `~`・`~/x`・`~\x`・絶対パス・WSL の変換結果。コメント・末尾カンマ・BOM を受け付ける。未知の env、distro なし、WSL の相対パス・`~`、一般 UNC・親参照・デバイス名に変換されるパスがエントリ単位で除外され、理由とエントリ番号が返る。`mode` などの未使用キーを無視する |
| T2 | 単体 | AC02 | internal/features/scan | TestLoadHayateFileStates | 一時ディレクトリ・`TENKYU_HAYATE_PATH` | ファイルなしはルートゼロでエラーなし、文法エラー・roots が配列でないものは設定エラー、読み取り失敗は設定エラー |
| T3 | 単体 | AC03 | internal/features/scan | TestMergeRoots | Root の組 | config 内の重複・包含は従来の ConfigError。hayate 内・hayate と config 間の重複は config 側を残して 1 つ、包含は外側だけ、内側は covered_by 付き。Windows の大小文字、WSL の要素単位の比較（02 §2）に従う |
| T4 | 結合 | AC01・AC02・AC03・AC06 | internal/features/scan | TestSyncWithHayateRoots | 一時の config・hayate・FS、偽時計 | hayate のルートの下のプロジェクトが索引され、包含の重複は 1 回だけ。hayate からルートを外すと次の走査でそのルートの索引だけ消える。hayate を文法エラーにすると索引が保持され走査が止まる |
| T5 | 単体・セキュリティ | AC07・AC08 | internal/features/scan | TestConfigRootsEdit | config.jsonc のバイト列 | 追加・削除後に roots 以外（コメント・version・ほかのキー・CRLF）のバイト列が一致する。特殊文字（`"`・`\`）を含むパスが正しくエスケープされる。各拒否条件（不正パス・重複・包含・hayate 済み・未登録の削除）で書き込みゼロ |
| T6 | 結合・セキュリティ | AC07・AC08 | internal/features/scan | TestSaveConfigAtomic | 一時ディレクトリ・置換失敗の注入 | revision 不一致で conflict と書き込みゼロ。置換失敗で元のファイルが残り一時ファイルが消える。保存と設定再読込の直列化（保存中の読込が旧版か新版の完全な内容だけを見る） |
| T7 | 結合 | AC04・AC05・AC06・AC07・AC09 | internal/presentation | TestSettingsService | 一時の config・hayate、偽の走査トリガー | GetRootSettings の出どころ・状態・hayate の状態・revision。AddRoot・RemoveRoot の成功で config が変わり走査トリガーが 1 回呼ばれる。拒否は invalid_input・not_found・conflict に変換される。config が設定エラーなら追加・削除を拒否する |
| T8 | 単体 | AC04・AC05・AC06・AC07・AC09 | frontend/src/features/settings | settings.test.ts | 生成 bindings の vi.mock・遅延 Promise | 一覧の表示、hayate 行に削除ボタンがない、フォルダ選択の結果が入力欄に入る、追加・削除の成功で一覧と再スキャンが更新される、各エラーの表示、設定エラー時の操作無効、二重クリックで要求が 1 回だけ |
| M1 | 手動 | AC01・AC05・AC06 | 配布 exe／実機 | — | 実機の hayate 設定・WSL | 配布 exe で実際の `~/.hayate.jsonc` の Windows・WSL のルートが一覧に出ること、フォルダ選択ダイアログで `\\wsl.localhost` を含むフォルダを選んで追加・削除できることを確かめる |

- 差し替えるもの: ホームディレクトリ（関数の引数で注入）、hayate と config の保存先（一時ディレクトリと環境変数）、置換の失敗（ファイル置換を interface で注入）、走査トリガー（偽の実装）、フォルダ選択ダイアログ（presentation の interface で注入し、テストではダイアログを開かない）、時計（既存の偽時計）。
- 手動確認（M1）: ネイティブのフォルダ選択ダイアログの操作と実際の WSL への到達は jsdom・模擬 FS では確かめられないため、配布 exe で人が行う。記録先は `docs/acceptance/root_settings.md`。

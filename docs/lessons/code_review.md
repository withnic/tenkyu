# コードレビューの知見

## 検証ゲート

- Wails 最小 exe のスモーク試験 → 初期ウィンドウタイトルを JS が設定する最終値と別の値にし、bindings 経由のタイトル変化を待ってから開閉を検査する（初期値が期待値と同じだと、埋め込み JS・bindings の実行失敗でも合格する）。

## 依存検査

- Go archtest の Core 対象を service.go/model.go のファイル名だけにすると、config.go のような別名ファイルが検査を素通りする → 機能パッケージの非テスト Go は repository.go（Infra）と handler.go（Presentation）以外を Core として検査し、別名ファイル・別名 import の fixture を残す。
- Go archtest の標準出力検査 → dot import（`import . "fmt"`）で修飾子を消す回避を塞ぐ。dot import 元を追跡して非修飾の `Print*` 呼び出しも違反にし、この回避形を fixture に残す。

## パス境界

- 公開されたパス構造体を入口で検証し直さずに EvalSymlinks/Stat へ渡すと、未検証の UNC・デバイスパスに FS が触れ得る → 境界 API は字句検証を先に行い、その結果で境界を構築する。

## プロセス・IPC

- `os.File.Close()` 等の既閉エラー判定 → `err == os.ErrClosed` ではなく `errors.Is(err, os.ErrClosed)` を使う（`*fs.PathError` でラップされて返るため）。
- ストリーミング応答の取消・コールバック中断（UNC ワーカー `List`） → `Data` が空の `End` フレーム受信時にも `ctx.Err()` / 停止状態を検査し、`onEntry` エラー時はクライアントを `Abort` して残余フレームの混入を防ぐ。
- UNC ワーカー `Read` の `maxBytes` 指定 → `<= 0` の既定値適用だけでなく `MaxDocumentBytes` 上限もクランプする（超過値で 2 MiB 行上限違反によるワーカー異常終了や `limit + 1` の `int64` オーバーフローが起きるため）。
- 非テスト goroutine（ワーカー側フック `beforeFinalOpen` 等）のエラー処理 → `t.Fatalf` を呼ぶヘルパーを使わず `error` を返す関数と `t.Errorf`＋通常 return を使う（非テスト goroutine の `Goexit` でパイプが閉じずクライアント側がデッドロックするため）。

## OS・環境差異

- Windows（大小無視）と WSL2（大小区別）で共通のファイル名照合 → 小文字変換＋小文字テーブル比較にせず、正規のファイル名（`Cargo.toml`・`Gemfile` 等）を正として `matchSegment` で比較し、WSL2 環境のテストを `ClassifyEntries` 等の入口経由で通す（小文字テーブル比較は WSL2 で大文字混じりの正規名を取りこぼす）。
- Windows の大小文字のみ変更された文書リネーム（`PlanRootSync`・`upsertDocumentTx`・`DocumentKey`） → 差分判定の照合だけでなくロックキー生成も環境別に正規化し、既存行の更新は `relative_path` の一致検索ではなく `ExistingID` 主キー指定で `relative_path` ごと更新する（SQLite の既定 `=` は大小区別するため、新規 INSERT による旧行孤立とロック分離を防ぐため）。

## セキュリティ境界

- 設定ファイルの事前検証パーサ（`.git/config` 等） → 実行本体が許容する先頭 UTF-8 BOM を除去してから解析し、セクション未開始や構文不正な行はすべて fail-closed で拒否する（BOM 未除去やセクション外行の黙認で危険ディレクティブの検査をバイパスされるため）。
- 原本置換直前の再検証（`verifyTargetUnchanged` 等） → ファイル同一性・サイズ・mtime だけでなく開いたハンドルから内容を読み取り SHA-256 を照合する（NTFS の mtime 粒度や mtime 保持を伴う同サイズ外部編集をメタデータ比較だけでは検出できずサイレント上書きになるため）。
- 保護 DACL を持つ原本の一時ファイル作成 → 本文書き込み前に一時ファイルへ原本の DACL を適用する（書き込み後に適用すると親の広い継承 ACL で本文が一時的に露出するため）。

## 部分失敗・データ整合性

- `.reifu.jsonc` の読取・Git 抽出が I/O 失敗やタイムアウトでスキップされた場合、または Git 抽出後に `readCtx.Err() != nil`（`RootScanTimeout` 等）を検出した場合 → JSONC 構文不正時の既定値フォールバックや単発 Git 失敗と区別し、`ScanStatePartial`（および `FailureTimeout` 等の失敗情報）を記録して既存プロジェクトの `Name`・`TechStack`・`Git` を保持する（欠測値での上書きを防ぐため）。
- 削除可能スコープ判定（`IsDirDeletable`） → `completedSet` より先に `incompleteSet`（対象からルートまでの祖先走査）を評価する（同じディレクトリや祖先に失敗が含まれる入力でも fail-closed で既存索引を保護するため）。

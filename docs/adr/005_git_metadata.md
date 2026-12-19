# ADR-005: Git メタデータ取得の実行境界

Date: 2026-12-12

## Status

Accepted（gitfile の段落は bare 構成の worktree について Superseded by ADR-012）

## Context

ブランチ・件名・日時の取得にリポジトリ設定由来の外部プログラム、対話やネットワークは必要ない。WSL UNC の所有権検査をユーザー設定で解除できない。

## Decision

Windows のみ OS の Program Files 既知フォルダー直下の Git/cmd/git.exe に固定し、実体がそのインストール先にある場合だけ、この絶対パスの実行ファイルを許可済み作業ディレクトリで直接起動する。ローカルの通常の .git ディレクトリに限定し、境界外参照・リンク・alternates・外部設定 include・外部処理や遅延取得を有効にする設定がある場合は欠測とする。環境は許可リストから組み立て、GIT_CONFIG_NOSYSTEM=1、GIT_CONFIG_GLOBAL=NUL、GIT_TERMINAL_PROMPT=0、GIT_ALLOW_PROTOCOL を空に固定する。固定引数 --no-pager -c core.fsmonitor=false と symbolic-ref --quiet --short HEAD / log -1 --no-show-signature --format=%cI%x00%s HEAD -- だけを使う。子の出力を制限し、期限・終了時に停止して回収する。

ローカルで `.git` が通常ファイルの gitfile 形式（linked worktree 等）は MVP 対象外とする。参照先を開かず Git 起動0回で、一覧に返す git_missing_reason を worktree_unsupported とする。`.git` 不在は uninitialized、WSL は wsl、その他の取得不能は unavailable として Git 値と同時に保存する。正常取得時は理由を null に戻す。detached HEAD では symbolic-ref の終了値1を許容し、log が成功すればブランチだけ null、日時・件名と stamp は確定する。

PATH・カレントディレクトリは探索しない。固定先がない場合も欠測とする。各走査で安全条件を先に検査し、不成立ならキャッシュを無効化する。通常の .git の HEAD、HEAD が指す loose ref、packed-refs、logs/HEAD について、相対名・存在・mtime_ns・サイズをまとめて git_stamp とする。HEAD の参照先も境界検査し、消失・新設を変化として扱う。初回・stamp 変更時だけ取得し、未変更なら保存済みの値を再利用する。取得中に stamp が変わった場合や一時的な失敗では stamp を未確定にし、次の走査で再試行する。

M-SCAN では50プロジェクト中1文書を変更し、履歴不変と変更プロジェクトに1コミット追加の2条件を各5回測る。Windows は前者で Git 起動0回、後者で当該プロジェクトだけ再取得し、どちらも走査開始から索引確定までの中央値を1.5秒以内とする。

## Consequences

WSL は git.exe・wsl.exe を起動せず Git 列を null にする。不在、所有権エラー、未初期化、期限切れも欠測として一覧に残す。safe.directory やホーム設定の変更を必要としない。

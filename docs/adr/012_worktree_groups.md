# ADR-012: bare 構成の worktree のまとめと Git 情報

Date: 2026-12-17

## Status

Accepted

Supersedes ADR-005 のうち「gitfile 形式は対象外」の段落（bare 構成の worktree に限る）

## Context

reifu は `.bare/` ＋ worktree の構成でリポジトリを作る。worktree ごとに `.reifu.jsonc` があるため、同じリポジトリが worktree の数だけプロジェクトになっていた。ADR-005 は `.git` が通常ファイルの worktree の参照先を開かないと決めており、main を含むすべての worktree が Git 欠測だった。

## Decision

- 親の直下の `.bare` と、`gitdir` が `<親>/.bare/worktrees/<名前>` を指す子ディレクトリだけを worktree とみなし、1 つのプロジェクトにまとめる。`gitdir` のパスは自分で組み立てたパスとの比較にだけ使い、開かない。
- 代表は `.bare/HEAD` の既定ブランチの worktree、次に main・master、最後に名前順の先頭とする。一覧・検索は代表だけを使い、ほかの worktree は閲覧専用にする。
- Windows ローカルでは次を満たすときだけ worktree で Git を起動する（引数・環境・実行ファイルは ADR-005 と同じ）。`.git` が通常ファイルで `gitdir` が上記を指す。`<gitdir>/gitdir` が `<worktree>/.git` を指し返す。`<gitdir>/commondir` が `../..`（`.bare`）を指す。`.bare` とその途中にリンクがない。`.bare/config` と、あれば `<gitdir>/config.worktree` が ADR-005 の危険な設定を含まない。alternates がない。stamp は `<gitdir>/HEAD`、それが指す `.bare` の loose ref、`.bare/packed-refs`、`<gitdir>/logs/HEAD` で作る。
- ブランチ名の表示は Git を起動せず HEAD ファイルから読む（WSL でも出せる）。
- 索引スキーマ v2 への移行は、表を作り直して全文書を読み直す。pending_updates も消えるが、全文書を原本から読み直すので再照合と同じ結果になる。

## 採らなかった案

- 名前が main の worktree だけを数える（応急処置で入れた）: 作業中の worktree の文書を見られない。
- 一番新しいコミットの worktree を代表にする: 走査のたびに検索結果が入れ替わりうる。
- 代表以外の worktree の文書を開くたびに原本を読む: 切り替えのたびに待ち、worktree ごとの進捗を出せない。
- v1 の行を v2 に写す移行: 文書の行を worktree に振り分け直す処理が要り、索引はキャッシュなので作り直しで足りる。

## Consequences

worktree の数だけ文書が索引に入り、DB と走査の量が増える。`.bare` の中は列挙しないので、オブジェクトの数は走査に効かない。bare 構成でない linked worktree は従来どおり単独のプロジェクトで Git 欠測のまま。

# ADR-011: hayate のルートを毎回読んで合成し、config.jsonc は roots だけを置き換えて保存する

Date: 2026-12-17

## Status

Accepted

## Context

利用者はプロジェクトの親ディレクトリを hayate（`~/.hayate.jsonc`）にも書いている。tenkyu の config.jsonc と二重に管理したくない。また、ルートを画面から追加・削除したい。config.jsonc は手でも編集されるため、コメントを含む JSONC である。

hayate の取り込みで検討した案:

- 設定画面のボタンで config.jsonc にコピーする: hayate を変えても追従しない。
- 連携の ON/OFF を設ける: 現時点で切りたい場面がない（YAGNI）。

config.jsonc の保存で検討した案:

- JSON として全体を書き直す: 利用者のコメントが消える。
- ADR-009 の no-replace 保存: 既存ファイルの更新には使えない。

## Decision

- hayate の `roots` を、起動時と手動走査の開始時に config.jsonc と一緒に読み、和を走査する。hayate の探索モードは使わない（tenkyu は再帰的に `.reifu.jsonc` を探す）。
- config.jsonc の中の重複・包含は従来どおりエラーとし、hayate が関わる重複・包含はまとめて外側だけを走査する。hayate の文法エラーでは走査を止め、索引を保持する（ルート解除と誤って索引を消さないため）。
- config.jsonc は hujson で `roots` の値だけを置き換え、ほかのバイト列を保つ。画面が読んだときの原本 SHA-256 を revision とし、保存直前に照合して外部の変更を上書きしない。同じディレクトリの一時ファイルから原子的に置き換える。

## Consequences

- hayate を直せば tenkyu も追従し、二重管理がなくなる。hayate のルートは tenkyu の画面から消せず、hayate 側で直す必要がある。
- hayate の設定の文法エラーで tenkyu の走査も止まる。
- 画面から保存してもコメントは残る。保存と走査の設定再読込を直列化する必要がある。

# ADR-002: 日本語の部分一致とローカル索引

Date: 2026-12-11

## Status

Accepted

## Context

日本語の2文字が長い語の途中にある場合も見つけたい。FTS5 trigram の MATCH は3文字未満を検索できない。[SQLite FTS5 の仕様](https://www.sqlite.org/fts5.html#the_trigram_tokenizer)

## Decision

modernc.org/sqlite を使い、Windows ローカルの WAL 対応 DB に索引を置く。3文字以上は trigram、2文字は同じ本文の instr で検索する。

## Consequences

別の検索サービスや辞書の配布を省ける。2文字照合は走査コストがあるため、50プロジェクトの受け入れ測定に含める。

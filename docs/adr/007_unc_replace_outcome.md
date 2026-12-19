# ADR-007: WSL の置換結果が不明な場合の応答

Date: 2026-12-12

## Status

Accepted

## Context

ADR-006 の UNC 子に置換を要求した後で応答が途絶えると、親は置換が実行されたか判定できない。停止や期限切れを検出した時点でも原本は変わっている可能性がある。

## Decision

`io_error` と理由コード `replace_outcome_unknown` を返し、pending_updates を保持する。遅延応答は破棄し、走査では原本を読み直して索引と pending を一括確定する。`saved_pending_index` は置換成功が確認できた場合の索引失敗に使う。

## Consequences

利用者は結果不明の案内から再同期できる。通信が再開しても、以前の要求の応答で索引を確定することはない。

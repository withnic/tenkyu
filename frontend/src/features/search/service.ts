import type { LineBlock, QueryCheck } from "./schema.js";

const MIN_QUERY_CHARS = 2;
const MAX_QUERY_CHARS = 128;

export const QUERY_TOO_SHORT_TEXT = `${MIN_QUERY_CHARS} 文字以上で検索してください`;
export const QUERY_TOO_LONG_TEXT = `${MAX_QUERY_CHARS} 文字以内で検索してください`;
export const QUERY_LENGTH_TEXT = `${MIN_QUERY_CHARS}〜${MAX_QUERY_CHARS} 文字で検索してください`;
export const SEARCH_FAILED_TEXT = "検索できませんでした";
export const NO_RESULTS_TEXT = "一致する文書はありません";
export const MATCH_HIDDEN_TEXT =
  "一致した行は表示されない部分（HTML など）にあるため、移動しませんでした";
export const MATCH_DOCUMENT_MISSING_TEXT =
  "一致した文書が見つかりません。再スキャンしてから検索し直してください";
export const MATCH_LOAD_FAILED_TEXT = "一致した文書を読み込めませんでした";

// Mirrors the Go rule: trimmed length in Unicode code points (design 02 §3).
export function checkQuery(raw: string): QueryCheck {
  const query = raw.trim();
  const chars = [...query].length;
  if (chars < MIN_QUERY_CHARS) {
    return { kind: "too_short" };
  }
  if (chars > MAX_QUERY_CHARS) {
    return { kind: "too_long" };
  }
  return { kind: "ok", query, chars };
}

// Returns the rendered block containing the 1-based source line, or -1 when that line is not displayed.
export function blockIndexForLine(blocks: LineBlock[], line: number): number {
  return blocks.findIndex((b) => b.start_line <= line && line <= b.end_line);
}

export function searchErrorText(error: unknown): string {
  const cause = (error as { cause?: { code?: unknown } } | null)?.cause;
  if (cause !== undefined && cause !== null && cause.code === "invalid_input") {
    return QUERY_LENGTH_TEXT;
  }
  return SEARCH_FAILED_TEXT;
}

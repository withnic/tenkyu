import type { TriggerScanResult } from "./schema.js";

export const RESCAN_LABEL = "再スキャン";
export const SCAN_RUNNING_TEXT = "再スキャン中…";
export const SCAN_DONE_TEXT = "再スキャンが完了しました";
export const SCAN_FAILED_TEXT = "再スキャンできませんでした";

const FAILURE_KIND_TEXT: Record<string, string> = {
  unreachable: "接続できません",
  read_dir: "一覧を取得できません",
  timeout: "時間切れ",
  cancelled: "取り消し",
  boundary: "許可範囲外",
  io: "読み取りエラー",
};

function failureKindText(kind: string): string {
  return FAILURE_KIND_TEXT[kind] ?? "失敗";
}

// Partial failures name the target and the cause category (design 02 §5); messages are never shown.
export function scanResultLines(result: TriggerScanResult): string[] {
  const lines: string[] = [];
  for (const root of result.roots) {
    if (!root.reached) {
      lines.push(`${root.display_path}：接続できません（オフライン）`);
      continue;
    }
    for (const failure of root.failures) {
      const scope = failure.scope === "" ? root.display_path : `${root.display_path} / ${failure.scope}`;
      lines.push(`${scope}：${failureKindText(failure.kind)}`);
    }
  }
  return lines;
}

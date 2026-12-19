import type {
  DocumentTaskControl,
  DocumentTaskInput,
  TaskTarget,
  ToggleFailure,
  ToggleRequest,
} from "./schema.js";

// Display text for the Go edit_reason_code values; shared by the detail and permission_denied (design 02 §5).
const EDIT_REASON_TEXT: Record<string, string> = {
  capability_unchecked: "WSL の編集能力をまだ確認していません",
  boundary_check_failed: "文書が許可範囲内にあることを確認できません",
  attributes_unavailable: "WSL の共有またはボリュームの属性を取得できません",
  attributes_missing: "WSL の構成を識別するための属性が不足しています",
  configuration_not_allowlisted: "この WSL 構成では安全な保存を確認できていません",
  worktree_read_only: "代表の worktree 以外は閲覧だけです",
};

const EDIT_REASON_UNKNOWN_TEXT = "この文書は編集できません";

export const READ_ONLY_PREFIX = "読み取り専用：";
export const REPLACE_OUTCOME_UNKNOWN_TEXT = "保存結果を確認できませんでした。再同期してください";
export const SAVED_PENDING_INDEX_TEXT =
  "保存しましたが、索引の更新が完了していません。再同期してください";
export const PENDING_RECONCILE_TEXT =
  "前回の保存の再照合が完了していません。再同期してください";
export const CONFLICT_TEXT = "表示した後に文書が変更されています。再読み込みしてください";
export const OFFLINE_TEXT = "ルートに接続できません（オフライン）。接続を確認して再スキャンしてください";
export const NOT_FOUND_TEXT = "文書またはタスクが見つかりません。再読み込みしてください";
export const INVALID_INPUT_TEXT = "更新要求が不正です。再読み込みしてください";
export const IO_ERROR_TEXT = "保存できませんでした。原本は変更していません";

const REASON_REPLACE_OUTCOME_UNKNOWN = "replace_outcome_unknown";
const REASON_UPDATE_PENDING_RECONCILE = "update_pending_reconcile";

export function editReasonText(code: string | null): string {
  if (code === null || code === "") {
    return EDIT_REASON_UNKNOWN_TEXT;
  }
  return EDIT_REASON_TEXT[code] ?? EDIT_REASON_UNKNOWN_TEXT;
}

interface IpcErrorCause {
  code: string;
  reasonCode: string | null;
}

// Wails rejects with an error whose cause is the JSON from presentation.MarshalIPCError.
function ipcCause(error: unknown): IpcErrorCause | null {
  let cause = (error as { cause?: unknown } | null)?.cause;
  if (typeof cause === "string") {
    try {
      cause = JSON.parse(cause);
    } catch {
      return null;
    }
  }
  if (typeof cause !== "object" || cause === null) {
    return null;
  }
  const record = cause as { code?: unknown; reason_code?: unknown };
  if (typeof record.code !== "string") {
    return null;
  }
  return {
    code: record.code,
    reasonCode: typeof record.reason_code === "string" ? record.reason_code : null,
  };
}

export function classifyToggleError(error: unknown): ToggleFailure {
  const cause = ipcCause(error);
  switch (cause?.code) {
    case "conflict":
      if (cause.reasonCode === REASON_UPDATE_PENDING_RECONCILE) {
        return {
          kind: "pending_reconcile",
          text: PENDING_RECONCILE_TEXT,
          action: "resync",
          blocksChecks: true,
        };
      }
      return { kind: "conflict", text: CONFLICT_TEXT, action: "reload", blocksChecks: true };
    case "permission_denied":
      return {
        kind: "permission_denied",
        text: editReasonText(cause.reasonCode),
        action: null,
        blocksChecks: true,
      };
    case "saved_pending_index":
      return {
        kind: "saved_pending_index",
        text: SAVED_PENDING_INDEX_TEXT,
        action: "resync",
        blocksChecks: true,
      };
    case "io_error":
      if (cause.reasonCode === REASON_REPLACE_OUTCOME_UNKNOWN) {
        return {
          kind: "outcome_unknown",
          text: REPLACE_OUTCOME_UNKNOWN_TEXT,
          action: "resync",
          blocksChecks: true,
        };
      }
      return { kind: "io_error", text: IO_ERROR_TEXT, action: "reload", blocksChecks: false };
    case "offline":
      return { kind: "offline", text: OFFLINE_TEXT, action: "resync", blocksChecks: false };
    case "not_found":
      return { kind: "not_found", text: NOT_FOUND_TEXT, action: "reload", blocksChecks: true };
    case "invalid_input":
      return { kind: "invalid_input", text: INVALID_INPUT_TEXT, action: "reload", blocksChecks: true };
    default:
      return { kind: "io_error", text: IO_ERROR_TEXT, action: "reload", blocksChecks: false };
  }
}

const RECONCILE_KINDS: ReadonlySet<string> = new Set([
  "outcome_unknown",
  "saved_pending_index",
  "pending_reconcile",
]);

// These failures persist until a refetched detail reports update_pending false.
export function isReconcileFailure(failure: ToggleFailure): boolean {
  return RECONCILE_KINDS.has(failure.kind);
}

// Builds the request only from the displayed document; a task block owned by another document yields null.
export function buildToggleRequest(target: TaskTarget, blockDocumentId: number | undefined, markerOffset: number | null | undefined): ToggleRequest | null {
  if (blockDocumentId !== target.documentId) {
    return null;
  }
  if (markerOffset === null || markerOffset === undefined || markerOffset !== target.markerOffset) {
    return null;
  }
  return {
    document_id: target.documentId,
    revision: target.revision,
    marker_offset: target.markerOffset,
    done: target.done,
  };
}

export function documentTaskControl(input: DocumentTaskInput): DocumentTaskControl {
  const readOnlyText = input.editable ? null : `${READ_ONLY_PREFIX}${editReasonText(input.editReasonCode)}`;
  let pendingText: string | null = null;
  if (input.outcomeUnknown) {
    pendingText = REPLACE_OUTCOME_UNKNOWN_TEXT;
  } else if (input.updatePending) {
    pendingText = PENDING_RECONCILE_TEXT;
  }
  const checksDisabled =
    !input.togglingAvailable ||
    !input.editable ||
    input.updatePending ||
    input.outcomeUnknown ||
    input.inFlight ||
    (input.failure?.blocksChecks ?? false);
  return { checksDisabled, readOnlyText, pendingText };
}

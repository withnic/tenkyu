import type {
  ToggleRequest,
  ToggleResult,
} from "../../../bindings/tenkyu/internal/features/task/models.js";

export type { ToggleRequest, ToggleResult };

// Port to the generated ProjectService.ToggleTask binding; implemented by repository.ts.
export interface TaskGateway {
  toggleTask(request: ToggleRequest): Promise<ToggleResult>;
}

// Recovery the UI offers for a failure: reload the detail, or run a manual rescan.
export type FailureAction = "reload" | "resync" | null;

export type ToggleFailureKind =
  | "conflict"
  | "pending_reconcile"
  | "permission_denied"
  | "saved_pending_index"
  | "outcome_unknown"
  | "offline"
  | "not_found"
  | "invalid_input"
  | "io_error";

export interface ToggleFailure {
  kind: ToggleFailureKind;
  text: string;
  action: FailureAction;
  // Further checks stay disabled until the failure is resolved.
  blocksChecks: boolean;
}

export interface TaskTarget {
  documentId: number;
  revision: string;
  markerOffset: number;
  done: boolean;
}

export interface DocumentTaskInput {
  editable: boolean;
  editReasonCode: string | null;
  updatePending: boolean;
  outcomeUnknown: boolean;
  inFlight: boolean;
  failure: ToggleFailure | null;
  togglingAvailable: boolean;
}

export interface DocumentTaskControl {
  checksDisabled: boolean;
  readOnlyText: string | null;
  pendingText: string | null;
}

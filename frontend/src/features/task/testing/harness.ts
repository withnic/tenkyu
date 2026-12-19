import {
  block,
  DocumentBlockKind,
  documentDetail,
  Environment,
  GitMissingReason,
  heading,
  list,
  project,
  projectDetail,
  root,
  ScanState,
  WIN_ROOT_ID,
  WSL_ROOT_ID,
} from "../../project/testing/fixtures.js";
import type { DocumentDetail, ProjectDetail, ProjectList, ProjectSummary } from "../../project/schema.js";
import { SearchResult } from "../../../../bindings/tenkyu/internal/features/search/models.js";

export interface Deferred<T> {
  promise: Promise<T>;
  resolve(value: T): void;
  reject(error: unknown): void;
}

export function deferred<T>(): Deferred<T> {
  let resolve: (value: T) => void = () => {};
  let reject: (error: unknown) => void = () => {};
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

export async function flush() {
  for (let i = 0; i < 5; i++) {
    await new Promise((resolve) => setTimeout(resolve, 0));
  }
}

export function click(node: Element | null | undefined) {
  if (!(node instanceof HTMLElement)) {
    throw new Error("missing clickable element");
  }
  node.click();
}

export function typeInto(input: Element | null | undefined, value: string) {
  if (!(input instanceof HTMLInputElement)) {
    throw new Error("missing input");
  }
  input.value = value;
  input.dispatchEvent(new Event("input", { bubbles: true }));
}

// Mirrors the Wails RuntimeError whose cause is the JSON from presentation.MarshalIPCError.
export function ipcError(code: string, reasonCode?: string): Error {
  const cause = reasonCode === undefined ? { code, message: code } : { code, reason_code: reasonCode, message: code };
  return new Error(code, { cause });
}

export const ALPHA_ID = "1".repeat(32);
export const GAMMA_ID = "3".repeat(32);
export const ALPHA_DOC = 30;
export const GAMMA_DOC = 21;
export const TASK_OFFSET = 40;
export const REV_A = "a".repeat(64);
export const REV_B = "b".repeat(64);

export const alpha: ProjectSummary = project({ id: ALPHA_ID, name: "alpha", completed_tasks: 0, total_tasks: 1, progress_percent: 0 });
export const gamma: ProjectSummary = project({
  id: GAMMA_ID,
  name: "gamma",
  root_id: WSL_ROOT_ID,
  root_path: "\\\\wsl.localhost\\Ubuntu\\home\\dev",
  environment: Environment.EnvironmentWSL2,
  git_missing_reason: GitMissingReason.GitMissingWSL,
  git_branch: null,
  last_commit_at: null,
  last_commit_msg: null,
});

export const fixtureList: ProjectList = list({
  roots: [
    root({ id: WIN_ROOT_ID }),
    root({
      id: WSL_ROOT_ID,
      display_path: "\\\\wsl.localhost\\Ubuntu\\home\\dev",
      environment: Environment.EnvironmentWSL2,
    }),
  ],
  projects: [alpha, gamma],
});

export interface DocOptions {
  done?: boolean;
  revision?: string;
  editable?: boolean;
  reason?: string | null;
  pending?: boolean;
  taskDocumentId?: number;
}

// "開発進捗表" document: line 2 is a hidden HTML line, line 7 is the task.
export function progressDoc(id: number, projectId: string, o: DocOptions = {}): DocumentDetail {
  return documentDetail({
    id,
    project_id: projectId,
    relative_path: "docs/progress.md",
    revision: o.revision ?? REV_A,
    editable: o.editable ?? true,
    edit_reason_code: (o.reason ?? null) as DocumentDetail["edit_reason_code"],
    update_pending: o.pending ?? false,
    headings: [heading(0, 1, "開発進捗表", 1)],
    blocks: [
      block(DocumentBlockKind.BlockKindHeading, "開発進捗表", 1, 1, { level: 1 }),
      block(DocumentBlockKind.BlockKindParagraph, "概要", 3, 3),
      block(DocumentBlockKind.BlockKindParagraph, "本文", 5, 5),
      block(DocumentBlockKind.BlockKindTask, "進捗を書く", 7, 7, {
        document_id: o.taskDocumentId ?? id,
        done: o.done ?? false,
        marker_offset: TASK_OFFSET,
      }),
    ],
  });
}

export function readmeDoc(id: number, projectId: string): DocumentDetail {
  return documentDetail({
    id,
    project_id: projectId,
    relative_path: "README.md",
    blocks: [block(DocumentBlockKind.BlockKindParagraph, "readme", 1, 1)],
  });
}

export function alphaDetail(o: DocOptions = {}, summary: ProjectSummary = alpha): ProjectDetail {
  return projectDetail(summary, [progressDoc(ALPHA_DOC, ALPHA_ID, o)]);
}

export function gammaDetail(o: DocOptions = {}): ProjectDetail {
  return projectDetail(gamma, [readmeDoc(20, GAMMA_ID), progressDoc(GAMMA_DOC, GAMMA_ID, o)]);
}

export function result(overrides: Partial<SearchResult> = {}): SearchResult {
  return new SearchResult({
    document_id: GAMMA_DOC,
    project_id: GAMMA_ID,
    project_name: "gamma",
    relative_path: "docs/progress.md",
    environment: Environment.EnvironmentWSL2,
    root_scan_state: ScanState.ScanStateReady,
    excerpt: "進捗を書く",
    match_line: 7,
    ...overrides,
  });
}

export function taskBox(container: ParentNode): HTMLInputElement {
  const box = container.querySelector<HTMLInputElement>(".document-view .doc-task input");
  if (box === null) {
    throw new Error("missing task checkbox");
  }
  return box;
}

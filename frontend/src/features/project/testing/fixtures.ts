import {
  DocumentBlock,
  DocumentBlockKind,
  DocumentDetail,
  ProjectDetail,
  ProjectList,
  ProjectStatus,
  ProgressBasis,
  ProjectSummary,
  RootSummary,
  WorktreeSummary,
} from "../../../../bindings/tenkyu/internal/features/project/models.js";
import {
  Environment,
  GitMissingReason,
  Heading,
  ScanState,
} from "../../../../bindings/tenkyu/internal/features/scan/models.js";

export const WIN_ROOT_ID = 1;
export const WSL_ROOT_ID = 2;

export function root(overrides: Partial<RootSummary> = {}): RootSummary {
  return new RootSummary({
    id: WIN_ROOT_ID,
    display_path: "D:\\projects",
    environment: Environment.EnvironmentWindows,
    scan_state: ScanState.ScanStateReady,
    ...overrides,
  });
}

export function project(overrides: Partial<ProjectSummary> = {}): ProjectSummary {
  return new ProjectSummary({
    id: "a".repeat(32),
    root_id: WIN_ROOT_ID,
    root_path: "D:\\projects",
    environment: Environment.EnvironmentWindows,
    root_scan_state: ScanState.ScanStateReady,
    name: "alpha",
    summary: "アルファの概要",
    tech_stack: ["go", "typescript"],
    last_updated_at: "2026-12-01T03:04:05Z",
    git_branch: "main",
    last_commit_at: "2026-11-30T10:20:00Z",
    last_commit_msg: "初回コミット",
    git_missing_reason: null,
    completed_tasks: 1,
    total_tasks: 3,
    progress_percent: 33,
    status: ProjectStatus.ProjectStatusActive,
    indexed_at: "2026-12-01T03:05:00Z",
    ...overrides,
  });
}

export function list(overrides: Partial<ProjectList> = {}): ProjectList {
  return new ProjectList({ roots: [], projects: [], config_error: null, ...overrides });
}

export function heading(order: number, level: number, text: string, line: number): Heading {
  return new Heading({ order, level, text, line });
}

export function block(
  kind: DocumentBlockKind,
  text: string,
  startLine: number,
  endLine: number = startLine,
  extra: Partial<DocumentBlock> = {},
): DocumentBlock {
  return new DocumentBlock({ kind, text, start_line: startLine, end_line: endLine, ...extra });
}

export function documentDetail(overrides: Partial<DocumentDetail> = {}): DocumentDetail {
  return new DocumentDetail({
    id: 10,
    project_id: "a".repeat(32),
    relative_path: "README.md",
    revision: "r".repeat(64),
    mtime_ns: 0,
    updated_at: "2026-12-01T03:04:05Z",
    headings: [],
    blocks: [],
    editable: true,
    edit_reason_code: null,
    update_pending: false,
    ...overrides,
  });
}

export function projectDetail(
  summary: ProjectSummary,
  documents: DocumentDetail[],
  extra: Partial<ProjectDetail> = {},
): ProjectDetail {
  return new ProjectDetail({ project: summary, documents, ...extra });
}

export function worktree(overrides: Partial<WorktreeSummary> = {}): WorktreeSummary {
  return new WorktreeSummary({
    name: "main",
    head_branch: "main",
    is_representative: true,
    completed_tasks: 0,
    total_tasks: 0,
    progress_percent: null,
    ...overrides,
  });
}

export { DocumentBlockKind, Environment, GitMissingReason, ProgressBasis, ProjectStatus, ScanState };

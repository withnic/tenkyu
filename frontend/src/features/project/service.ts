import type {
  DocumentBlock,
  PresetTagFilter,
  PresetTagOptions,
  DocumentDetail,
  GitView,
  Heading,
  ImageGateway,
  ImageStore,
  ListFilter,
  ListNotice,
  ProjectList,
  ProjectSummary,
  RootNotice,
  TreeEnvironment,
  WorktreeSummary,
} from "./schema.js";

const ENVIRONMENT_ORDER = ["windows", "wsl2"];

const ENVIRONMENT_LABELS: Record<string, string> = {
  windows: "Windows",
  wsl2: "WSL2",
};

// Go returns ADR-005 reason codes; the display text lives only here (design 02 §3).
const GIT_MISSING_TEXT: Record<string, string> = {
  worktree_unsupported: "worktree は対象外",
  uninitialized: "未初期化",
  wsl: "WSL のため Git 情報なし",
  unavailable: "Git 情報を取得できません",
};

const GIT_UNKNOWN_REASON_TEXT = "Git 情報を取得できません";
const GIT_NOT_RECORDED_TEXT = "Git 情報なし";
const DETACHED_BRANCH_TEXT = "ブランチなし（detached HEAD）";
const NOT_AVAILABLE_TEXT = "—";

const SCAN_STATE_TEXT: Record<string, string> = {
  offline: "オフライン",
  partial: "一部失敗",
};

const ROOT_NOTICE_TEXT: Record<string, string> = {
  offline: "オフライン。前回の索引を表示しています",
  partial: "走査の一部に失敗しました。影響範囲は前回のデータを保持しています",
};

const STATUS_TEXT: Record<string, string> = {
  active: "進行中",
  idle: "待機",
  offline: "オフライン",
};

export const CONFIG_EXAMPLE =
  '{"version":1,"roots":["D:\\\\projects","\\\\\\\\wsl.localhost\\\\Ubuntu\\\\home\\\\dev\\\\projects"]}';

const SETUP_TEXT =
  "まだルートが登録されていません。%APPDATA%\\tenkyu\\config.jsonc の roots にプロジェクトの親ディレクトリ（Windows の絶対パスまたは \\\\wsl.localhost の UNC）を登録し、アプリを再起動してください。";

const NO_PROJECTS_TEXT =
  "登録ルートに reifu プロジェクト（直下に .reifu.jsonc を持つディレクトリ）が見つかりません。";

const TASKS_NONE_TEXT = "タスクなし";

export function environmentLabel(environment: string): string {
  return ENVIRONMENT_LABELS[environment] ?? environment;
}

export function scanStateText(state: string): string | null {
  return SCAN_STATE_TEXT[state] ?? null;
}

export function statusText(status: string): string {
  return STATUS_TEXT[status] ?? status;
}

export function gitMissingText(reason: string): string {
  return GIT_MISSING_TEXT[reason] ?? GIT_UNKNOWN_REASON_TEXT;
}

export function formatTimestamp(value: string | null, timeZone?: string): string {
  if (value === null || value === "") {
    return NOT_AVAILABLE_TEXT;
  }
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return NOT_AVAILABLE_TEXT;
  }
  return new Intl.DateTimeFormat("ja-JP", {
    timeZone,
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  }).format(date);
}

// A detached HEAD keeps its date and subject with only the branch missing (design 02 §3).
export function gitView(project: ProjectSummary, timeZone?: string): GitView {
  if (project.git_missing_reason !== null && project.git_missing_reason !== "") {
    return { kind: "missing", text: gitMissingText(project.git_missing_reason) };
  }
  if (
    project.git_branch === null &&
    project.last_commit_at === null &&
    project.last_commit_msg === null
  ) {
    return { kind: "missing", text: GIT_NOT_RECORDED_TEXT };
  }
  return {
    kind: "present",
    branchText: project.git_branch ?? DETACHED_BRANCH_TEXT,
    committedAtText: formatTimestamp(project.last_commit_at, timeZone),
    subjectText: project.last_commit_msg ?? NOT_AVAILABLE_TEXT,
  };
}

type ProgressCounts = Pick<
  ProjectSummary,
  "completed_tasks" | "total_tasks" | "progress_percent" | "progress_basis" | "phases_completed" | "phases_total"
>;

const PROGRESS_BASIS_PHASES = "phases";

// Names what was counted, e.g. 「フェーズ 25/25（100%）」「タスク 21/33（64%）」 (spec 004).
export function progressText(project: ProgressCounts): string {
  if (
    project.progress_basis === PROGRESS_BASIS_PHASES &&
    project.phases_total !== null &&
    project.phases_completed !== null &&
    project.progress_percent !== null
  ) {
    return `フェーズ ${project.phases_completed}/${project.phases_total}（${project.progress_percent}%）`;
  }
  if (project.total_tasks === 0 || project.progress_percent === null) {
    return TASKS_NONE_TEXT;
  }
  return `タスク ${project.completed_tasks}/${project.total_tasks}（${project.progress_percent}%）`;
}

export function techStackText(project: ProjectSummary): string {
  return project.tech_stack.length === 0 ? NOT_AVAILABLE_TEXT : project.tech_stack.join(", ");
}

export function summaryText(project: ProjectSummary): string {
  return project.summary === "" ? NOT_AVAILABLE_TEXT : project.summary;
}

export function listNotice(list: ProjectList): ListNotice {
  if (list.config_error !== null && list.config_error !== "") {
    return {
      kind: "config_error",
      text: `設定ファイルを読み込めません（${list.config_error}）。修正するまで走査と更新を停止しています。`,
    };
  }
  if (list.roots.length === 0) {
    return { kind: "setup", text: SETUP_TEXT, example: CONFIG_EXAMPLE };
  }
  if (list.projects.length === 0) {
    return { kind: "no_projects", text: NO_PROJECTS_TEXT };
  }
  return { kind: "none" };
}

export function rootNotices(list: ProjectList): RootNotice[] {
  const notices: RootNotice[] = [];
  for (const root of list.roots) {
    const text = ROOT_NOTICE_TEXT[root.scan_state];
    if (text !== undefined) {
      notices.push({ rootId: root.id, text: `${root.display_path}: ${text}` });
    }
  }
  return notices;
}

function compareProjects(a: ProjectSummary, b: ProjectSummary): number {
  if (a.name !== b.name) {
    return a.name < b.name ? -1 : 1;
  }
  if (a.id === b.id) {
    return 0;
  }
  return a.id < b.id ? -1 : 1;
}

function environmentRank(environment: string): number {
  const index = ENVIRONMENT_ORDER.indexOf(environment);
  return index === -1 ? ENVIRONMENT_ORDER.length : index;
}

export function buildTree(list: ProjectList): TreeEnvironment[] {
  const environments = new Map<string, TreeEnvironment>();
  for (const root of list.roots) {
    let node = environments.get(root.environment);
    if (node === undefined) {
      node = {
        environment: root.environment,
        label: environmentLabel(root.environment),
        roots: [],
      };
      environments.set(root.environment, node);
    }
    node.roots.push({
      root,
      stateText: scanStateText(root.scan_state),
      projects: list.projects.filter((p) => p.root_id === root.id).sort(compareProjects),
    });
  }
  return [...environments.values()].sort(
    (a, b) => environmentRank(a.environment) - environmentRank(b.environment),
  );
}

export function filterProjects(list: ProjectList, filter: ListFilter): ProjectSummary[] {
  const projects = list.projects.filter((p) => {
    switch (filter.kind) {
      case "environment":
        return p.environment === filter.environment;
      case "root":
        return p.root_id === filter.rootId;
      default:
        return true;
    }
  });
  return projects.sort(compareProjects);
}

export function sortDocuments(documents: DocumentDetail[]): DocumentDetail[] {
  return [...documents].sort((a, b) => {
    if (a.relative_path === b.relative_path) {
      return a.id - b.id;
    }
    return a.relative_path < b.relative_path ? -1 : 1;
  });
}

export interface DocumentTreeFile {
  kind: "file";
  name: string;
  document: DocumentDetail;
}

export interface DocumentTreeFolder {
  kind: "folder";
  name: string;
  // Slash-joined folder segments from the project root, e.g. "docs/specs".
  path: string;
  children: DocumentTreeNode[];
}

export type DocumentTreeNode = DocumentTreeFile | DocumentTreeFolder;

const TREE_SEPARATOR = "/";

function compareTreeNames(a: string, b: string): number {
  const foldedA = a.toLowerCase();
  const foldedB = b.toLowerCase();
  if (foldedA !== foldedB) {
    return foldedA < foldedB ? -1 : 1;
  }
  if (a === b) {
    return 0;
  }
  return a < b ? -1 : 1;
}

function sortTreeLevel(nodes: DocumentTreeNode[], filesFirst: boolean): DocumentTreeNode[] {
  const byName = (x: DocumentTreeNode, y: DocumentTreeNode) => {
    const named = compareTreeNames(x.name, y.name);
    if (named !== 0 || x.kind !== "file" || y.kind !== "file") {
      return named;
    }
    return x.document.id - y.document.id;
  };
  const folders = nodes.filter((n): n is DocumentTreeFolder => n.kind === "folder").sort(byName);
  const files = nodes.filter((n) => n.kind === "file").sort(byName);
  for (const folder of folders) {
    folder.children = sortTreeLevel(folder.children, false);
  }
  return filesFirst ? [...files, ...folders] : [...folders, ...files];
}

// Root files come before root folders; deeper levels list folders first (spec 004).
export function buildDocumentTree(documents: DocumentDetail[]): DocumentTreeNode[] {
  const root: DocumentTreeNode[] = [];
  const folders = new Map<string, DocumentTreeFolder>();
  for (const document of documents) {
    const segments = document.relative_path.split(TREE_SEPARATOR);
    const name = segments.pop() ?? document.relative_path;
    let level = root;
    let path = "";
    for (const segment of segments) {
      path = path === "" ? segment : `${path}${TREE_SEPARATOR}${segment}`;
      let folder = folders.get(path);
      if (folder === undefined) {
        folder = { kind: "folder", name: segment, path, children: [] };
        folders.set(path, folder);
        level.push(folder);
      }
      level = folder.children;
    }
    level.push({ kind: "file", name, document });
  }
  return sortTreeLevel(root, true);
}

// Folder paths that contain the given document, outermost first.
export function documentFolderPaths(relativePath: string): string[] {
  const segments = relativePath.split(TREE_SEPARATOR).slice(0, -1);
  return segments.map((_, index) => segments.slice(0, index + 1).join(TREE_SEPARATOR));
}

// Opens the first level and every folder above the selected document.
export function initialOpenFolders(documents: DocumentDetail[], selectedDocumentId: number | null): Set<string> {
  const open = new Set<string>();
  for (const node of buildDocumentTree(documents)) {
    if (node.kind === "folder") {
      open.add(node.path);
    }
  }
  const selected = documents.find((d) => d.id === selectedDocumentId);
  if (selected !== undefined) {
    for (const path of documentFolderPaths(selected.relative_path)) {
      open.add(path);
    }
  }
  return open;
}

// Maps a TOC heading to the rendered block that starts at its source line (design 03 §2).
export function blockIndexForHeading(blocks: DocumentBlock[], heading: Heading): number {
  const exact = blocks.findIndex((b) => b.kind === "heading" && b.start_line === heading.line);
  if (exact !== -1) {
    return exact;
  }
  return blocks.findIndex((b) => b.start_line <= heading.line && heading.line <= b.end_line);
}

export function headingLevel(level: number | undefined): number {
  const minLevel = 1;
  const maxLevel = 6;
  return Math.min(maxLevel, Math.max(minLevel, level ?? minLevel));
}

export const WORKTREE_REPRESENTATIVE_TEXT = "代表・検索対象";
export const WORKTREE_FALLBACK_TEXT = "選んでいた worktree が見つからないので代表を表示しています";
const WORKTREE_NO_BRANCH_TEXT = "ブランチなし";

export function worktreeLabel(worktree: WorktreeSummary): string {
  return `${worktree.name}（${worktree.head_branch ?? WORKTREE_NO_BRANCH_TEXT}）`;
}

// The switcher only appears for grouped projects (spec 003).
export function showsWorktreeSwitcher(worktrees: WorktreeSummary[]): boolean {
  return worktrees.length > 1;
}

export function worktreeCountText(project: ProjectSummary): string | null {
  return project.worktree_count > 1 ? `worktree ${project.worktree_count}` : null;
}

export const FILTER_EMPTY_TEXT = "条件に合うプロジェクトはありません";
export const FILTER_CLEAR_TEXT = "絞り込みを解除";
export const PRESET_ALL_TEXT = "すべて";

export const NO_PRESET_TAG_FILTER: PresetTagFilter = { preset: "", tags: [] };

function compareNames(a: string, b: string): number {
  const fa = a.toLowerCase();
  const fb = b.toLowerCase();
  if (fa !== fb) {
    return fa < fb ? -1 : 1;
  }
  if (a === b) {
    return 0;
  }
  return a < b ? -1 : 1;
}

// Choices come from the indexed projects; empty presets are not offered (spec 004).
export function presetTagOptions(projects: ProjectSummary[]): PresetTagOptions {
  const presets = new Set<string>();
  const tags = new Set<string>();
  for (const project of projects) {
    if (project.preset !== "") {
      presets.add(project.preset);
    }
    for (const tag of project.tech_stack) {
      tags.add(tag);
    }
  }
  return { presets: [...presets].sort(compareNames), tags: [...tags].sort(compareNames) };
}

export function isPresetTagFilterActive(filter: PresetTagFilter): boolean {
  return filter.preset !== "" || filter.tags.length > 0;
}

// Matching preset AND every selected tag; an empty filter keeps all projects.
export function matchesPresetTags(project: ProjectSummary, filter: PresetTagFilter): boolean {
  if (filter.preset !== "" && project.preset !== filter.preset) {
    return false;
  }
  return filter.tags.every((tag) => project.tech_stack.includes(tag));
}

export function applyPresetTagFilter(list: ProjectList, filter: PresetTagFilter): ProjectList {
  if (!isPresetTagFilterActive(filter)) {
    return list;
  }
  return { ...list, projects: list.projects.filter((p) => matchesPresetTags(p, filter)) } as ProjectList;
}

export function toggleTag(filter: PresetTagFilter, tag: string): PresetTagFilter {
  const tags = filter.tags.includes(tag) ? filter.tags.filter((t) => t !== tag) : [...filter.tags, tag];
  return { preset: filter.preset, tags };
}

export function originButtonText(project: ProjectSummary): string | null {
  return project.origin_label === null || project.origin_label === "" ? null : project.origin_label;
}

const UNNAMED_INITIAL = "?";

export function projectInitial(name: string): string {
  const [first] = name.trim();
  return first === undefined ? UNNAMED_INITIAL : first.toUpperCase();
}

// Total size of the remembered data: URLs, which hold one byte per character (spec 005).
export const MAX_IMAGE_STORE_BYTES = 50 * 1024 * 1024;
const IMAGE_DATA_PREFIX = "data:image/";

export function createImageStore(gateway: ImageGateway, maxBytes: number = MAX_IMAGE_STORE_BYTES): ImageStore {
  const results = new Map<number, string | null>();
  let pending = new Map<number, Promise<string | null>>();
  let storedBytes = 0;

  function remember(imageId: number, dataUrl: string | null) {
    results.set(imageId, dataUrl);
    storedBytes += dataUrl?.length ?? 0;
    for (const [oldId, old] of results) {
      if (storedBytes <= maxBytes) {
        break;
      }
      results.delete(oldId);
      storedBytes -= old?.length ?? 0;
    }
  }

  async function fetchImage(imageId: number): Promise<string | null> {
    try {
      const { data_url: dataUrl } = await gateway.getImage(imageId);
      return dataUrl?.startsWith(IMAGE_DATA_PREFIX) ? dataUrl : null;
    } catch {
      return null;
    }
  }

  return {
    peek: (imageId) => results.get(imageId),
    load(imageId) {
      const known = results.get(imageId);
      if (known !== undefined) {
        return Promise.resolve(known);
      }
      const requests = pending;
      const running = requests.get(imageId);
      if (running !== undefined) {
        return running;
      }
      const request = fetchImage(imageId).then((dataUrl) => {
        // A response that started before clear() may be outdated, so it is not remembered.
        if (requests === pending) {
          requests.delete(imageId);
          remember(imageId, dataUrl);
        }
        return dataUrl;
      });
      requests.set(imageId, request);
      return request;
    },
    clear() {
      results.clear();
      pending = new Map();
      storedBytes = 0;
    },
  };
}

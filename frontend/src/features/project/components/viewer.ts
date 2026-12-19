import {
  applyPresetTagFilter,
  buildTree,
  createImageStore,
  documentFolderPaths,
  FILTER_CLEAR_TEXT,
  FILTER_EMPTY_TEXT,
  filterProjects,
  initialOpenFolders,
  isPresetTagFilterActive,
  listNotice,
  NO_PRESET_TAG_FILTER,
  PRESET_ALL_TEXT,
  presetTagOptions,
  progressText,
  rootNotices,
  sortDocuments,
  toggleTag,
} from "../service.js";
import type {
  DocumentBlock,
  DocumentDetail,
  ImageGateway,
  ListFilter,
  ListLayout,
  PresetTagFilter,
  ProjectDetail,
  ProjectGateway,
  ProjectList,
} from "../schema.js";
import type { DocumentTaskView, MatchTarget } from "./detail.js";
import { renderProjectDetail } from "./detail.js";
import { button, el } from "../../../shared/dom.js";
import type { ImageLoading } from "./image.js";
import { createVisibilityQueue, renderProjectImage } from "./image.js";
import { renderProjectList } from "./list.js";
import type { ListPaintRecorder } from "./paint.js";
import type { ScanGateway } from "../../scan/schema.js";
import {
  SCAN_DONE_TEXT,
  SCAN_FAILED_TEXT,
  RESCAN_LABEL,
  SCAN_RUNNING_TEXT,
  scanResultLines,
} from "../../scan/service.js";
import type { SearchBox } from "../../search/components/search.js";
import type { SettingsPanel } from "../../settings/components/panel.js";
import { createSettingsPanel } from "../../settings/components/panel.js";
import type { RootEditResult, SettingsGateway } from "../../settings/schema.js";
import {
  createSearchBox,
  createSearchModal,
  installSearchShortcut,
} from "../../search/components/search.js";
import type { SearchGateway, SearchResult } from "../../search/schema.js";
import {
  blockIndexForLine,
  MATCH_DOCUMENT_MISSING_TEXT,
  MATCH_HIDDEN_TEXT,
  MATCH_LOAD_FAILED_TEXT,
} from "../../search/service.js";
import type { TaskGateway, ToggleFailure } from "../../task/schema.js";
import {
  buildToggleRequest,
  classifyToggleError,
  documentTaskControl,
  isReconcileFailure,
} from "../../task/service.js";

export interface ViewerOptions {
  gateway: ProjectGateway;
  images?: ImageGateway;
  search?: SearchGateway;
  tasks?: TaskGateway;
  scan?: ScanGateway;
  settings?: SettingsGateway;
  timeZone?: string;
  recordListPaint?: ListPaintRecorder;
  scrollToBlock?: (block: HTMLElement) => void;
}

export type JumpOutcome = { kind: "moved" } | { kind: "stale" } | { kind: "kept"; text: string };

export interface ViewerHandle {
  ready: Promise<void>;
  selectProject(id: string): Promise<void>;
  jumpTo(result: SearchResult): Promise<JumpOutcome>;
  rescan(): Promise<void>;
  settings: SettingsPanel | null;
  dispose(): void;
}

// Per-document task state that survives detail reloads until the backend confirms reconciliation.
interface DocumentTaskState {
  failure: ToggleFailure | null;
  // Last committed document shown while a replace outcome is unknown (design 02 §5).
  confirmed: DocumentDetail | null;
}

interface ViewerState {
  list: ProjectList | null;
  listError: string | null;
  filter: ListFilter;
  presetTags: PresetTagFilter;
  layout: ListLayout;
  selectedProjectId: string | null;
  detail: ProjectDetail | null;
  detailError: string | null;
  selectedDocumentId: number | null;
  // null until a folder is toggled; then kept while the same project and worktree stay open.
  openFolders: Set<string> | null;
  // Remembered only while the project stays open; "" is the representative worktree (spec 003).
  selectedWorktree: string;
  match: MatchTarget | null;
  originError: string | null;
  scanning: boolean;
  scanLines: string[];
}

const LIST_LOAD_ERROR = "プロジェクト一覧を読み込めませんでした。";
const DETAIL_LOAD_ERROR = "プロジェクトの詳細を読み込めませんでした。";
const ORIGIN_OPEN_ERROR = "origin をブラウザで開けませんでした。";

function defaultScroll(block: HTMLElement) {
  block.scrollIntoView({ block: "start" });
}

function sameFilter(a: ListFilter, b: ListFilter): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

export function mountViewer(container: HTMLElement, opts: ViewerOptions): ViewerHandle {
  const doc = container.ownerDocument;
  const scrollToBlock = opts.scrollToBlock ?? defaultScroll;
  const state: ViewerState = {
    list: null,
    listError: null,
    filter: { kind: "all" },
    presetTags: NO_PRESET_TAG_FILTER,
    layout: "cards",
    selectedProjectId: null,
    detail: null,
    detailError: null,
    selectedDocumentId: null,
    openFolders: null,
    selectedWorktree: "",
    match: null,
    originError: null,
    scanning: false,
    scanLines: [],
  };
  let detailRequest = 0;
  let jumpRequest = 0;
  const taskStates = new Map<number, DocumentTaskState>();
  const inFlight = new Set<number>();
  const disposers: (() => void)[] = [];
  const visibility = createVisibilityQueue();
  disposers.push(() => visibility.reset());
  const images: ImageLoading | undefined =
    opts.images === undefined
      ? undefined
      : { store: createImageStore(opts.images), whenVisible: visibility.whenVisible };

  const shell = el(doc, "div", "viewer");
  const toolbar = el(doc, "div", "toolbar");
  const treePane = el(doc, "nav", "pane pane-tree");
  treePane.setAttribute("aria-label", "環境ツリー");
  const mainPane = el(doc, "section", "pane pane-main");
  const panes = el(doc, "div", "panes");
  panes.append(treePane, mainPane);
  const scanProgress = el(doc, "div", "scan-progress");
  scanProgress.setAttribute("aria-hidden", "true");
  scanProgress.hidden = true;
  shell.append(scanProgress, toolbar, panes);
  container.replaceChildren(shell);

  const searchGateway = opts.search;
  if (searchGateway !== undefined) {
    const selectFrom = (box: SearchBox, onMoved: () => void) => (result: SearchResult) => {
      void jumpTo(result).then((outcome) => {
        if (outcome.kind === "kept") {
          box.setStatus(outcome.text);
        } else if (outcome.kind === "moved") {
          onMoved();
        }
      });
    };
    const bar = createSearchBox(doc, {
      className: "search-bar",
      label: "文書を検索",
      search: (query) => searchGateway.search(query),
      onSelect: (result) => selectFrom(bar, () => {})(result),
    });
    const modalBox = createSearchBox(doc, {
      className: "search-palette",
      label: "文書を検索（Ctrl+K）",
      search: (query) => searchGateway.search(query),
      onSelect: (result) => selectFrom(modalBox, () => modal.close())(result),
    });
    const modal = createSearchModal(doc, modalBox);
    toolbar.append(bar.root);
    shell.append(modal.root);
    disposers.push(installSearchShortcut(doc, () => modal.open()));
  }
  const rescanButton =
    opts.scan === undefined ? null : button(doc, "rescan-button", RESCAN_LABEL, () => void rescan());
  if (rescanButton !== null) {
    toolbar.append(rescanButton);
  }
  const settingsPanel =
    opts.settings === undefined
      ? null
      : createSettingsPanel(doc, { gateway: opts.settings, onEdited: applySettingsEdit });
  if (settingsPanel !== null) {
    toolbar.append(button(doc, "settings-button", "設定", () => void settingsPanel.open()));
    shell.append(settingsPanel.root);
  }

  function setPresetTags(filter: PresetTagFilter) {
    state.presetTags = filter;
    render();
  }

  function setFilter(filter: ListFilter) {
    state.filter = filter;
    state.originError = null;
    state.selectedProjectId = null;
    state.detail = null;
    state.detailError = null;
    state.selectedDocumentId = null;
    state.selectedWorktree = "";
    state.match = null;
    detailRequest++;
    render();
  }

  function treeItem(text: string, className: string, active: boolean, onClick: () => void) {
    const node = button(doc, `tree-item ${className}`, text, onClick);
    if (active) {
      node.classList.add("selected");
      node.setAttribute("aria-current", "true");
    }
    return node;
  }

  function renderTree() {
    const list = state.list === null ? null : applyPresetTagFilter(state.list, state.presetTags);
    const nodes: HTMLElement[] = [el(doc, "h2", "pane-title", "プロジェクト")];
    if (list === null) {
      treePane.replaceChildren(...nodes);
      return;
    }
    const all: ListFilter = { kind: "all" };
    nodes.push(
      treeItem("すべて", "tree-all", sameFilter(state.filter, all), () => setFilter(all)),
    );
    const envList = el(doc, "ul", "tree");
    for (const env of buildTree(list)) {
      const envFilter: ListFilter = { kind: "environment", environment: env.environment };
      const envItem = el(doc, "li", "tree-env");
      envItem.dataset.environment = env.environment;
      envItem.append(
        treeItem(env.label, "tree-env-label", sameFilter(state.filter, envFilter), () =>
          setFilter(envFilter),
        ),
      );
      const rootList = el(doc, "ul");
      for (const node of env.roots) {
        const rootFilter: ListFilter = { kind: "root", rootId: node.root.id };
        const rootItem = el(doc, "li", "tree-root");
        rootItem.dataset.rootId = String(node.root.id);
        const label =
          node.stateText === null
            ? node.root.display_path
            : `${node.root.display_path}（${node.stateText}）`;
        rootItem.append(
          treeItem(label, "tree-root-label", sameFilter(state.filter, rootFilter), () =>
            setFilter(rootFilter),
          ),
        );
        const projectList = el(doc, "ul");
        for (const project of node.projects) {
          const item = el(doc, "li", "tree-project");
          item.append(
            renderProjectImage(
              doc,
              "project-icon project-icon-small",
              project.name,
              project.icon_image_id,
              item,
              images,
            ),
            treeItem(project.name, "tree-project-label", project.id === state.selectedProjectId, () =>
              void selectProject(project.id),
            ),
            el(doc, "span", "tree-project-progress", progressText(project)),
          );
          item.dataset.projectId = project.id;
          projectList.append(item);
        }
        rootItem.append(projectList);
        rootList.append(rootItem);
      }
      envItem.append(rootList);
      envList.append(envItem);
    }
    nodes.push(envList);
    treePane.replaceChildren(...nodes);
  }

  function renderNotices(list: ProjectList): HTMLElement[] {
    const nodes: HTMLElement[] = [];
    if (state.scanning || state.scanLines.length > 0) {
      const box = el(doc, "div", "notice scan-status");
      box.setAttribute("role", "status");
      box.classList.toggle("is-busy", state.scanning);
      if (state.scanning) {
        const spinner = el(doc, "span", "spinner");
        spinner.setAttribute("aria-hidden", "true");
        box.append(spinner);
      }
      for (const line of state.scanning ? [SCAN_RUNNING_TEXT] : state.scanLines) {
        box.append(el(doc, "p", undefined, line));
      }
      nodes.push(box);
    }
    const notice = listNotice(list);
    if (notice.kind === "config_error") {
      nodes.push(el(doc, "p", "notice notice-error config-error", notice.text));
    } else if (notice.kind === "setup") {
      const box = el(doc, "div", "notice setup-guide");
      const example = el(doc, "pre", "config-example");
      example.append(el(doc, "code", undefined, notice.example));
      box.append(el(doc, "p", undefined, notice.text), example);
      if (settingsPanel !== null) {
        box.append(button(doc, "setup-open-settings", "設定を開く", () => void settingsPanel.open()));
      }
      nodes.push(box);
    } else if (notice.kind === "no_projects") {
      nodes.push(el(doc, "p", "notice empty-list", notice.text));
    }
    for (const rootNotice of rootNotices(list)) {
      const node = el(doc, "p", "notice notice-warn root-notice", rootNotice.text);
      node.dataset.rootId = String(rootNotice.rootId);
      nodes.push(node);
    }
    return nodes;
  }

  function layoutToggle(): HTMLElement {
    const group = el(doc, "div", "layout-toggle");
    group.setAttribute("role", "group");
    group.setAttribute("aria-label", "一覧の表示形式");
    const options: [ListLayout, string][] = [
      ["cards", "カード"],
      ["table", "テーブル"],
    ];
    for (const [layout, label] of options) {
      const node = button(doc, `layout-${layout}`, label, () => {
        state.layout = layout;
        render();
      });
      node.setAttribute("aria-pressed", String(state.layout === layout));
      group.append(node);
    }
    return group;
  }

  function presetTagBar(list: ProjectList): HTMLElement {
    const options = presetTagOptions(list.projects);
    const bar = el(doc, "div", "preset-tag-filter");
    bar.setAttribute("role", "group");
    bar.setAttribute("aria-label", "プリセットと技術タグで絞り込み");

    const presetLabel = el(doc, "label", "preset-filter-label", "プリセット");
    const select = el(doc, "select", "preset-filter");
    for (const [value, text] of [["", PRESET_ALL_TEXT], ...options.presets.map((p) => [p, p])] as const) {
      const option = el(doc, "option", undefined, text);
      option.value = value;
      option.selected = value === state.presetTags.preset;
      select.append(option);
    }
    select.addEventListener("change", () =>
      setPresetTags({ preset: select.value, tags: state.presetTags.tags }),
    );
    presetLabel.append(select);
    bar.append(presetLabel);

    if (options.tags.length > 0) {
      const tags = el(doc, "div", "tag-filter");
      tags.setAttribute("role", "group");
      tags.setAttribute("aria-label", "技術タグ");
      for (const tag of options.tags) {
        const node = button(doc, "tag-filter-option", tag, () =>
          setPresetTags(toggleTag(state.presetTags, tag)),
        );
        node.dataset.tag = tag;
        node.setAttribute("aria-pressed", String(state.presetTags.tags.includes(tag)));
        tags.append(node);
      }
      bar.append(tags);
    }
    if (isPresetTagFilterActive(state.presetTags)) {
      bar.append(button(doc, "filter-clear", FILTER_CLEAR_TEXT, () => setPresetTags(NO_PRESET_TAG_FILTER)));
    }
    return bar;
  }

  function renderMain() {
    const list = state.list;
    if (state.listError !== null) {
      mainPane.replaceChildren(el(doc, "p", "notice notice-error list-error", state.listError));
      return;
    }
    if (list === null) {
      mainPane.replaceChildren(el(doc, "p", "loading", "読み込み中…"));
      return;
    }
    const nodes = renderNotices(list);
    if (state.selectedProjectId !== null) {
      if (state.originError !== null) {
        const box = el(doc, "p", "notice notice-error origin-error", state.originError);
        box.setAttribute("role", "alert");
        nodes.push(box);
      }
      if (state.detailError !== null) {
        nodes.push(el(doc, "p", "notice notice-error detail-error", state.detailError));
      } else if (state.detail === null) {
        nodes.push(el(doc, "p", "loading", "読み込み中…"));
      } else {
        nodes.push(
          renderProjectDetail(doc, state.detail, {
            selectedDocumentId: state.selectedDocumentId,
            timeZone: opts.timeZone,
            onBack: () => setFilter(state.filter),
            onSelectDocument: (id) => {
              state.selectedDocumentId = id;
              state.match = null;
              render();
            },
            openFolders: state.openFolders,
            onToggleFolder: toggleFolder,
            onSelectWorktree: (name) => void selectWorktree(name),
            onOpenOrigin: (id) => void openOrigin(id),
            scrollToBlock,
            match: state.match,
            images,
            tasks:
              opts.tasks === undefined
                ? undefined
                : {
                    view: taskView,
                    onToggle: (document, block) => void toggleTask(document, block),
                    onReload: () => void reloadDetail(),
                    onResync: () => void rescan(),
                  },
          }),
        );
      }
      mainPane.replaceChildren(...nodes);
      return;
    }
    const narrowed = applyPresetTagFilter(list, state.presetTags);
    const projects = filterProjects(narrowed, state.filter);
    if (list.projects.length > 0) {
      nodes.push(presetTagBar(list), layoutToggle());
      if (narrowed.projects.length === 0) {
        const box = el(doc, "div", "notice filter-empty");
        box.append(
          el(doc, "p", undefined, FILTER_EMPTY_TEXT),
          button(doc, "filter-clear-empty", FILTER_CLEAR_TEXT, () => setPresetTags(NO_PRESET_TAG_FILTER)),
        );
        nodes.push(box);
      } else if (projects.length === 0) {
        nodes.push(el(doc, "p", "notice empty-filter", "この範囲にプロジェクトはありません。"));
      } else {
        nodes.push(
          renderProjectList(doc, projects, {
            layout: state.layout,
            timeZone: opts.timeZone,
            images,
            onSelect: (id) => void selectProject(id),
          }),
        );
      }
    }
    mainPane.replaceChildren(...nodes);
  }

  function syncScanIndicators() {
    scanProgress.hidden = !state.scanning;
    if (rescanButton === null) {
      return;
    }
    rescanButton.disabled = state.scanning;
    rescanButton.classList.toggle("is-busy", state.scanning);
    rescanButton.setAttribute("aria-busy", String(state.scanning));
    rescanButton.textContent = state.scanning ? SCAN_RUNNING_TEXT : RESCAN_LABEL;
  }

  function render() {
    syncScanIndicators();
    visibility.reset();
    renderTree();
    renderMain();
  }

  function taskView(document: DocumentDetail): DocumentTaskView {
    const taskState = taskStates.get(document.id);
    const failure = taskState?.failure ?? null;
    return {
      control: documentTaskControl({
        editable: document.editable,
        editReasonCode: document.edit_reason_code,
        updatePending: document.update_pending,
        outcomeUnknown: failure?.kind === "outcome_unknown",
        inFlight: inFlight.has(document.id),
        failure,
        togglingAvailable: opts.tasks !== undefined,
      }),
      failure,
    };
  }

  // Keeps reconcile failures (and the last committed view for an unknown outcome) until update_pending is false.
  function adoptDetail(detail: ProjectDetail): ProjectDetail {
    const documents = detail.documents.map((document) => {
      const taskState = taskStates.get(document.id);
      if (taskState === undefined) {
        return document;
      }
      if (taskState.failure !== null && isReconcileFailure(taskState.failure) && document.update_pending) {
        return taskState.confirmed ?? document;
      }
      taskStates.delete(document.id);
      return document;
    });
    const present = new Set(documents.map((d) => d.id));
    // Task states belong to representative documents; a read-only worktree view must not drop them.
    const showsRepresentative =
      detail.worktrees.length === 0 ||
      detail.worktrees.some((w) => w.name === detail.worktree && w.is_representative);
    for (const id of [...taskStates.keys()]) {
      if (!present.has(id) && showsRepresentative && detail.project.id === state.selectedProjectId) {
        taskStates.delete(id);
      }
    }
    return { ...detail, documents } as ProjectDetail;
  }

  async function openOrigin(id: string): Promise<void> {
    state.originError = null;
    try {
      await opts.gateway.openOrigin(id);
    } catch {
      if (state.selectedProjectId === id) {
        state.originError = ORIGIN_OPEN_ERROR;
      }
    }
    render();
  }

  // Updates the remembered folders only; the tree already flipped the DOM, so focus stays put.
  function toggleFolder(path: string, open: boolean) {
    const detail = state.detail;
    if (detail === null) {
      return;
    }
    const folders = state.openFolders ?? initialOpenFolders(detail.documents, state.selectedDocumentId);
    if (open) {
      folders.add(path);
    } else {
      folders.delete(path);
    }
    state.openFolders = folders;
  }

  async function selectProject(id: string): Promise<void> {
    const request = ++detailRequest;
    state.originError = null;
    state.selectedProjectId = id;
    state.detail = null;
    state.detailError = null;
    state.selectedDocumentId = null;
    state.openFolders = null;
    state.selectedWorktree = "";
    state.match = null;
    render();
    try {
      const detail = await opts.gateway.getProjectDetail(id, "");
      if (request !== detailRequest) {
        return;
      }
      state.detail = adoptDetail(detail);
      state.selectedDocumentId = sortDocuments(detail.documents)[0]?.id ?? null;
    } catch {
      if (request !== detailRequest) {
        return;
      }
      state.detailError = DETAIL_LOAD_ERROR;
    }
    render();
  }

  async function reloadList(): Promise<void> {
    try {
      state.list = await opts.gateway.listProjects();
      state.listError = null;
    } catch {
      state.listError = LIST_LOAD_ERROR;
    }
  }

  // Refetches the open project in the chosen worktree; the document selection is kept when it still exists.
  async function reloadDetail(): Promise<void> {
    const id = state.selectedProjectId;
    if (id === null) {
      return;
    }
    const request = ++detailRequest;
    const previousPath =
      state.detail?.documents.find((d) => d.id === state.selectedDocumentId)?.relative_path ?? null;
    try {
      const detail = await opts.gateway.getProjectDetail(id, state.selectedWorktree);
      if (request !== detailRequest) {
        return;
      }
      if (detail.worktree_fallback) {
        state.selectedWorktree = "";
      }
      state.detail = adoptDetail(detail);
      state.detailError = null;
      if (!state.detail.documents.some((d) => d.id === state.selectedDocumentId)) {
        const samePath = state.detail.documents.find((d) => d.relative_path === previousPath);
        state.selectedDocumentId = samePath?.id ?? sortDocuments(state.detail.documents)[0]?.id ?? null;
        state.match = null;
      }
    } catch {
      if (request !== detailRequest) {
        return;
      }
      state.detailError = DETAIL_LOAD_ERROR;
    }
    render();
  }

  async function selectWorktree(name: string): Promise<void> {
    if (state.selectedProjectId === null || state.detail?.worktree === name) {
      return;
    }
    state.selectedWorktree = name;
    state.match = null;
    state.openFolders = null;
    await reloadDetail();
  }

  async function toggleTask(document: DocumentDetail, block: DocumentBlock): Promise<void> {
    const gateway = opts.tasks;
    if (gateway === undefined || inFlight.has(document.id) || taskView(document).control.checksDisabled) {
      return;
    }
    const markerOffset = block.marker_offset ?? null;
    if (markerOffset === null) {
      return;
    }
    const request = buildToggleRequest(
      {
        documentId: document.id,
        revision: document.revision,
        markerOffset,
        done: block.done !== true,
      },
      block.document_id,
      markerOffset,
    );
    if (request === null) {
      return;
    }
    const projectId = state.selectedProjectId;
    inFlight.add(document.id);
    taskStates.delete(document.id);
    render();
    let refresh = true;
    try {
      await gateway.toggleTask(request);
    } catch (error) {
      const failure = classifyToggleError(error);
      taskStates.set(document.id, {
        failure,
        confirmed: failure.kind === "outcome_unknown" ? document : null,
      });
      refresh = isReconcileFailure(failure);
    } finally {
      inFlight.delete(document.id);
    }
    if (refresh && projectId === state.selectedProjectId) {
      await reloadList();
      await reloadDetail();
      return;
    }
    render();
  }

  async function jumpTo(result: SearchResult): Promise<JumpOutcome> {
    const request = ++jumpRequest;
    const baseline = detailRequest;
    let detail: ProjectDetail;
    const current = state.detail;
    if (
      current !== null &&
      current.project.id === result.project_id &&
      current.documents.some((d) => d.id === result.document_id)
    ) {
      detail = current;
    } else {
      try {
        detail = adoptDetail(await opts.gateway.getProjectDetail(result.project_id, ""));
      } catch {
        if (request !== jumpRequest || baseline !== detailRequest) {
          return { kind: "stale" };
        }
        return { kind: "kept", text: MATCH_LOAD_FAILED_TEXT };
      }
    }
    if (request !== jumpRequest || baseline !== detailRequest) {
      return { kind: "stale" };
    }
    const document = detail.documents.find((d) => d.id === result.document_id);
    if (document === undefined) {
      return { kind: "kept", text: MATCH_DOCUMENT_MISSING_TEXT };
    }
    const blockIndex = blockIndexForLine(document.blocks, result.match_line);
    if (blockIndex === -1) {
      return { kind: "kept", text: MATCH_HIDDEN_TEXT };
    }
    detailRequest++;
    if (state.selectedProjectId !== result.project_id) {
      state.selectedWorktree = "";
      state.openFolders = null;
    }
    for (const path of documentFolderPaths(document.relative_path)) {
      state.openFolders?.add(path);
    }
    state.selectedProjectId = result.project_id;
    state.detail = detail;
    state.detailError = null;
    state.selectedDocumentId = document.id;
    state.match = { documentId: document.id, blockIndex };
    render();
    const target = mainPane.querySelector<HTMLElement>(
      `.document-view[data-document-id="${document.id}"] .doc-block[data-block-index="${blockIndex}"]`,
    );
    if (target !== null) {
      scrollToBlock(target);
    }
    return { kind: "moved" };
  }

  async function rescan(): Promise<void> {
    const gateway = opts.scan;
    if (gateway === undefined || state.scanning) {
      return;
    }
    state.scanning = true;
    render();
    try {
      const result = await gateway.triggerScan();
      const lines = scanResultLines(result);
      state.scanLines = lines.length === 0 ? [SCAN_DONE_TEXT] : lines;
    } catch {
      state.scanLines = [SCAN_FAILED_TEXT];
    }
    state.scanning = false;
    images?.store.clear();
    await reloadList();
    if (state.selectedProjectId !== null) {
      await reloadDetail();
      return;
    }
    render();
  }

  // The settings save already ran or joined the rescan; only reflect its outcome.
  async function applySettingsEdit(result: RootEditResult): Promise<void> {
    if (result.scan !== null) {
      const lines = scanResultLines(result.scan);
      state.scanLines = lines.length === 0 ? [SCAN_DONE_TEXT] : lines;
    } else {
      state.scanLines = [SCAN_FAILED_TEXT];
    }
    images?.store.clear();
    await reloadList();
    if (state.selectedProjectId !== null) {
      await reloadDetail();
      return;
    }
    render();
  }

  async function load(): Promise<void> {
    render();
    try {
      state.list = await opts.gateway.listProjects();
    } catch {
      state.listError = LIST_LOAD_ERROR;
      render();
      return;
    }
    render();
    opts.recordListPaint?.(state.list.projects.length);
  }

  function dispose() {
    for (const dispose of disposers.splice(0)) {
      dispose();
    }
  }

  return { ready: load(), selectProject, jumpTo, rescan, settings: settingsPanel, dispose };
}

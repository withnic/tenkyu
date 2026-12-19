import {
  blockIndexForHeading,
  environmentLabel,
  formatTimestamp,
  gitView,
  headingLevel,
  initialOpenFolders,
  originButtonText,
  progressText,
  scanStateText,
  showsWorktreeSwitcher,
  sortDocuments,
  statusText,
  summaryText,
  WORKTREE_FALLBACK_TEXT,
  WORKTREE_REPRESENTATIVE_TEXT,
  worktreeLabel,
} from "../service.js";
import type { DocumentBlock, DocumentDetail, ProjectDetail } from "../schema.js";
import { button, el } from "../../../shared/dom.js";
import type { ImageLoading } from "./image.js";
import { renderDocumentImage } from "./image.js";
import { renderDocumentTree } from "./tree.js";
import type { DocumentTaskControl, ToggleFailure } from "../../task/schema.js";

export interface DocumentTaskView {
  control: DocumentTaskControl;
  failure: ToggleFailure | null;
}

export interface DetailTaskOptions {
  view: (document: DocumentDetail) => DocumentTaskView;
  onToggle: (document: DocumentDetail, block: DocumentBlock) => void;
  onReload: () => void;
  onResync: () => void;
}

export interface MatchTarget {
  documentId: number;
  blockIndex: number;
}

export interface DetailRenderOptions {
  selectedDocumentId: number | null;
  timeZone?: string;
  onBack: () => void;
  onSelectDocument: (documentId: number) => void;
  // null/undefined opens the first level and the selected document's folders.
  openFolders?: ReadonlySet<string> | null;
  onToggleFolder?: (path: string, open: boolean) => void;
  onSelectWorktree?: (name: string) => void;
  // Asks Go to open the stored origin; no URL leaves the client (ADR-013).
  onOpenOrigin?: (projectId: string) => void;
  scrollToBlock: (block: HTMLElement) => void;
  tasks?: DetailTaskOptions;
  match?: MatchTarget | null;
  images?: ImageLoading;
}

function renderOverview(doc: Document, detail: ProjectDetail, opts: DetailRenderOptions) {
  const project = detail.project;
  const section = el(doc, "section", "project-overview");
  const header = el(doc, "header", "overview-header");
  header.append(
    button(doc, "back-button", "← 一覧", opts.onBack),
    el(doc, "h2", "project-name", project.name),
    el(doc, "span", "badge project-env", environmentLabel(project.environment)),
  );
  const rootState = scanStateText(project.root_scan_state);
  if (rootState !== null) {
    header.append(el(doc, "span", "badge badge-warn root-state", rootState));
  }
  section.append(header, el(doc, "p", "project-summary", summaryText(project)));

  const tags = el(doc, "ul", "tags project-tech");
  for (const tag of project.tech_stack) {
    tags.append(el(doc, "li", "tag", tag));
  }
  section.append(tags);

  const facts = el(doc, "dl", "facts");
  const add = (label: string, value: string, className: string) => {
    facts.append(el(doc, "dt", undefined, label), el(doc, "dd", className, value));
  };
  add("最終更新", formatTimestamp(project.last_updated_at, opts.timeZone), "project-updated");
  const view = gitView(project, opts.timeZone);
  if (view.kind === "missing") {
    add("Git", view.text, "git-missing");
  } else {
    add("ブランチ", view.branchText, "git-branch");
    add("最終コミット", view.committedAtText, "git-date");
    add("件名", view.subjectText, "git-subject");
  }
  add("進捗", progressText(project), "project-progress");
  add("状態", statusText(project.status), "project-status");
  if (project.preset !== "") {
    add("プリセット", project.preset, "project-preset");
  }
  const originText = originButtonText(project);
  if (originText !== null) {
    const value = el(doc, "dd", "project-origin");
    const open = button(doc, "origin-button", originText, () => opts.onOpenOrigin?.(project.id));
    open.title = "既定のブラウザで開く";
    value.append(open);
    facts.append(el(doc, "dt", undefined, "origin"), value);
  }
  section.append(facts);
  return section;
}

function renderWorktreeSwitcher(doc: Document, detail: ProjectDetail, opts: DetailRenderOptions) {
  const nav = el(doc, "nav", "worktree-switcher");
  nav.setAttribute("aria-label", "worktree");
  const list = el(doc, "ul", "worktree-list");
  for (const worktree of detail.worktrees) {
    const entry = button(doc, "worktree-entry", "", () => opts.onSelectWorktree?.(worktree.name));
    entry.dataset.worktree = worktree.name;
    entry.append(
      el(doc, "span", "worktree-label", worktreeLabel(worktree)),
      el(doc, "span", "worktree-progress", progressText(worktree)),
    );
    if (worktree.is_representative) {
      entry.append(el(doc, "span", "badge worktree-representative", WORKTREE_REPRESENTATIVE_TEXT));
    }
    if (worktree.name === detail.worktree) {
      entry.classList.add("selected");
      entry.setAttribute("aria-current", "true");
    }
    const item = el(doc, "li");
    item.append(entry);
    list.append(item);
  }
  nav.append(list);
  return nav;
}

function renderBlock(
  doc: Document,
  block: DocumentBlock,
  onTask: ((block: DocumentBlock) => void) | null,
  images: ImageLoading | undefined,
): HTMLElement {
  switch (block.kind) {
    case "heading": {
      const tag = `h${headingLevel(block.level)}` as "h1";
      return el(doc, tag, "doc-heading", block.text);
    }
    case "list_item":
      return el(doc, "p", "doc-list-item", block.text);
    case "code": {
      const pre = el(doc, "pre", "doc-code");
      pre.append(el(doc, "code", undefined, block.text));
      return pre;
    }
    case "image":
      return renderDocumentImage(doc, block.text, block.image_id, images);
    case "task": {
      const label = el(doc, "label", "doc-task");
      const box = el(doc, "input");
      box.type = "checkbox";
      box.checked = block.done === true;
      box.disabled = onTask === null || block.marker_offset === null || block.marker_offset === undefined;
      if (block.marker_offset !== null && block.marker_offset !== undefined) {
        box.dataset.markerOffset = String(block.marker_offset);
      }
      if (onTask !== null) {
        box.addEventListener("click", (event) => {
          // The checkbox mirrors the committed index; it changes only after the next detail load.
          event.preventDefault();
          if (!box.disabled) {
            onTask(block);
          }
        });
      }
      label.append(box, el(doc, "span", "doc-task-label", block.text));
      return label;
    }
    default:
      return el(doc, "p", "doc-paragraph", block.text);
  }
}

function renderTaskNotices(doc: Document, view: DocumentTaskView, tasks: DetailTaskOptions) {
  const nodes: HTMLElement[] = [];
  if (view.control.readOnlyText !== null) {
    nodes.push(el(doc, "p", "notice notice-warn read-only", view.control.readOnlyText));
  }
  const failure = view.failure;
  if (failure !== null) {
    const box = el(doc, "div", "notice notice-error task-failure");
    box.dataset.kind = failure.kind;
    box.setAttribute("role", "alert");
    box.append(el(doc, "span", "task-failure-text", failure.text));
    if (failure.action === "reload") {
      box.append(button(doc, "reload-button", "再読み込み", tasks.onReload));
    } else if (failure.action === "resync") {
      box.append(button(doc, "resync-button", "再同期", tasks.onResync));
    }
    nodes.push(box);
  }
  const pendingText = view.control.pendingText;
  if (pendingText !== null && pendingText !== failure?.text) {
    const box = el(doc, "div", "notice notice-warn update-pending");
    box.append(
      el(doc, "span", "update-pending-text", pendingText),
      button(doc, "resync-button", "再同期", tasks.onResync),
    );
    nodes.push(box);
  }
  return nodes;
}

function renderDocument(doc: Document, document: DocumentDetail, opts: DetailRenderOptions) {
  const wrapper = el(doc, "div", "document-view");
  wrapper.dataset.documentId = String(document.id);

  const tasks = opts.tasks;
  const view = tasks?.view(document) ?? null;
  const onTask =
    tasks !== undefined && view !== null && !view.control.checksDisabled
      ? (block: DocumentBlock) => tasks.onToggle(document, block)
      : null;
  if (view !== null) {
    wrapper.dataset.checksDisabled = String(view.control.checksDisabled);
  }

  const body = el(doc, "article", "document-body");
  const rendered: HTMLElement[] = document.blocks.map((block, index) => {
    const node = renderBlock(doc, block, onTask, opts.images);
    node.classList.add("doc-block");
    node.dataset.blockIndex = String(index);
    node.dataset.startLine = String(block.start_line);
    node.dataset.endLine = String(block.end_line);
    if (opts.match?.documentId === document.id && opts.match.blockIndex === index) {
      node.classList.add("match-line");
    }
    return node;
  });
  body.append(...rendered);

  const toc = el(doc, "nav", "document-toc");
  toc.setAttribute("aria-label", "目次");
  toc.append(el(doc, "h3", undefined, "目次"));
  if (document.headings.length === 0) {
    toc.append(el(doc, "p", "empty", "見出しなし"));
  }
  const list = el(doc, "ol", "toc-list");
  for (const heading of document.headings) {
    const item = el(doc, "li", `toc-level-${headingLevel(heading.level)}`);
    const index = blockIndexForHeading(document.blocks, heading);
    const link = button(doc, "toc-entry", heading.text, () => {
      const target = rendered[index];
      if (target !== undefined) {
        opts.scrollToBlock(target);
      }
    });
    link.dataset.line = String(heading.line);
    link.disabled = index === -1;
    item.append(link);
    list.append(item);
  }
  toc.append(list);

  if (tasks !== undefined && view !== null) {
    wrapper.append(...renderTaskNotices(doc, view, tasks));
  }
  wrapper.append(toc, body);
  return wrapper;
}

export function renderProjectDetail(
  doc: Document,
  detail: ProjectDetail,
  opts: DetailRenderOptions,
): HTMLElement {
  const root = el(doc, "div", "project-detail");
  root.dataset.projectId = detail.project.id;
  root.append(renderOverview(doc, detail, opts));
  if (showsWorktreeSwitcher(detail.worktrees)) {
    root.append(renderWorktreeSwitcher(doc, detail, opts));
  }
  if (detail.worktree_fallback) {
    root.append(el(doc, "p", "notice notice-warn worktree-fallback", WORKTREE_FALLBACK_TEXT));
  }

  const documents = sortDocuments(detail.documents);
  const area = el(doc, "div", "document-area");
  const docs = el(doc, "section", "documents");
  docs.append(el(doc, "h3", undefined, "文書"));
  if (documents.length === 0) {
    docs.append(el(doc, "p", "empty", "索引済みの文書はありません"));
  }
  docs.append(
    renderDocumentTree(doc, documents, {
      selectedDocumentId: opts.selectedDocumentId,
      openFolders: opts.openFolders ?? initialOpenFolders(documents, opts.selectedDocumentId),
      onSelectDocument: opts.onSelectDocument,
      onToggleFolder: (path, open) => opts.onToggleFolder?.(path, open),
    }),
  );
  area.append(docs);

  const selected = documents.find((d) => d.id === opts.selectedDocumentId);
  if (selected !== undefined) {
    area.append(renderDocument(doc, selected, opts));
  }
  root.append(area);
  return root;
}

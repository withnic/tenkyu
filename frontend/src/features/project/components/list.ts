import {
  environmentLabel,
  formatTimestamp,
  gitView,
  progressText,
  scanStateText,
  statusText,
  summaryText,
  techStackText,
  worktreeCountText,
} from "../service.js";
import type { ListLayout, ProjectSummary } from "../schema.js";
import { el } from "../../../shared/dom.js";
import type { ImageLoading } from "./image.js";
import { renderProjectImage } from "./image.js";

const PROGRESS_MAX_PERCENT = 100;

export interface ListRenderOptions {
  layout: ListLayout;
  timeZone?: string;
  images?: ImageLoading;
  onSelect: (projectId: string) => void;
}

function gitCells(doc: Document, project: ProjectSummary, timeZone?: string): HTMLElement[] {
  const view = gitView(project, timeZone);
  if (view.kind === "missing") {
    const cell = el(doc, "td", "git-missing", view.text);
    cell.colSpan = 3;
    return [cell];
  }
  return [
    el(doc, "td", "git-branch", view.branchText),
    el(doc, "td", "git-date", view.committedAtText),
    el(doc, "td", "git-subject", view.subjectText),
  ];
}

function renderTable(doc: Document, projects: ProjectSummary[], opts: ListRenderOptions) {
  const table = el(doc, "table", "project-table");
  const head = el(doc, "thead");
  const headRow = el(doc, "tr");
  for (const title of [
    "名前",
    "環境",
    "概要",
    "技術",
    "最終更新",
    "ブランチ",
    "最終コミット",
    "件名",
    "進捗",
    "状態",
  ]) {
    headRow.append(el(doc, "th", undefined, title));
  }
  head.append(headRow);
  const body = el(doc, "tbody");
  for (const project of projects) {
    const row = el(doc, "tr", "project-row");
    row.dataset.projectId = project.id;
    row.tabIndex = 0;
    row.addEventListener("click", () => opts.onSelect(project.id));
    row.addEventListener("keydown", (event) => {
      if (event.key === "Enter") {
        opts.onSelect(project.id);
      }
    });
    const rootState = scanStateText(project.root_scan_state);
    const nameCell = el(doc, "td");
    nameCell.append(
      renderProjectImage(
        doc,
        "project-icon project-icon-small",
        project.name,
        project.icon_image_id,
        row,
        opts.images,
      ),
      el(doc, "span", "project-name", project.name),
    );
    const countText = worktreeCountText(project);
    if (countText !== null) {
      nameCell.append(el(doc, "span", "badge worktree-count", countText));
    }
    row.append(
      nameCell,
      el(
        doc,
        "td",
        "project-env",
        rootState === null
          ? environmentLabel(project.environment)
          : `${environmentLabel(project.environment)}（${rootState}）`,
      ),
      el(doc, "td", "project-summary", summaryText(project)),
      el(doc, "td", "project-tech", techStackText(project)),
      el(doc, "td", "project-updated", formatTimestamp(project.last_updated_at, opts.timeZone)),
      ...gitCells(doc, project, opts.timeZone),
      el(doc, "td", "project-progress", progressText(project)),
      el(doc, "td", "project-status", statusText(project.status)),
    );
    body.append(row);
  }
  table.append(head, body);
  return table;
}

function field(doc: Document, label: string, value: string, className: string) {
  const row = el(doc, "div", `field ${className}`);
  row.append(el(doc, "span", "field-label", label), el(doc, "span", "field-value", value));
  return row;
}

function cardMarks(doc: Document, project: ProjectSummary): HTMLElement {
  const marks = el(doc, "div", "card-marks");
  const status = el(doc, "span", "badge project-status", statusText(project.status));
  status.dataset.status = project.status;
  marks.append(el(doc, "span", "badge project-env", environmentLabel(project.environment)), status);
  const rootState = scanStateText(project.root_scan_state);
  if (rootState !== null && rootState !== status.textContent) {
    marks.append(el(doc, "span", "badge badge-warn root-state", rootState));
  }
  const countText = worktreeCountText(project);
  if (countText !== null) {
    marks.append(el(doc, "span", "badge worktree-count", countText));
  }
  return marks;
}

function cardChips(doc: Document, project: ProjectSummary): HTMLElement {
  const chips = el(doc, "ul", "tags project-tech");
  if (project.preset !== "") {
    chips.append(el(doc, "li", "tag project-preset", project.preset));
  }
  for (const tag of project.tech_stack) {
    chips.append(el(doc, "li", "tag", tag));
  }
  return chips;
}

function cardProgress(doc: Document, project: ProjectSummary): HTMLElement {
  const box = el(doc, "div", "project-progress");
  box.append(el(doc, "span", "field-value", progressText(project)));
  if (project.progress_percent !== null) {
    const bar = el(doc, "progress", "progress-bar");
    bar.max = PROGRESS_MAX_PERCENT;
    bar.value = project.progress_percent;
    bar.setAttribute("aria-label", "進捗");
    box.append(bar);
  }
  return box;
}

function cardFacts(doc: Document, project: ProjectSummary, timeZone?: string): HTMLElement {
  const facts = el(doc, "div", "card-facts");
  facts.append(
    field(doc, "最終更新", formatTimestamp(project.last_updated_at, timeZone), "project-updated"),
  );
  const view = gitView(project, timeZone);
  if (view.kind === "missing") {
    facts.append(field(doc, "Git", view.text, "git-missing"));
  } else {
    facts.append(
      field(doc, "ブランチ", view.branchText, "git-branch"),
      field(doc, "最終コミット", view.committedAtText, "git-date"),
      field(doc, "件名", view.subjectText, "git-subject"),
    );
  }
  return facts;
}

function renderCard(doc: Document, project: ProjectSummary, opts: ListRenderOptions) {
  const card = el(doc, "article", "project-card");
  card.dataset.projectId = project.id;
  card.tabIndex = 0;
  card.addEventListener("click", () => opts.onSelect(project.id));
  card.addEventListener("keydown", (event) => {
    if (event.key === "Enter") {
      opts.onSelect(project.id);
    }
  });
  const header = el(doc, "header", "card-header");
  header.append(
    renderProjectImage(doc, "project-icon", project.name, project.icon_image_id, card, opts.images),
    el(doc, "h3", "project-name", project.name),
  );
  const body = el(doc, "div", "card-body");
  body.append(
    header,
    cardMarks(doc, project),
    el(doc, "p", "project-summary", summaryText(project)),
    cardChips(doc, project),
    cardProgress(doc, project),
    cardFacts(doc, project, opts.timeZone),
  );
  card.append(
    renderProjectImage(doc, "card-banner", project.name, project.banner_image_id, card, opts.images),
    body,
  );
  return card;
}

export function renderProjectList(
  doc: Document,
  projects: ProjectSummary[],
  opts: ListRenderOptions,
): HTMLElement {
  if (opts.layout === "table") {
    return renderTable(doc, projects, opts);
  }
  const grid = el(doc, "div", "project-cards");
  for (const project of projects) {
    grid.append(renderCard(doc, project, opts));
  }
  return grid;
}

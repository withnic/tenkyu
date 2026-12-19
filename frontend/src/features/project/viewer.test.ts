// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as bindings from "../../../bindings/tenkyu/internal/presentation/projectservice.js";
import { createProjectGateway } from "./repository.js";
import type { ProjectDetail, ProjectList } from "./schema.js";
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
  ProjectStatus,
  root,
  ScanState,
  WIN_ROOT_ID,
  WSL_ROOT_ID,
} from "./testing/fixtures.js";
import { createListPaintRecorder, LIST_DOM_APPLIED_MARK, LIST_FRAME_MARK } from "./components/paint.js";
import { mountViewer } from "./components/viewer.js";

vi.mock("../../../bindings/tenkyu/internal/presentation/projectservice.js", () => ({
  ListProjects: vi.fn(),
  GetProjectDetail: vi.fn(),
  ToggleTask: vi.fn(),
}));

const listProjects = vi.mocked(bindings.ListProjects);
const getProjectDetail = vi.mocked(bindings.GetProjectDetail);

const winProject = project({ id: "1".repeat(32), name: "alpha" });
const winProject2 = project({ id: "2".repeat(32), name: "beta", status: ProjectStatus.ProjectStatusIdle });
const wslProject = project({
  id: "3".repeat(32),
  name: "gamma",
  root_id: WSL_ROOT_ID,
  root_path: "\\\\wsl.localhost\\Ubuntu\\home\\dev",
  environment: Environment.EnvironmentWSL2,
  root_scan_state: ScanState.ScanStatePartial,
  git_missing_reason: GitMissingReason.GitMissingWSL,
  git_branch: null,
  last_commit_at: null,
  last_commit_msg: null,
});

const fixtureList: ProjectList = list({
  roots: [
    root({ id: WIN_ROOT_ID }),
    root({
      id: WSL_ROOT_ID,
      display_path: "\\\\wsl.localhost\\Ubuntu\\home\\dev",
      environment: Environment.EnvironmentWSL2,
      scan_state: ScanState.ScanStatePartial,
    }),
  ],
  projects: [winProject2, wslProject, winProject],
});

const gammaDetail: ProjectDetail = projectDetail(wslProject, [
  documentDetail({
    id: 21,
    project_id: wslProject.id,
    relative_path: "docs/specs/001.md",
    headings: [heading(0, 1, "仕様", 1), heading(1, 2, "進捗表", 5)],
    blocks: [
      block(DocumentBlockKind.BlockKindHeading, "仕様", 1, 1, { level: 1 }),
      block(DocumentBlockKind.BlockKindParagraph, "仕様の本文", 3, 3),
      block(DocumentBlockKind.BlockKindHeading, "進捗表", 5, 5, { level: 2 }),
      block(DocumentBlockKind.BlockKindTask, "開発進捗表を作る", 7, 7, {
        document_id: 21,
        done: true,
        marker_offset: 40,
      }),
    ],
  }),
  documentDetail({
    id: 20,
    project_id: wslProject.id,
    relative_path: "README.md",
    headings: [heading(0, 1, "gamma", 1)],
    blocks: [block(DocumentBlockKind.BlockKindHeading, "gamma", 1, 1, { level: 1 })],
  }),
]);

// Generated bindings return CancellablePromise; a plain Promise is enough for these calls.
function promiseOf<T>(value: T): never {
  return Promise.resolve(value) as never;
}

function click(node: Element | null | undefined) {
  if (!(node instanceof HTMLElement)) {
    throw new Error("missing clickable element");
  }
  node.click();
}

function byText(container: ParentNode, selector: string, text: string): HTMLElement | null {
  for (const node of container.querySelectorAll<HTMLElement>(selector)) {
    if (node.textContent === text) {
      return node;
    }
  }
  return null;
}

async function settle() {
  await new Promise((resolve) => setTimeout(resolve, 0));
}

describe("T-VIEW-02 viewer with generated bindings", () => {
  let container: HTMLElement;

  beforeEach(() => {
    container = document.createElement("div");
    document.body.append(container);
    listProjects.mockReturnValue(promiseOf(fixtureList));
    getProjectDetail.mockImplementation(
      (id: string) => promiseOf(id === wslProject.id ? gammaDetail : projectDetail(winProject, [])),
    );
  });

  afterEach(() => {
    container.remove();
    vi.clearAllMocks();
  });

  it("walks environment → project → document → TOC and switches layouts", async () => {
    const scrolled: HTMLElement[] = [];
    const handle = mountViewer(container, {
      gateway: createProjectGateway(),
      timeZone: "UTC",
      scrollToBlock: (node) => scrolled.push(node),
    });
    await handle.ready;
    expect(listProjects).toHaveBeenCalledTimes(1);

    const tree = container.querySelector(".pane-tree");
    expect([...(tree?.querySelectorAll(".tree-env-label") ?? [])].map((n) => n.textContent)).toEqual([
      "Windows",
      "WSL2",
    ]);
    expect(container.querySelector(".root-notice")?.textContent).toContain("走査の一部に失敗");
    expect(container.querySelectorAll(".project-card")).toHaveLength(3);

    click(byText(container, ".tree-env-label", "WSL2"));
    const cards = container.querySelectorAll<HTMLElement>(".project-card");
    expect(cards).toHaveLength(1);
    expect(cards[0]?.dataset.projectId).toBe(wslProject.id);
    expect(cards[0]?.querySelector(".git-missing")?.textContent).toContain("WSL のため Git 情報なし");

    click(container.querySelector(".layout-table"));
    expect(container.querySelector(".project-cards")).toBeNull();
    const rows = container.querySelectorAll<HTMLElement>(".project-row");
    expect(rows).toHaveLength(1);
    expect(rows[0]?.querySelector(".git-missing")?.textContent).toContain("WSL のため Git 情報なし");

    click(byText(container, ".tree-env-label", "Windows"));
    expect(
      [...container.querySelectorAll(".project-row .project-name")].map((n) => n.textContent),
    ).toEqual(["alpha", "beta"]);
    click(container.querySelector(".layout-cards"));
    expect(container.querySelectorAll(".project-card")).toHaveLength(2);

    click(byText(container, ".tree-project-label", "gamma"));
    await settle();
    expect(getProjectDetail).toHaveBeenCalledWith(wslProject.id, "");
    const detail = container.querySelector<HTMLElement>(".project-detail");
    expect(detail?.dataset.projectId).toBe(wslProject.id);
    expect(detail?.querySelector(".git-missing")?.textContent).toContain("WSL のため Git 情報なし");

    const docEntries = [...container.querySelectorAll<HTMLElement>(".document-entry")];
    expect(docEntries.map((n) => n.dataset.path)).toEqual(["README.md", "docs/specs/001.md"]);
    expect(docEntries.map((n) => n.textContent)).toEqual(["README.md", "001.md"]);
    expect(container.querySelector<HTMLElement>(".document-view")?.dataset.documentId).toBe("20");

    click(container.querySelector('.document-entry[data-path="docs/specs/001.md"]'));
    const view = container.querySelector<HTMLElement>(".document-view");
    expect(view?.dataset.documentId).toBe("21");
    expect(
      [...(view?.querySelectorAll(".toc-entry") ?? [])].map((n) => n.textContent),
    ).toEqual(["仕様", "進捗表"]);
    const task = view?.querySelector<HTMLInputElement>(".doc-task input");
    expect(task?.checked).toBe(true);
    expect(task?.disabled).toBe(true);

    click(byText(container, ".toc-entry", "進捗表"));
    expect(scrolled).toHaveLength(1);
    expect(scrolled[0]?.textContent).toBe("進捗表");
    expect(scrolled[0]?.dataset.startLine).toBe("5");

    click(container.querySelector(".back-button"));
    expect(container.querySelector(".project-detail")).toBeNull();
    expect(container.querySelectorAll(".project-card")).toHaveLength(2);
  });

  it("ignores a detail response that arrives after another project is selected", async () => {
    let releaseFirst: (value: ProjectDetail) => void = () => {};
    getProjectDetail.mockImplementationOnce(
      () =>
        new Promise<ProjectDetail>((resolve) => {
          releaseFirst = resolve;
        }) as never,
    );
    const handle = mountViewer(container, { gateway: createProjectGateway(), timeZone: "UTC" });
    await handle.ready;
    const first = handle.selectProject(winProject.id);
    await handle.selectProject(wslProject.id);
    releaseFirst(projectDetail(winProject, []));
    await first;
    expect(container.querySelector<HTMLElement>(".project-detail")?.dataset.projectId).toBe(
      wslProject.id,
    );
  });

  it("shows the setup guide, empty list and load failures", async () => {
    listProjects.mockReturnValueOnce(promiseOf(list()));
    await mountViewer(container, { gateway: createProjectGateway() }).ready;
    expect(container.querySelector(".setup-guide")?.textContent).toContain("config.jsonc");
    expect(container.querySelector(".layout-toggle")).toBeNull();

    listProjects.mockReturnValueOnce(promiseOf(list({ roots: [root()] })));
    await mountViewer(container, { gateway: createProjectGateway() }).ready;
    expect(container.querySelector(".empty-list")?.textContent).toContain(".reifu.jsonc");

    listProjects.mockReturnValueOnce(Promise.reject(new Error("boom")) as never);
    await mountViewer(container, { gateway: createProjectGateway() }).ready;
    expect(container.querySelector(".list-error")?.textContent).toContain("読み込めません");
  });

  it("marks the first indexed list DOM update and the following frame for M-PAINT", async () => {
    const marks: { name: string; projects: number; listInDom: boolean }[] = [];
    const frames: (() => void)[] = [];
    const recorder = createListPaintRecorder({
      mark: (name, options) =>
        marks.push({
          name,
          projects: options.detail.projects,
          listInDom: container.querySelector(".project-cards") !== null,
        }),
      requestAnimationFrame: (callback) => frames.push(callback),
    });
    await mountViewer(container, { gateway: createProjectGateway(), recordListPaint: recorder })
      .ready;
    expect(marks).toEqual([{ name: LIST_DOM_APPLIED_MARK, projects: 3, listInDom: true }]);
    frames.shift()?.();
    expect(marks).toHaveLength(1);
    frames.shift()?.();
    expect(marks.map((m) => m.name)).toEqual([LIST_DOM_APPLIED_MARK, LIST_FRAME_MARK]);

    await mountViewer(container, { gateway: createProjectGateway(), recordListPaint: recorder })
      .ready;
    expect(marks).toHaveLength(2);
  });
});

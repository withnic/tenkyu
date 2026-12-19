// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as projectBindings from "../../../bindings/tenkyu/internal/presentation/projectservice.js";
import * as scanBindings from "../../../bindings/tenkyu/internal/presentation/scanservice.js";
import * as searchBindings from "../../../bindings/tenkyu/internal/presentation/searchservice.js";
import { SearchResponse } from "../../../bindings/tenkyu/internal/features/search/models.js";
import { ToggleResult } from "../../../bindings/tenkyu/internal/features/task/models.js";
import { TriggerScanResult } from "../../../bindings/tenkyu/internal/presentation/models.js";
import { mountViewer, type ViewerHandle } from "../project/components/viewer.js";
import { createProjectGateway } from "../project/repository.js";
import type { ProjectDetail } from "../project/schema.js";
import { createScanGateway } from "../scan/repository.js";
import { createTaskGateway } from "../task/repository.js";
import { CONFLICT_TEXT } from "../task/service.js";
import {
  click,
  fixtureList,
  flush,
  GAMMA_DOC,
  GAMMA_ID,
  gamma,
  gammaDetail,
  ipcError,
  REV_A,
  REV_B,
  result,
  TASK_OFFSET,
  taskBox,
  typeInto,
} from "../task/testing/harness.js";
import type { IpcSample } from "../../shared/ipcTiming.js";
import { createSearchGateway } from "./repository.js";
import { MATCH_HIDDEN_TEXT } from "./service.js";

vi.mock("../../../bindings/tenkyu/internal/presentation/projectservice.js", () => ({
  ListProjects: vi.fn(),
  GetProjectDetail: vi.fn(),
  ToggleTask: vi.fn(),
}));
vi.mock("../../../bindings/tenkyu/internal/presentation/searchservice.js", () => ({
  Search: vi.fn(),
}));
vi.mock("../../../bindings/tenkyu/internal/presentation/scanservice.js", () => ({
  TriggerScan: vi.fn(),
}));

const listProjects = vi.mocked(projectBindings.ListProjects);
const getProjectDetail = vi.mocked(projectBindings.GetProjectDetail);
const toggleTask = vi.mocked(projectBindings.ToggleTask);
const search = vi.mocked(searchBindings.Search);
const triggerScan = vi.mocked(scanBindings.TriggerScan);

// Generated bindings return CancellablePromise; a plain Promise is enough for these calls.
function promiseOf<T>(value: T): never {
  return Promise.resolve(value) as never;
}

let gammaState: ProjectDetail;

function progressResponse(matchLine = 7): SearchResponse {
  return new SearchResponse({ results: [result({ excerpt: "開発進捗表：進捗を書く", match_line: matchLine })] });
}

describe("T-UI-02 search jump and task flow through generated bindings", () => {
  let container: HTMLElement;
  let handle: ViewerHandle;
  let scrolled: HTMLElement[];

  beforeEach(async () => {
    container = document.createElement("div");
    document.body.append(container);
    gammaState = gammaDetail();
    listProjects.mockImplementation(() => promiseOf(fixtureList));
    getProjectDetail.mockImplementation(() => promiseOf(gammaState));
    search.mockImplementation(() => promiseOf(progressResponse()));
    triggerScan.mockImplementation(() => promiseOf(new TriggerScanResult({ roots: [] })));
    scrolled = [];
    handle = mountViewer(container, {
      gateway: createProjectGateway(),
      search: createSearchGateway(),
      tasks: createTaskGateway(),
      scan: createScanGateway(),
      timeZone: "UTC",
      scrollToBlock: (node) => scrolled.push(node),
    });
    await handle.ready;
  });

  afterEach(() => {
    handle.dispose();
    container.remove();
    vi.clearAllMocks();
  });

  function expectAtMatch() {
    const view = container.querySelector<HTMLElement>(".document-view");
    expect(container.querySelector<HTMLElement>(".project-detail")?.dataset.projectId).toBe(GAMMA_ID);
    expect(view?.dataset.documentId).toBe(String(GAMMA_DOC));
    const target = scrolled.at(-1);
    expect(target?.dataset.startLine).toBe("7");
    expect(target?.classList.contains("match-line")).toBe(true);
    expect(target?.isConnected).toBe(true);
  }

  it("Ctrl+K opens the palette and 進捗 jumps to the matching line", async () => {
    const modal = container.querySelector<HTMLElement>(".search-modal");
    expect(modal?.hidden).toBe(true);
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "k", ctrlKey: true, bubbles: true }));
    expect(modal?.hidden).toBe(false);
    const input = modal?.querySelector<HTMLInputElement>(".search-input");
    expect(document.activeElement).toBe(input);
    typeInto(input, "進捗");
    await flush();
    expect(search).toHaveBeenCalledWith("進捗");
    click(modal?.querySelector(".search-result"));
    await flush();
    expectAtMatch();
    expect(modal?.hidden).toBe(true);
  });

  it("the search bar reaches the same document and line", async () => {
    typeInto(container.querySelector(".search-bar .search-input"), "進捗");
    await flush();
    expect(search).toHaveBeenCalledWith("進捗");
    const entry = container.querySelector<HTMLElement>(".search-bar .search-result");
    expect(entry?.dataset.documentId).toBe(String(GAMMA_DOC));
    click(entry);
    await flush();
    expectAtMatch();
  });

  it("search → line → check → progress update, then reload after an external edit", async () => {
    typeInto(container.querySelector(".search-bar .search-input"), "進捗");
    await flush();
    click(container.querySelector(".search-bar .search-result"));
    await flush();
    expect(container.querySelector(".project-progress")?.textContent).toBe("タスク 1/3（33%）");

    toggleTask.mockImplementationOnce((request) => {
      gammaState = gammaDetail({ done: true, revision: REV_B });
      gammaState.project = { ...gamma, completed_tasks: 2, progress_percent: 67 } as typeof gamma;
      return promiseOf(new ToggleResult({ ...request, revision: REV_B, changed: true }));
    });
    click(taskBox(container));
    await flush();
    expect(toggleTask).toHaveBeenCalledWith({
      document_id: GAMMA_DOC,
      revision: REV_A,
      marker_offset: TASK_OFFSET,
      done: true,
    });
    expect(container.querySelector(".project-progress")?.textContent).toBe("タスク 2/3（67%）");
    expect(taskBox(container).checked).toBe(true);
    expect(container.querySelector<HTMLElement>(".document-view")?.dataset.documentId).toBe(String(GAMMA_DOC));

    // Edited outside the app: the displayed revision is stale.
    const external = "c".repeat(64);
    gammaState = gammaDetail({ done: false, revision: external });
    toggleTask.mockImplementationOnce(() => Promise.reject(ipcError("conflict")) as never);
    click(taskBox(container));
    await flush();
    expect(container.querySelector(".task-failure-text")?.textContent).toBe(CONFLICT_TEXT);
    click(container.querySelector(".task-failure .reload-button"));
    await flush();
    expect(taskBox(container).checked).toBe(false);

    toggleTask.mockImplementationOnce((request) => promiseOf(new ToggleResult({ ...request, changed: true })));
    click(taskBox(container));
    await flush();
    expect(toggleTask).toHaveBeenLastCalledWith({
      document_id: GAMMA_DOC,
      revision: external,
      marker_offset: TASK_OFFSET,
      done: true,
    });
  });

  it("the manual rescan button reloads the list and the open document", async () => {
    await handle.selectProject(GAMMA_ID);
    const before = getProjectDetail.mock.calls.length;
    click(container.querySelector(".rescan-button"));
    await flush();
    expect(triggerScan).toHaveBeenCalledTimes(1);
    expect(listProjects).toHaveBeenCalledTimes(2);
    expect(getProjectDetail.mock.calls.length).toBe(before + 1);
    expect(container.querySelector(".scan-status")?.textContent).toContain("再スキャンが完了しました");
  });

  it("shows a busy button, a spinner and the top progress bar while the rescan runs", async () => {
    let finish: (value: TriggerScanResult) => void = () => {};
    triggerScan.mockImplementationOnce(
      () =>
        new Promise<TriggerScanResult>((resolve) => {
          finish = resolve;
        }) as ReturnType<typeof scanBindings.TriggerScan>,
    );
    const rescanButton = container.querySelector<HTMLButtonElement>(".rescan-button");
    const progress = container.querySelector<HTMLElement>(".scan-progress");
    expect(rescanButton?.disabled).toBe(false);
    expect(progress?.hidden).toBe(true);

    click(rescanButton);
    await flush();
    expect(rescanButton?.disabled).toBe(true);
    expect(rescanButton?.getAttribute("aria-busy")).toBe("true");
    expect(rescanButton?.textContent).toBe("再スキャン中…");
    expect(progress?.hidden).toBe(false);
    expect(container.querySelector(".scan-status.is-busy .spinner")).not.toBeNull();
    click(rescanButton);
    expect(triggerScan).toHaveBeenCalledTimes(1);

    finish(new TriggerScanResult({ roots: [] }));
    await flush();
    expect(rescanButton?.disabled).toBe(false);
    expect(rescanButton?.getAttribute("aria-busy")).toBe("false");
    expect(rescanButton?.textContent).toBe("再スキャン");
    expect(progress?.hidden).toBe(true);
    expect(container.querySelector(".spinner")).toBeNull();
    expect(container.querySelector(".scan-status")?.textContent).toContain("再スキャンが完了しました");
  });

  it("a result whose line is only in hidden HTML keeps the selection and scroll position", async () => {
    await handle.selectProject(GAMMA_ID);
    const main = container.querySelector<HTMLElement>(".pane-main");
    const view = container.querySelector<HTMLElement>(".document-view");
    expect(view?.dataset.documentId).toBe("20");
    if (main === null) {
      throw new Error("missing main pane");
    }
    main.scrollTop = 120;
    search.mockImplementation(() => promiseOf(progressResponse(2)));
    typeInto(container.querySelector(".search-bar .search-input"), "進捗");
    await flush();
    click(container.querySelector(".search-bar .search-result"));
    await flush();
    expect(container.querySelector<HTMLElement>(".document-view")).toBe(view);
    expect(view?.dataset.documentId).toBe("20");
    expect(main.scrollTop).toBe(120);
    expect(scrolled).toHaveLength(0);
    expect(container.querySelector(".search-bar .search-status")?.textContent).toBe(MATCH_HIDDEN_TEXT);
  });
});

describe("M-IPC timing around the generated bindings", () => {
  afterEach(() => vi.clearAllMocks());

  it("records elapsed ms and counts for list and search without the query text", async () => {
    const times = [10, 25, 100, 140];
    const clock = { now: () => times.shift() ?? 0 };
    const samples: IpcSample[] = [];
    listProjects.mockImplementation(() => promiseOf(fixtureList));
    search.mockImplementation(() => promiseOf(progressResponse()));
    await createProjectGateway({ clock, sink: (s) => samples.push(s) }).listProjects();
    await createSearchGateway({ clock, sink: (s) => samples.push(s) }).search("進捗表");
    expect(samples).toEqual([
      { operation: "list", ms: 15, count: 2 },
      { operation: "search", ms: 40, count: 1, queryChars: 3 },
    ]);
    expect(JSON.stringify(samples)).not.toContain("進捗");
  });
});

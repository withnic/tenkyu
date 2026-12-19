// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as projectBindings from "../../../bindings/tenkyu/internal/presentation/projectservice.js";
import * as searchBindings from "../../../bindings/tenkyu/internal/presentation/searchservice.js";
import { SearchResponse } from "../../../bindings/tenkyu/internal/features/search/models.js";
import { ToggleResult } from "../../../bindings/tenkyu/internal/features/task/models.js";
import { mountViewer, type ViewerHandle } from "../project/components/viewer.js";
import { createProjectGateway } from "../project/repository.js";
import type { ProjectDetail } from "../project/schema.js";
import { projectDetail } from "../project/testing/fixtures.js";
import { createSearchGateway } from "../search/repository.js";
import { createTaskGateway } from "./repository.js";
import {
  ALPHA_DOC,
  ALPHA_ID,
  alpha,
  alphaDetail,
  click,
  deferred,
  fixtureList,
  flush,
  GAMMA_DOC,
  GAMMA_ID,
  gammaDetail,
  progressDoc,
  REV_A,
  result,
  TASK_OFFSET,
  taskBox,
  typeInto,
} from "./testing/harness.js";

vi.mock("../../../bindings/tenkyu/internal/presentation/projectservice.js", () => ({
  ListProjects: vi.fn(),
  GetProjectDetail: vi.fn(),
  ToggleTask: vi.fn(),
}));
vi.mock("../../../bindings/tenkyu/internal/presentation/searchservice.js", () => ({
  Search: vi.fn(),
}));

const listProjects = vi.mocked(projectBindings.ListProjects);
const getProjectDetail = vi.mocked(projectBindings.GetProjectDetail);
const toggleTask = vi.mocked(projectBindings.ToggleTask);
const search = vi.mocked(searchBindings.Search);

function promiseOf<T>(value: T): never {
  return Promise.resolve(value) as never;
}

const details = new Map<string, ProjectDetail>();

describe("T-UI-03 excerpts stay text and updates target only the displayed document", () => {
  let container: HTMLElement;
  let handle: ViewerHandle;

  beforeEach(async () => {
    container = document.createElement("div");
    document.body.append(container);
    details.set(ALPHA_ID, alphaDetail());
    details.set(GAMMA_ID, gammaDetail());
    listProjects.mockImplementation(() => promiseOf(fixtureList));
    getProjectDetail.mockImplementation((id: string) => promiseOf(details.get(id)));
    toggleTask.mockImplementation((request) => promiseOf(new ToggleResult({ ...request, changed: true })));
    handle = mountViewer(container, {
      gateway: createProjectGateway(),
      search: createSearchGateway(),
      tasks: createTaskGateway(),
      timeZone: "UTC",
      scrollToBlock: () => {},
    });
    await handle.ready;
  });

  afterEach(() => {
    handle.dispose();
    container.remove();
    vi.clearAllMocks();
  });

  it("renders excerpts, names and paths as plain text", async () => {
    const payload = '<img src="https://example.invalid/x.png" onerror="alert(1)"><a href="https://example.invalid">x</a>';
    search.mockImplementation(() =>
      promiseOf(
        new SearchResponse({
          results: [result({ excerpt: payload, project_name: "<script>alert(1)</script>", relative_path: "<b>p</b>.md" })],
        }),
      ),
    );
    typeInto(container.querySelector(".search-bar .search-input"), "進捗");
    await flush();
    const entry = container.querySelector(".search-bar .search-result");
    expect(entry?.querySelector(".result-excerpt")?.textContent).toBe(payload);
    expect(entry?.querySelector(".result-project")?.textContent).toBe("<script>alert(1)</script>");
    expect(container.querySelectorAll("img, a, script, b, iframe")).toHaveLength(0);
  });

  it("a stale jump never retargets the update to another document", async () => {
    await handle.selectProject(ALPHA_ID);
    const slow = deferred<ProjectDetail>();
    getProjectDetail.mockImplementationOnce(() => slow.promise as never);
    search.mockImplementation(() => promiseOf(new SearchResponse({ results: [result()] })));
    typeInto(container.querySelector(".search-bar .search-input"), "進捗");
    await flush();
    click(container.querySelector(".search-bar .search-result"));

    // The user checks the task still on screen while the jump to gamma is loading.
    click(taskBox(container));
    await flush();
    slow.resolve(gammaDetail());
    await flush();

    expect(toggleTask.mock.calls.map(([request]) => request)).toEqual([
      { document_id: ALPHA_DOC, revision: REV_A, marker_offset: TASK_OFFSET, done: true },
    ]);
    expect(container.querySelector<HTMLElement>(".project-detail")?.dataset.projectId).toBe(ALPHA_ID);
  });

  it("an in-flight toggle does not send anything for the newly selected document", async () => {
    await handle.selectProject(ALPHA_ID);
    const reply = deferred<ToggleResult>();
    toggleTask.mockImplementationOnce(() => reply.promise as never);
    click(taskBox(container));
    await handle.selectProject(GAMMA_ID);
    reply.resolve(new ToggleResult({ document_id: ALPHA_DOC, revision: REV_A, marker_offset: TASK_OFFSET, done: true, changed: true }));
    await flush();
    expect(container.querySelector<HTMLElement>(".project-detail")?.dataset.projectId).toBe(GAMMA_ID);
    expect(toggleTask).toHaveBeenCalledTimes(1);
    expect(toggleTask.mock.calls[0]?.[0].document_id).toBe(ALPHA_DOC);
    expect(toggleTask.mock.calls.some(([request]) => request.document_id === GAMMA_DOC)).toBe(false);
  });

  it("a task block owned by another document is never sent", async () => {
    details.set(ALPHA_ID, projectDetail(alpha, [progressDoc(ALPHA_DOC, ALPHA_ID, { taskDocumentId: GAMMA_DOC })]));
    await handle.selectProject(ALPHA_ID);
    click(taskBox(container));
    await flush();
    expect(toggleTask).not.toHaveBeenCalled();
  });
});

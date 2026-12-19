// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as bindings from "../../../bindings/tenkyu/internal/presentation/projectservice.js";
import { EditReasonCode } from "../../../bindings/tenkyu/internal/features/project/models.js";
import { createTaskGateway } from "../task/repository.js";
import { createProjectGateway } from "./repository.js";
import type { ProjectDetail } from "./schema.js";
import {
  block,
  DocumentBlockKind,
  documentDetail,
  list,
  project,
  projectDetail,
  root,
  worktree,
} from "./testing/fixtures.js";
import { mountViewer } from "./components/viewer.js";

vi.mock("../../../bindings/tenkyu/internal/presentation/projectservice.js", () => ({
  ListProjects: vi.fn(),
  GetProjectDetail: vi.fn(),
  ToggleTask: vi.fn(),
}));

const listProjects = vi.mocked(bindings.ListProjects);
const getProjectDetail = vi.mocked(bindings.GetProjectDetail);
const toggleTask = vi.mocked(bindings.ToggleTask);

const REPO_ID = "1".repeat(32);
const SOLO_ID = "2".repeat(32);
const READ_ONLY_TEXT = "読み取り専用：代表の worktree 以外は閲覧だけです";
const FALLBACK_TEXT = "選んでいた worktree が見つからないので代表を表示しています";

const repo = project({ id: REPO_ID, name: "repo", worktree_count: 3 });
const solo = project({ id: SOLO_ID, name: "solo", worktree_count: 1 });

const worktrees = [
  worktree({ name: "feat-x", head_branch: "feat/x", is_representative: false, completed_tasks: 2, total_tasks: 3, progress_percent: 67 }),
  worktree({ name: "main", head_branch: "main", is_representative: true, completed_tasks: 1, total_tasks: 2, progress_percent: 50 }),
  worktree({ name: "spike", head_branch: null, is_representative: false }),
];

function taskDoc(id: number, relativePath: string, title: string, readOnly: boolean) {
  return documentDetail({
    id,
    project_id: REPO_ID,
    relative_path: relativePath,
    editable: !readOnly,
    edit_reason_code: readOnly ? EditReasonCode.EditReasonWorktreeReadOnly : null,
    blocks: [
      block(DocumentBlockKind.BlockKindHeading, title, 1, 1, { level: 1 }),
      block(DocumentBlockKind.BlockKindTask, "todo", 3, 3, { document_id: id, done: false, marker_offset: 20 }),
    ],
  });
}

function repoDetail(requested: string): ProjectDetail {
  if (requested === "feat-x") {
    return projectDetail(
      repo,
      [taskDoc(30, "docs/other.md", "Feat other", true), taskDoc(31, "docs/plan.md", "Feat plan", true)],
      { worktrees, worktree: "feat-x", worktree_fallback: false },
    );
  }
  return projectDetail(
    repo,
    [taskDoc(10, "docs/a.md", "Main a", false), taskDoc(11, "docs/plan.md", "Main plan", false)],
    { worktrees, worktree: "main", worktree_fallback: requested !== "" && requested !== "main" },
  );
}

const soloDetail = projectDetail(solo, [documentDetail({ id: 50, project_id: SOLO_ID })], {
  worktrees: [worktree({ name: "", head_branch: null })],
  worktree: "",
  worktree_fallback: false,
});

function promiseOf<T>(value: T): never {
  return Promise.resolve(value) as never;
}

async function settle() {
  await new Promise((resolve) => setTimeout(resolve, 0));
}

function card(container: HTMLElement, name: string): HTMLElement {
  for (const node of container.querySelectorAll<HTMLElement>(".project-card")) {
    if (node.querySelector(".project-name")?.textContent === name) {
      return node;
    }
  }
  throw new Error(`card ${name} not rendered`);
}

function entry(container: HTMLElement, name: string): HTMLButtonElement {
  const node = container.querySelector<HTMLButtonElement>(`.worktree-entry[data-worktree="${name}"]`);
  if (node === null) {
    throw new Error(`worktree ${name} not rendered`);
  }
  return node;
}

function documentEntry(container: HTMLElement, path: string): HTMLButtonElement {
  for (const node of container.querySelectorAll<HTMLButtonElement>(".document-entry")) {
    if (node.dataset.path === path) {
      return node;
    }
  }
  throw new Error(`document ${path} not rendered`);
}

describe("T9 worktree switcher", () => {
  let container: HTMLElement;

  beforeEach(() => {
    container = document.createElement("div");
    document.body.append(container);
    listProjects.mockReturnValue(promiseOf(list({ roots: [root()], projects: [repo, solo] })));
    getProjectDetail.mockImplementation((id: string, name: string) =>
      promiseOf(id === SOLO_ID ? soloDetail : repoDetail(name)),
    );
  });

  afterEach(() => {
    container.remove();
    vi.clearAllMocks();
  });

  async function mount() {
    const handle = mountViewer(container, {
      gateway: createProjectGateway(),
      tasks: createTaskGateway(),
      timeZone: "UTC",
    });
    await handle.ready;
    return handle;
  }

  it("shows the worktree count only for grouped projects in cards and table", async () => {
    await mount();
    expect(card(container, "repo").querySelector(".worktree-count")?.textContent).toBe("worktree 3");
    expect(card(container, "solo").querySelector(".worktree-count")).toBeNull();

    container.querySelector<HTMLButtonElement>(".layout-table")?.click();
    const rows = [...container.querySelectorAll<HTMLElement>(".project-row")];
    const counts = rows.map((r) => r.querySelector(".worktree-count")?.textContent ?? null);
    expect(counts).toEqual(["worktree 3", null]);
  });

  it("hides the switcher when the project has a single worktree", async () => {
    await mount();
    card(container, "solo").click();
    await settle();
    expect(getProjectDetail).toHaveBeenCalledWith(SOLO_ID, "");
    expect(container.querySelector(".project-detail")).not.toBeNull();
    expect(container.querySelector(".worktree-switcher")).toBeNull();
  });

  it("lists worktrees with branch, progress and the representative mark, then refetches on selection", async () => {
    await mount();
    card(container, "repo").click();
    await settle();
    expect(getProjectDetail).toHaveBeenLastCalledWith(REPO_ID, "");

    const labels = [...container.querySelectorAll(".worktree-label")].map((n) => n.textContent);
    expect(labels).toEqual(["feat-x（feat/x）", "main（main）", "spike（ブランチなし）"]);
    expect(entry(container, "feat-x").querySelector(".worktree-progress")?.textContent).toBe("タスク 2/3（67%）");
    expect(entry(container, "main").querySelector(".worktree-representative")?.textContent).toBe("代表・検索対象");
    expect(entry(container, "feat-x").querySelector(".worktree-representative")).toBeNull();
    expect(entry(container, "main").getAttribute("aria-current")).toBe("true");

    documentEntry(container, "docs/plan.md").click();
    entry(container, "feat-x").click();
    await settle();
    expect(getProjectDetail).toHaveBeenLastCalledWith(REPO_ID, "feat-x");
    expect(entry(container, "feat-x").getAttribute("aria-current")).toBe("true");
    // The same relative path stays selected across worktrees.
    expect(container.querySelector(".document-view .doc-heading")?.textContent).toBe("Feat plan");
  });

  it("disables checkboxes and shows the read-only notice for non-representative worktrees", async () => {
    await mount();
    card(container, "repo").click();
    await settle();
    const mainView = container.querySelector<HTMLElement>(".document-view");
    expect(mainView?.querySelector(".read-only")).toBeNull();
    expect(mainView?.querySelector<HTMLInputElement>(".doc-task input")?.disabled).toBe(false);

    entry(container, "feat-x").click();
    await settle();
    const view = container.querySelector<HTMLElement>(".document-view");
    const notice = view?.querySelector(".notice.read-only");
    expect(notice?.textContent).toBe(READ_ONLY_TEXT);
    const box = view?.querySelector<HTMLInputElement>(".doc-task input");
    expect(box?.disabled).toBe(true);
    box?.click();
    await settle();
    expect(toggleTask).not.toHaveBeenCalled();
  });

  it("keeps the selection while the project is open and resets it after leaving", async () => {
    await mount();
    card(container, "repo").click();
    await settle();
    entry(container, "feat-x").click();
    await settle();
    documentEntry(container, "docs/other.md").click();
    await settle();
    expect(entry(container, "feat-x").getAttribute("aria-current")).toBe("true");
    expect(container.querySelector(".document-view .doc-heading")?.textContent).toBe("Feat other");

    container.querySelector<HTMLButtonElement>(".back-button")?.click();
    await settle();
    card(container, "repo").click();
    await settle();
    expect(getProjectDetail).toHaveBeenLastCalledWith(REPO_ID, "");
    expect(entry(container, "main").getAttribute("aria-current")).toBe("true");
  });

  it("shows the fallback notice when the chosen worktree disappeared", async () => {
    await mount();
    card(container, "repo").click();
    await settle();
    getProjectDetail.mockImplementationOnce(() => promiseOf(repoDetail("gone")));
    entry(container, "feat-x").click();
    await settle();
    expect(container.querySelector(".worktree-fallback")?.textContent).toBe(FALLBACK_TEXT);
    expect(entry(container, "main").getAttribute("aria-current")).toBe("true");
    expect(container.querySelector(".document-view .read-only")).toBeNull();
  });
});

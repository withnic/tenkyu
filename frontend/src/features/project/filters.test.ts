// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as bindings from "../../../bindings/tenkyu/internal/presentation/projectservice.js";
import { createProjectGateway } from "./repository.js";
import { matchesPresetTags, presetTagOptions, progressText } from "./service.js";
import {
  list,
  ProgressBasis,
  project,
  projectDetail,
  root,
  worktree,
} from "./testing/fixtures.js";
import { mountViewer } from "./components/viewer.js";

vi.mock("../../../bindings/tenkyu/internal/presentation/projectservice.js", () => ({
  ListProjects: vi.fn(),
  GetProjectDetail: vi.fn(),
  OpenOrigin: vi.fn(),
  ToggleTask: vi.fn(),
}));

const listProjects = vi.mocked(bindings.ListProjects);
const getProjectDetail = vi.mocked(bindings.GetProjectDetail);

function promiseOf<T>(value: T): never {
  return Promise.resolve(value) as never;
}

async function settle() {
  await new Promise((resolve) => setTimeout(resolve, 0));
}

const phased = project({
  id: "1".repeat(32),
  name: "alpha",
  preset: "minimal",
  tech_stack: ["go", "typescript"],
  progress_basis: ProgressBasis.ProgressBasisPhases,
  phases_completed: 25,
  phases_total: 25,
  progress_percent: 100,
  completed_tasks: 21,
  total_tasks: 33,
});
const tasked = project({
  id: "2".repeat(32),
  name: "beta",
  preset: "go-cli",
  tech_stack: ["go"],
  progress_basis: ProgressBasis.ProgressBasisTasks,
  completed_tasks: 21,
  total_tasks: 33,
  progress_percent: 64,
});
const bare = project({
  id: "3".repeat(32),
  name: "gamma",
  preset: "",
  tech_stack: ["Rust"],
  progress_basis: ProgressBasis.ProgressBasisTasks,
});

const fixtureList = list({ roots: [root()], projects: [tasked, bare, phased] });

function names(container: HTMLElement, selector: string): string[] {
  return [...container.querySelectorAll<HTMLElement>(selector)].map((n) => n.textContent ?? "");
}

function shownProjects(container: HTMLElement): string[] {
  return names(container, ".pane-main [data-project-id] .project-name");
}

function treeProjects(container: HTMLElement): string[] {
  return names(container, ".tree-project-label");
}

function selectPreset(container: HTMLElement, value: string) {
  const select = container.querySelector<HTMLSelectElement>(".preset-filter");
  if (select === null) {
    throw new Error("preset select missing");
  }
  select.value = value;
  select.dispatchEvent(new Event("change"));
}

function clickTag(container: HTMLElement, tag: string) {
  const node = container.querySelector<HTMLElement>(`.tag-filter-option[data-tag="${tag}"]`);
  if (node === null) {
    throw new Error(`tag ${tag} missing`);
  }
  node.click();
}

describe("T7 progress text", () => {
  it("names phases and tasks", () => {
    expect(progressText(phased)).toBe("フェーズ 25/25（100%）");
    expect(progressText(tasked)).toBe("タスク 21/33（64%）");
    expect(progressText(project({ completed_tasks: 0, total_tasks: 0, progress_percent: null }))).toBe(
      "タスクなし",
    );
  });

  it("uses each worktree's own basis", () => {
    expect(
      progressText(
        worktree({
          progress_basis: ProgressBasis.ProgressBasisPhases,
          phases_completed: 1,
          phases_total: 2,
          progress_percent: 50,
          completed_tasks: 3,
          total_tasks: 4,
        }),
      ),
    ).toBe("フェーズ 1/2（50%）");
  });
});

describe("T7 preset and tag filter model", () => {
  it("offers sorted presets and tags without the empty preset", () => {
    expect(presetTagOptions(fixtureList.projects)).toEqual({
      presets: ["go-cli", "minimal"],
      tags: ["go", "Rust", "typescript"],
    });
  });

  it("matches the preset AND every selected tag", () => {
    expect(matchesPresetTags(phased, { preset: "", tags: [] })).toBe(true);
    expect(matchesPresetTags(phased, { preset: "minimal", tags: ["go"] })).toBe(true);
    expect(matchesPresetTags(phased, { preset: "minimal", tags: ["go", "Rust"] })).toBe(false);
    expect(matchesPresetTags(tasked, { preset: "minimal", tags: [] })).toBe(false);
    expect(matchesPresetTags(tasked, { preset: "", tags: ["go"] })).toBe(true);
  });
});

describe("T7 list filters through generated bindings", () => {
  let container: HTMLElement;

  beforeEach(() => {
    container = document.createElement("div");
    document.body.append(container);
    listProjects.mockReturnValue(promiseOf(fixtureList));
    getProjectDetail.mockImplementation((id: string) =>
      promiseOf(
        projectDetail(id === phased.id ? phased : tasked, [], {
          worktree: "main",
          worktrees: [
            worktree({
              name: "main",
              progress_basis: ProgressBasis.ProgressBasisPhases,
              phases_completed: 25,
              phases_total: 25,
              progress_percent: 100,
            }),
            worktree({
              name: "feat",
              is_representative: false,
              progress_basis: ProgressBasis.ProgressBasisPhases,
              phases_completed: 3,
              phases_total: 4,
              progress_percent: 75,
            }),
          ],
        }),
      ),
    );
  });

  afterEach(() => {
    container.remove();
    vi.clearAllMocks();
  });

  it("shows phase and task progress in tree, cards, table, detail and worktree switcher", async () => {
    const viewer = mountViewer(container, { gateway: createProjectGateway(), timeZone: "UTC" });
    await viewer.ready;
    const progressOf = (name: string) => {
      for (const entry of container.querySelectorAll<HTMLElement>(".pane-main [data-project-id]")) {
        if (entry.querySelector(".project-name")?.textContent === name) {
          const cell = entry.querySelector(".project-progress");
          return (cell?.querySelector(".field-value") ?? cell)?.textContent;
        }
      }
      return undefined;
    };
    expect(progressOf("alpha")).toBe("フェーズ 25/25（100%）");
    expect(progressOf("beta")).toBe("タスク 21/33（64%）");
    expect(names(container, ".tree-project-progress")).toContain("フェーズ 25/25（100%）");
    container.querySelector<HTMLElement>(".layout-table")?.click();
    expect(progressOf("alpha")).toBe("フェーズ 25/25（100%）");
    expect(progressOf("beta")).toBe("タスク 21/33（64%）");

    await viewer.selectProject(phased.id);
    expect(container.querySelector(".project-overview .project-progress")?.textContent).toBe(
      "フェーズ 25/25（100%）",
    );
    expect(names(container, ".worktree-progress")).toEqual(["フェーズ 25/25（100%）", "フェーズ 3/4（75%）"]);
    viewer.dispose();
  });

  it("narrows the tree, cards and table by preset AND tags and keeps the choice across layouts", async () => {
    const viewer = mountViewer(container, { gateway: createProjectGateway(), timeZone: "UTC" });
    await viewer.ready;
    expect(names(container, ".preset-filter option")).toEqual(["すべて", "go-cli", "minimal"]);
    expect(names(container, ".tag-filter-option")).toEqual(["go", "Rust", "typescript"]);
    expect(shownProjects(container)).toEqual(["alpha", "beta", "gamma"]);

    clickTag(container, "go");
    expect(shownProjects(container)).toEqual(["alpha", "beta"]);
    expect(treeProjects(container)).toEqual(["alpha", "beta"]);
    expect(
      container.querySelector('.tag-filter-option[data-tag="go"]')?.getAttribute("aria-pressed"),
    ).toBe("true");

    clickTag(container, "typescript");
    expect(shownProjects(container)).toEqual(["alpha"]);

    container.querySelector<HTMLElement>(".layout-table")?.click();
    expect(shownProjects(container)).toEqual(["alpha"]);
    expect(treeProjects(container)).toEqual(["alpha"]);

    clickTag(container, "typescript");
    selectPreset(container, "go-cli");
    expect(shownProjects(container)).toEqual(["beta"]);
    container.querySelector<HTMLElement>(".layout-cards")?.click();
    expect(shownProjects(container)).toEqual(["beta"]);
    expect(container.querySelector<HTMLSelectElement>(".preset-filter")?.value).toBe("go-cli");
    viewer.dispose();
  });

  it("shows the empty notice and clears the filter", async () => {
    const viewer = mountViewer(container, { gateway: createProjectGateway(), timeZone: "UTC" });
    await viewer.ready;
    selectPreset(container, "minimal");
    clickTag(container, "Rust");
    expect(shownProjects(container)).toEqual([]);
    expect(treeProjects(container)).toEqual([]);
    expect(container.querySelector(".filter-empty")?.textContent).toContain("条件に合うプロジェクトはありません");

    container.querySelector<HTMLElement>(".filter-clear-empty")?.click();
    await settle();
    expect(container.querySelector(".filter-empty")).toBeNull();
    expect(shownProjects(container)).toEqual(["alpha", "beta", "gamma"]);
    expect(container.querySelector<HTMLSelectElement>(".preset-filter")?.value).toBe("");
    expect(container.querySelector(".tag-filter-option[aria-pressed='true']")).toBeNull();
    viewer.dispose();
  });

  it("keeps the filter after opening a project and going back", async () => {
    const viewer = mountViewer(container, { gateway: createProjectGateway(), timeZone: "UTC" });
    await viewer.ready;
    selectPreset(container, "minimal");
    await viewer.selectProject(phased.id);
    container.querySelector<HTMLElement>(".back-button")?.click();
    expect(shownProjects(container)).toEqual(["alpha"]);
    viewer.dispose();
  });
});

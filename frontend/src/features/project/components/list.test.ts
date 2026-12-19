// @vitest-environment jsdom
import { describe, expect, it } from "vitest";
import type { ListLayout, ProjectSummary } from "../schema.js";
import { Environment, GitMissingReason, project, WSL_ROOT_ID } from "../testing/fixtures.js";
import { renderProjectList } from "./list.js";

const LAYOUTS: ListLayout[] = ["table", "cards"];

const missingCases: [GitMissingReason, string][] = [
  [GitMissingReason.GitMissingWorktreeUnsupported, "worktree は対象外"],
  [GitMissingReason.GitMissingUninitialized, "未初期化"],
  [GitMissingReason.GitMissingWSL, "WSL のため Git 情報なし"],
  [GitMissingReason.GitMissingUnavailable, "Git 情報を取得できません"],
];

function fixtureProjects(): ProjectSummary[] {
  const missing = missingCases.map(([reason], index) =>
    project({
      id: String(index).repeat(32),
      name: `missing-${reason}`,
      git_missing_reason: reason,
      git_branch: null,
      last_commit_at: null,
      last_commit_msg: null,
      ...(reason === GitMissingReason.GitMissingWSL
        ? { environment: Environment.EnvironmentWSL2, root_id: WSL_ROOT_ID }
        : {}),
    }),
  );
  const detached = project({
    id: "f".repeat(32),
    name: "detached",
    git_branch: null,
    last_commit_at: "2026-11-30T10:20:00Z",
    last_commit_msg: "detached の件名",
    completed_tasks: 0,
    total_tasks: 0,
    progress_percent: null,
  });
  return [...missing, detached];
}

function entryFor(container: HTMLElement, name: string): HTMLElement {
  const entries = container.querySelectorAll<HTMLElement>("[data-project-id]");
  for (const entry of entries) {
    if (entry.querySelector(".project-name")?.textContent === name) {
      return entry;
    }
  }
  throw new Error(`entry ${name} not rendered`);
}

describe.each(LAYOUTS)("T-VIEW-01 project list (%s)", (layout) => {
  function render(): HTMLElement {
    const host = document.createElement("div");
    host.append(
      renderProjectList(document, fixtureProjects(), {
        layout,
        timeZone: "UTC",
        onSelect: () => {},
      }),
    );
    return host;
  }

  it.each(missingCases)("shows the text for Git missing reason %s", (reason, text) => {
    const entry = entryFor(render(), `missing-${reason}`);
    expect(entry.querySelector(".git-missing")?.textContent).toContain(text);
    expect(entry.querySelector(".git-branch")).toBeNull();
    expect(entry.querySelector(".git-subject")).toBeNull();
  });

  it("shows a detached HEAD with only the branch missing", () => {
    const entry = entryFor(render(), "detached");
    expect(entry.querySelector(".git-missing")).toBeNull();
    expect(entry.querySelector(".git-branch")?.textContent).toContain("ブランチなし（detached HEAD）");
    expect(entry.querySelector(".git-date")?.textContent).toContain("2026/11/30 10:20");
    expect(entry.querySelector(".git-subject")?.textContent).toContain("detached の件名");
    expect(entry.querySelector(".project-progress")?.textContent).toContain("タスクなし");
  });

  it("shows progress, tags and last update", () => {
    const host = document.createElement("div");
    host.append(
      renderProjectList(document, [project()], { layout, timeZone: "UTC", onSelect: () => {} }),
    );
    const entry = entryFor(host, "alpha");
    expect(entry.querySelector(".project-progress")?.textContent).toContain("1/3（33%）");
    expect(entry.querySelector(".project-tech")?.textContent).toContain("go");
    expect(entry.querySelector(".project-tech")?.textContent).toContain("typescript");
    expect(entry.querySelector(".project-updated")?.textContent).toContain("2026/12/01 03:04");
    expect(entry.querySelector(".git-branch")?.textContent).toContain("main");
  });
});

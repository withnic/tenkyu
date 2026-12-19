import { describe, expect, it } from "vitest";
import {
  blockIndexForHeading,
  buildTree,
  CONFIG_EXAMPLE,
  gitView,
  listNotice,
  progressText,
  rootNotices,
} from "./service.js";
import {
  block,
  DocumentBlockKind,
  Environment,
  GitMissingReason,
  heading,
  list,
  project,
  root,
  ScanState,
  WSL_ROOT_ID,
} from "./testing/fixtures.js";

describe("T-VIEW-01 display model", () => {
  it("guides setup when no roots are registered", () => {
    const notice = listNotice(list());
    expect(notice.kind).toBe("setup");
    if (notice.kind === "setup") {
      expect(notice.text).toContain("config.jsonc");
      expect(notice.text).toContain("roots");
      expect(JSON.parse(notice.example)).toEqual({
        version: 1,
        roots: ["D:\\projects", "\\\\wsl.localhost\\Ubuntu\\home\\dev\\projects"],
      });
    }
    expect(CONFIG_EXAMPLE).toBe(notice.kind === "setup" ? notice.example : "");
  });

  it("distinguishes an empty project list from setup and config errors", () => {
    expect(listNotice(list({ roots: [root()] })).kind).toBe("no_projects");
    const broken = listNotice(list({ roots: [root()], config_error: "unknown version 2" }));
    expect(broken.kind).toBe("config_error");
    expect(broken.kind === "config_error" && broken.text).toContain("unknown version 2");
    expect(listNotice(list({ roots: [root()], projects: [project()] })).kind).toBe("none");
  });

  it("reports offline and partial roots", () => {
    const notices = rootNotices(
      list({
        roots: [
          root({ id: 1, scan_state: ScanState.ScanStateReady }),
          root({ id: 2, display_path: "E:\\off", scan_state: ScanState.ScanStateOffline }),
          root({ id: 3, display_path: "F:\\part", scan_state: ScanState.ScanStatePartial }),
        ],
      }),
    );
    expect(notices.map((n) => n.rootId)).toEqual([2, 3]);
    expect(notices[0]?.text).toMatch(/^E:\\off: オフライン/);
    expect(notices[1]?.text).toMatch(/^F:\\part: 走査の一部に失敗/);
  });

  it("formats progress and zero tasks", () => {
    expect(progressText(project({ completed_tasks: 1, total_tasks: 3, progress_percent: 33 }))).toBe(
      "タスク 1/3（33%）",
    );
    expect(progressText(project({ completed_tasks: 2, total_tasks: 2, progress_percent: 100 }))).toBe(
      "タスク 2/2（100%）",
    );
    expect(progressText(project({ completed_tasks: 0, total_tasks: 0, progress_percent: null }))).toBe(
      "タスクなし",
    );
  });

  it("maps every Git missing reason to its own text", () => {
    const texts = Object.values(GitMissingReason)
      .filter((reason) => reason !== "")
      .map((reason) => {
        const view = gitView(
          project({
            git_missing_reason: reason,
            git_branch: null,
            last_commit_at: null,
            last_commit_msg: null,
          }),
        );
        expect(view.kind).toBe("missing");
        return view.kind === "missing" ? view.text : "";
      });
    expect(texts).toEqual([
      "worktree は対象外",
      "未初期化",
      "WSL のため Git 情報なし",
      "Git 情報を取得できません",
    ]);
  });

  it("keeps date and subject for a detached HEAD", () => {
    const view = gitView(
      project({
        git_branch: null,
        last_commit_at: "2026-11-30T10:20:00Z",
        last_commit_msg: "detached の件名",
      }),
      "UTC",
    );
    expect(view).toEqual({
      kind: "present",
      branchText: "ブランチなし（detached HEAD）",
      committedAtText: "2026/11/30 10:20",
      subjectText: "detached の件名",
    });
  });

  it("maps headings to the block at their body line", () => {
    const blocks = [
      block(DocumentBlockKind.BlockKindHeading, "概要", 1, 1, { level: 1 }),
      block(DocumentBlockKind.BlockKindParagraph, "本文", 3, 4),
      block(DocumentBlockKind.BlockKindHeading, "進捗", 6, 6, { level: 2 }),
      block(DocumentBlockKind.BlockKindTask, "作業", 8, 8, { done: false }),
    ];
    expect(blockIndexForHeading(blocks, heading(0, 1, "概要", 1))).toBe(0);
    expect(blockIndexForHeading(blocks, heading(1, 2, "進捗", 6))).toBe(2);
    expect(blockIndexForHeading(blocks, heading(2, 2, "段落内", 4))).toBe(1);
    expect(blockIndexForHeading(blocks, heading(3, 2, "非表示", 20))).toBe(-1);
  });

  it("groups roots by environment with Windows first", () => {
    const tree = buildTree(
      list({
        roots: [
          root({ id: WSL_ROOT_ID, environment: Environment.EnvironmentWSL2, display_path: "\\\\wsl" }),
          root(),
        ],
        projects: [
          project({ id: "b".repeat(32), name: "beta" }),
          project({ id: "c".repeat(32), name: "alpha" }),
          project({ id: "d".repeat(32), name: "wsl-one", root_id: WSL_ROOT_ID }),
        ],
      }),
    );
    expect(tree.map((env) => env.label)).toEqual(["Windows", "WSL2"]);
    expect(tree[0]?.roots[0]?.projects.map((p) => p.name)).toEqual(["alpha", "beta"]);
    expect(tree[1]?.roots[0]?.projects.map((p) => p.name)).toEqual(["wsl-one"]);
  });
});

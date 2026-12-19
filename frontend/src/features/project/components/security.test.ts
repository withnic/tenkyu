// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ProjectGateway } from "../schema.js";
import {
  block,
  DocumentBlockKind,
  documentDetail,
  heading,
  list,
  project,
  projectDetail,
  root,
} from "../testing/fixtures.js";
import { installNavigationGuards } from "./guards.js";
import { mountViewer } from "./viewer.js";

const RAW_HTML = '<script>window.__pwned = 1</script><div onclick="window.__pwned = 2">x</div>';
const EXTERNAL_IMAGE = '<img src="https://evil.example/pixel.png" onerror="window.__pwned = 3">';
const EXTERNAL_LINK = "[外部](https://evil.example/landing) <a href=\"https://evil.example/a\">a</a>";
const GIT_SUBJECT = '<img src=x onerror="window.__pwned = 4"><a href="https://evil.example/c">c</a>';
const ACTIVE_SELECTOR = "script, img, a, iframe, object, embed, link, form, style, base, meta";

const hostile = project({
  name: '<b onmouseover="window.__pwned = 5">hostile</b>',
  summary: RAW_HTML,
  tech_stack: ["<i>go</i>"],
  last_commit_msg: GIT_SUBJECT,
});

const hostileDetail = projectDetail(hostile, [
  documentDetail({
    relative_path: "docs/<svg onload=alert(1)>.md",
    headings: [heading(0, 1, EXTERNAL_IMAGE, 1)],
    blocks: [
      block(DocumentBlockKind.BlockKindHeading, EXTERNAL_IMAGE, 1, 1, { level: 1 }),
      block(DocumentBlockKind.BlockKindParagraph, RAW_HTML, 3, 3),
      block(DocumentBlockKind.BlockKindListItem, EXTERNAL_LINK, 5, 5),
      block(DocumentBlockKind.BlockKindCode, "<iframe src=\"https://evil.example\"></iframe>", 7, 9),
      block(DocumentBlockKind.BlockKindTask, GIT_SUBJECT, 11, 11, { done: false }),
    ],
  }),
]);

const gateway: ProjectGateway = {
  listProjects: () => Promise.resolve(list({ roots: [root()], projects: [hostile] })),
  getProjectDetail: () => Promise.resolve(hostileDetail),
  openOrigin: () => Promise.resolve(),
};

function pwned(): unknown {
  return (window as unknown as Record<string, unknown>).__pwned;
}

describe("T-VIEW-03 untrusted content stays inert", () => {
  let container: HTMLElement;
  let dispose: () => void;
  const requests: string[] = [];

  beforeEach(() => {
    container = document.createElement("div");
    document.body.append(container);
    dispose = installNavigationGuards(document);
    requests.length = 0;
    vi.stubGlobal("fetch", (input: unknown) => {
      requests.push(String(input));
      return Promise.reject(new Error("network disabled in test"));
    });
  });

  afterEach(() => {
    dispose();
    container.remove();
    vi.unstubAllGlobals();
    delete (window as unknown as Record<string, unknown>).__pwned;
  });

  it.each(["cards", "table"] as const)(
    "renders HTML, images, links and Git subjects as text in the %s list",
    async (layout) => {
      const handle = mountViewer(container, { gateway, timeZone: "UTC" });
      await handle.ready;
      if (layout === "table") {
        container.querySelector<HTMLElement>(".layout-table")?.click();
      }
      expect(container.querySelectorAll(ACTIVE_SELECTOR)).toHaveLength(0);
      expect(container.querySelector(".git-subject")?.textContent).toContain(GIT_SUBJECT);
      expect(container.querySelector(".project-summary")?.textContent).toContain(RAW_HTML);
      expect(container.querySelector(".project-name")?.textContent).toBe(hostile.name);
      expect(pwned()).toBeUndefined();
      expect(requests).toEqual([]);
    },
  );

  it("renders document blocks, TOC and paths as text without loading or navigating", async () => {
    const handle = mountViewer(container, {
      gateway,
      timeZone: "UTC",
      scrollToBlock: () => {},
    });
    await handle.ready;
    await handle.selectProject(hostile.id);

    const view = container.querySelector(".document-view");
    expect(view).not.toBeNull();
    expect(container.querySelectorAll(ACTIVE_SELECTOR)).toHaveLength(0);
    expect(container.querySelector(".doc-heading")?.textContent).toBe(EXTERNAL_IMAGE);
    expect(container.querySelector(".doc-paragraph")?.textContent).toBe(RAW_HTML);
    expect(container.querySelector(".doc-list-item")?.textContent).toBe(EXTERNAL_LINK);
    expect(container.querySelector(".doc-task-label")?.textContent).toBe(GIT_SUBJECT);
    const entry = container.querySelector<HTMLElement>(".document-entry");
    expect(entry?.textContent).toBe("<svg onload=alert(1)>.md");
    expect(entry?.dataset.path).toBe("docs/<svg onload=alert(1)>.md");
    for (const node of container.querySelectorAll("*")) {
      for (const attr of node.getAttributeNames()) {
        expect(attr.startsWith("on")).toBe(false);
        expect(attr === "href" || attr === "src").toBe(false);
      }
    }
    container.querySelector<HTMLElement>(".toc-entry")?.click();
    expect(pwned()).toBeUndefined();
    expect(requests).toEqual([]);
    expect(window.location.href).toBe("http://localhost:3000/");
  });

  it("cancels activation of any link that reaches the DOM", () => {
    const stray = document.createElement("a");
    stray.href = "https://evil.example/stray";
    const inner = document.createElement("span");
    inner.textContent = "stray";
    stray.append(inner);
    container.append(stray);

    for (const type of ["click", "auxclick"]) {
      const event = new MouseEvent(type, { bubbles: true, cancelable: true, button: 1 });
      inner.dispatchEvent(event);
      expect(event.defaultPrevented).toBe(true);
    }
    const drop = new Event("drop", { bubbles: true, cancelable: true });
    container.dispatchEvent(drop);
    expect(drop.defaultPrevented).toBe(true);
    expect(window.location.href).toBe("http://localhost:3000/");
  });
});

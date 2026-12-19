// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { ProjectGateway } from "./schema.js";
import { block, DocumentBlockKind, documentDetail, list, project, projectDetail } from "./testing/fixtures.js";
import { renderProjectDetail, type DetailRenderOptions } from "./components/detail.js";
import { mountViewer } from "./components/viewer.js";
import { buildDocumentTree, initialOpenFolders, type DocumentTreeNode } from "./service.js";

const PROJECT = project({ id: "7".repeat(32), name: "tree" });

const PATHS = [
  "docs/specs/002_b.md",
  "README.md",
  "docs/design/01_overview.md",
  "CORE.md",
  "docs/Zeta.md",
  "docs/alpha.md",
  "docs/specs/001_a.md",
  "prompts/phase0.md",
  "docs/adr/README.md",
  "agents.md",
];

const documents = PATHS.map((relative_path, index) =>
  documentDetail({
    id: 100 + index,
    project_id: PROJECT.id,
    relative_path,
    blocks: [block(DocumentBlockKind.BlockKindParagraph, relative_path, 1)],
  }),
);

function idOf(path: string): number {
  const found = documents.find((d) => d.relative_path === path);
  if (found === undefined) {
    throw new Error(`fixture ${path} missing`);
  }
  return found.id;
}

function outline(nodes: DocumentTreeNode[], depth = 0): string[] {
  return nodes.flatMap((node) =>
    node.kind === "folder"
      ? [`${"  ".repeat(depth)}${node.name}/`, ...outline(node.children, depth + 1)]
      : [`${"  ".repeat(depth)}${node.name}`],
  );
}

function folder(container: ParentNode, path: string): HTMLElement {
  const node = container.querySelector<HTMLElement>(`.document-folder[data-path="${path}"]`);
  if (node === null) {
    throw new Error(`folder ${path} not rendered`);
  }
  return node;
}

function childrenOf(container: ParentNode, path: string): HTMLElement {
  const list = folder(container, path).nextElementSibling;
  if (!(list instanceof HTMLElement)) {
    throw new Error(`folder ${path} has no children list`);
  }
  return list;
}

function isOpen(container: ParentNode, path: string): boolean {
  const expanded = folder(container, path).getAttribute("aria-expanded") === "true";
  expect(childrenOf(container, path).hidden).toBe(!expanded);
  return expanded;
}

function press(node: HTMLElement, key: string): KeyboardEvent {
  const event = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true });
  node.dispatchEvent(event);
  return event;
}

describe("buildDocumentTree", () => {
  it("lists root files first, then folders first inside each level, by case-folded name", () => {
    expect(outline(buildDocumentTree(documents))).toEqual([
      "agents.md",
      "CORE.md",
      "README.md",
      "docs/",
      "  adr/",
      "    README.md",
      "  design/",
      "    01_overview.md",
      "  specs/",
      "    001_a.md",
      "    002_b.md",
      "  alpha.md",
      "  Zeta.md",
      "prompts/",
      "  phase0.md",
    ]);
  });

  it("orders names that differ only in case by the original string", () => {
    const pair = [
      documentDetail({ id: 1, relative_path: "b.md" }),
      documentDetail({ id: 2, relative_path: "B.md" }),
    ];
    expect(outline(buildDocumentTree(pair))).toEqual(["B.md", "b.md"]);
  });

  it("opens the first level and the folders above the selected document", () => {
    expect([...initialOpenFolders(documents, idOf("docs/specs/001_a.md"))].sort()).toEqual([
      "docs",
      "docs/specs",
      "prompts",
    ]);
    expect([...initialOpenFolders(documents, null)].sort()).toEqual(["docs", "prompts"]);
  });
});

describe("document tree in the detail screen", () => {
  let container: HTMLDivElement;
  let selected: number[];
  let toggled: [string, boolean][];

  function render(selectedDocumentId: number, extra: Partial<DetailRenderOptions> = {}) {
    container.replaceChildren(
      renderProjectDetail(document, projectDetail(PROJECT, documents), {
        selectedDocumentId,
        timeZone: "UTC",
        onBack: () => {},
        onSelectDocument: (id) => selected.push(id),
        onToggleFolder: (path, open) => toggled.push([path, open]),
        scrollToBlock: () => {},
        ...extra,
      }),
    );
  }

  beforeEach(() => {
    container = document.createElement("div");
    document.body.append(container);
    selected = [];
    toggled = [];
  });

  afterEach(() => {
    container.remove();
  });

  it("renders the hierarchy vertically beside the document view", () => {
    render(idOf("docs/specs/001_a.md"));
    const area = container.querySelector(".document-area");
    expect(area?.children[0]?.classList.contains("documents")).toBe(true);
    expect(area?.children[1]?.classList.contains("document-view")).toBe(true);

    const tree = container.querySelector<HTMLElement>(".document-tree");
    const topLevel = [...(tree?.children ?? [])].map(
      (li) => li.querySelector<HTMLElement>(".document-entry, .document-folder")?.dataset.path,
    );
    expect(topLevel).toEqual(["agents.md", "CORE.md", "README.md", "docs", "prompts"]);
    const docsChildren = [...childrenOf(container, "docs").children].map(
      (li) => li.querySelector<HTMLElement>(".document-entry, .document-folder")?.dataset.path,
    );
    expect(docsChildren).toEqual(["docs/adr", "docs/design", "docs/specs", "docs/alpha.md", "docs/Zeta.md"]);

    const entry = container.querySelector<HTMLElement>('.document-entry[data-path="docs/specs/001_a.md"]');
    expect(entry?.textContent).toBe("001_a.md");
    expect(entry?.title).toBe("docs/specs/001_a.md");
  });

  it("opens the selected document's folders and the first level only", () => {
    render(idOf("docs/specs/001_a.md"));
    expect(isOpen(container, "docs")).toBe(true);
    expect(isOpen(container, "docs/specs")).toBe(true);
    expect(isOpen(container, "prompts")).toBe(true);
    expect(isOpen(container, "docs/adr")).toBe(false);
    expect(isOpen(container, "docs/design")).toBe(false);
    const current = container.querySelector<HTMLElement>(".document-entry.selected");
    expect(current?.dataset.path).toBe("docs/specs/001_a.md");
    expect(current?.getAttribute("aria-current")).toBe("true");
  });

  it("toggles a folder by click, Enter and Space and reports each change", () => {
    render(idOf("README.md"));
    const adr = folder(container, "docs/adr");
    expect(adr.tabIndex).toBe(0);
    expect(adr.getAttribute("role")).toBe("button");

    adr.click();
    expect(isOpen(container, "docs/adr")).toBe(true);
    expect(press(adr, "Enter").defaultPrevented).toBe(true);
    expect(isOpen(container, "docs/adr")).toBe(false);
    expect(press(adr, " ").defaultPrevented).toBe(true);
    expect(isOpen(container, "docs/adr")).toBe(true);
    expect(press(adr, "a").defaultPrevented).toBe(false);
    expect(isOpen(container, "docs/adr")).toBe(true);

    folder(container, "docs").click();
    expect(isOpen(container, "docs")).toBe(false);
    expect(toggled).toEqual([
      ["docs/adr", true],
      ["docs/adr", false],
      ["docs/adr", true],
      ["docs", false],
    ]);
    expect(selected).toEqual([]);
  });

  it("uses the remembered open folders instead of the initial ones", () => {
    render(idOf("docs/specs/001_a.md"), { openFolders: new Set(["docs/adr"]) });
    expect(isOpen(container, "docs")).toBe(false);
    expect(isOpen(container, "docs/specs")).toBe(false);
    expect(isOpen(container, "docs/adr")).toBe(true);
  });

  it("selects a document by its entry as before", () => {
    render(idOf("README.md"));
    container.querySelector<HTMLElement>('.document-entry[data-path="docs/adr/README.md"]')?.click();
    expect(selected).toEqual([idOf("docs/adr/README.md")]);
  });
});

describe("document tree in the viewer", () => {
  let container: HTMLDivElement;

  beforeEach(() => {
    container = document.createElement("div");
    document.body.append(container);
  });

  afterEach(() => {
    container.remove();
  });

  it("keeps toggled folders across document selection and shows the chosen document", async () => {
    const detail = projectDetail(PROJECT, documents);
    const gateway: ProjectGateway = {
      listProjects: () => Promise.resolve(list({ projects: [PROJECT] })),
      getProjectDetail: () => Promise.resolve(detail),
      openOrigin: () => Promise.resolve(),
    };
    const handle = mountViewer(container, {
      gateway,
      timeZone: "UTC",
      scrollToBlock: () => {},
    });
    await handle.ready;
    await handle.selectProject(PROJECT.id);

    expect(container.querySelector<HTMLElement>(".document-entry.selected")?.dataset.path).toBe("CORE.md");
    expect(isOpen(container, "docs/design")).toBe(false);
    folder(container, "docs/design").click();
    folder(container, "prompts").click();

    container.querySelector<HTMLElement>('.document-entry[data-path="docs/design/01_overview.md"]')?.click();
    const view = container.querySelector<HTMLElement>(".document-view");
    expect(view?.dataset.documentId).toBe(String(idOf("docs/design/01_overview.md")));
    expect(isOpen(container, "docs/design")).toBe(true);
    expect(isOpen(container, "prompts")).toBe(false);
    handle.dispose();
  });
});

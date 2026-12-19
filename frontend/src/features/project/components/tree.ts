import { buildDocumentTree, type DocumentTreeNode } from "../service.js";
import type { DocumentDetail } from "../schema.js";
import { button, el } from "../../../shared/dom.js";

export interface DocumentTreeOptions {
  selectedDocumentId: number | null;
  openFolders: ReadonlySet<string>;
  onSelectDocument: (documentId: number) => void;
  onToggleFolder: (path: string, open: boolean) => void;
}

const OPEN_MARKER = "▾";
const CLOSED_MARKER = "▸";
const TOGGLE_KEYS = new Set(["Enter", " "]);

function renderFolder(
  doc: Document,
  folder: Extract<DocumentTreeNode, { kind: "folder" }>,
  opts: DocumentTreeOptions,
): HTMLElement {
  const item = el(doc, "li", "tree-folder");
  // A div with role=button avoids the native button's own Enter/Space click doubling the toggle.
  const toggle = el(doc, "div", "document-folder");
  toggle.setAttribute("role", "button");
  toggle.tabIndex = 0;
  toggle.dataset.path = folder.path;
  toggle.title = folder.path;
  const marker = el(doc, "span", "folder-marker");
  marker.setAttribute("aria-hidden", "true");
  toggle.append(marker, el(doc, "span", "folder-name", folder.name));
  const children = renderLevel(doc, folder.children, opts);
  children.classList.add("document-tree-children");

  const apply = (open: boolean) => {
    toggle.setAttribute("aria-expanded", String(open));
    marker.textContent = open ? OPEN_MARKER : CLOSED_MARKER;
    children.hidden = !open;
  };
  const flip = () => {
    const open = children.hidden !== false;
    apply(open);
    opts.onToggleFolder(folder.path, open);
  };
  toggle.addEventListener("click", flip);
  toggle.addEventListener("keydown", (event) => {
    if (TOGGLE_KEYS.has(event.key)) {
      event.preventDefault();
      flip();
    }
  });
  apply(opts.openFolders.has(folder.path));
  item.append(toggle, children);
  return item;
}

function renderFile(doc: Document, document: DocumentDetail, name: string, opts: DocumentTreeOptions) {
  const item = el(doc, "li", "tree-file");
  const entry = button(doc, "document-entry", name, () => opts.onSelectDocument(document.id));
  entry.dataset.documentId = String(document.id);
  entry.dataset.path = document.relative_path;
  entry.title = document.relative_path;
  if (document.id === opts.selectedDocumentId) {
    entry.classList.add("selected");
    entry.setAttribute("aria-current", "true");
  }
  item.append(entry);
  return item;
}

function renderLevel(doc: Document, nodes: DocumentTreeNode[], opts: DocumentTreeOptions): HTMLUListElement {
  const list = el(doc, "ul", "document-list");
  for (const node of nodes) {
    list.append(
      node.kind === "folder" ? renderFolder(doc, node, opts) : renderFile(doc, node.document, node.name, opts),
    );
  }
  return list;
}

export function renderDocumentTree(
  doc: Document,
  documents: DocumentDetail[],
  opts: DocumentTreeOptions,
): HTMLUListElement {
  const tree = renderLevel(doc, buildDocumentTree(documents), opts);
  tree.classList.add("document-tree");
  return tree;
}

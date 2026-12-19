import { button, el } from "../../../shared/dom.js";
import { scanStateText } from "../../project/service.js";
import type { SearchResponse, SearchResult } from "../schema.js";
import {
  checkQuery,
  NO_RESULTS_TEXT,
  QUERY_TOO_LONG_TEXT,
  QUERY_TOO_SHORT_TEXT,
  searchErrorText,
} from "../service.js";

export interface SearchBoxOptions {
  className: string;
  label: string;
  search: (query: string) => Promise<SearchResponse>;
  onSelect: (result: SearchResult) => void;
}

export interface SearchBox {
  root: HTMLElement;
  input: HTMLInputElement;
  run(raw: string): Promise<void>;
  setStatus(text: string): void;
}

function renderResult(doc: Document, result: SearchResult, onSelect: () => void): HTMLElement {
  const item = el(doc, "li");
  const entry = button(doc, "search-result", "", onSelect);
  entry.dataset.documentId = String(result.document_id);
  entry.dataset.projectId = result.project_id;
  entry.dataset.matchLine = String(result.match_line);
  const head = el(doc, "span", "result-head");
  head.append(
    el(doc, "span", "result-project", result.project_name),
    el(doc, "span", "result-path", result.relative_path),
  );
  const state = scanStateText(result.root_scan_state);
  if (state !== null) {
    head.append(el(doc, "span", "badge badge-warn result-state", state));
  }
  entry.append(head, el(doc, "span", "result-excerpt", result.excerpt));
  item.append(entry);
  return item;
}

// Only the response to the latest query is shown; earlier responses that arrive late are dropped.
export function createSearchBox(doc: Document, opts: SearchBoxOptions): SearchBox {
  const root = el(doc, "div", `search-box ${opts.className}`);
  root.setAttribute("role", "search");
  const input = el(doc, "input", "search-input");
  input.type = "search";
  input.placeholder = opts.label;
  input.setAttribute("aria-label", opts.label);
  const status = el(doc, "p", "search-status");
  status.setAttribute("role", "status");
  const results = el(doc, "ul", "search-results");
  root.append(input, status, results);
  let sequence = 0;

  function setStatus(text: string) {
    status.textContent = text;
  }

  async function run(raw: string): Promise<void> {
    const request = ++sequence;
    const check = checkQuery(raw);
    if (check.kind !== "ok") {
      results.replaceChildren();
      setStatus(check.kind === "too_long" ? QUERY_TOO_LONG_TEXT : QUERY_TOO_SHORT_TEXT);
      return;
    }
    setStatus("検索中…");
    let response: SearchResponse;
    try {
      response = await opts.search(check.query);
    } catch (error) {
      if (request === sequence) {
        results.replaceChildren();
        setStatus(searchErrorText(error));
      }
      return;
    }
    if (request !== sequence) {
      return;
    }
    results.replaceChildren(
      ...response.results.map((result) => renderResult(doc, result, () => opts.onSelect(result))),
    );
    setStatus(response.results.length === 0 ? NO_RESULTS_TEXT : `${response.results.length} 件`);
  }

  input.addEventListener("input", () => void run(input.value));
  input.addEventListener("keydown", (event) => {
    if (event.key === "Enter") {
      event.preventDefault();
      void run(input.value);
    }
  });
  return { root, input, run, setStatus };
}

export interface SearchModal {
  root: HTMLElement;
  box: SearchBox;
  open(): void;
  close(): void;
  isOpen(): boolean;
}

export function createSearchModal(doc: Document, box: SearchBox): SearchModal {
  const root = el(doc, "div", "search-modal");
  root.hidden = true;
  const dialog = el(doc, "div", "search-dialog");
  dialog.setAttribute("role", "dialog");
  dialog.setAttribute("aria-modal", "true");
  dialog.setAttribute("aria-label", "検索");
  dialog.append(box.root);
  root.append(dialog);

  function close() {
    root.hidden = true;
  }
  root.addEventListener("click", (event) => {
    if (event.target === root) {
      close();
    }
  });
  root.addEventListener("keydown", (event) => {
    if (event.key === "Escape") {
      close();
    }
  });
  return {
    root,
    box,
    open() {
      root.hidden = false;
      box.input.focus();
      box.input.select();
    },
    close,
    isOpen: () => !root.hidden,
  };
}

export function installSearchShortcut(target: Document, open: () => void): () => void {
  const handler = (event: KeyboardEvent) => {
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "k") {
      event.preventDefault();
      open();
    }
  };
  target.addEventListener("keydown", handler);
  return () => target.removeEventListener("keydown", handler);
}

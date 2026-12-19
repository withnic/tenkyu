import { button, el } from "../../../shared/dom.js";
import type { RootEditResult, RootSettingsDTO, SettingsGateway } from "../schema.js";
import {
  canEdit,
  canRemove,
  classifySettingsError,
  configErrorText,
  environmentText,
  exclusionText,
  HAYATE_MANAGED_TEXT,
  hayateStateText,
  rootStateText,
  SAVED_SCAN_FAILED_TEXT,
  SAVED_TEXT,
  SAVING_TEXT,
  SETTINGS_LOAD_FAILED_TEXT,
  SETTINGS_TITLE,
  sourceText,
} from "../service.js";

export interface SettingsPanelOptions {
  gateway: SettingsGateway;
  // Called after a saved edit so the list and rescan status can follow.
  onEdited?: (result: RootEditResult) => Promise<void> | void;
}

export interface SettingsPanel {
  root: HTMLElement;
  open(): Promise<void>;
  close(): void;
  // Resolves when the in-flight load or edit finishes; for tests.
  idle(): Promise<void>;
}

export function createSettingsPanel(doc: Document, opts: SettingsPanelOptions): SettingsPanel {
  const root = el(doc, "div", "settings-modal");
  root.hidden = true;
  const dialog = el(doc, "div", "settings-dialog");
  dialog.setAttribute("role", "dialog");
  dialog.setAttribute("aria-modal", "true");
  dialog.setAttribute("aria-label", SETTINGS_TITLE);
  root.append(dialog);

  const input = el(doc, "input", "settings-path-input");
  input.type = "text";
  input.setAttribute("aria-label", "ルートのパス");
  input.placeholder = "C:\\Users\\me\\projects または \\\\wsl.localhost\\Ubuntu\\home\\me";

  let settings: RootSettingsDTO | null = null;
  let loadError: string | null = null;
  let status: string | null = null;
  let error: string | null = null;
  let busy = false;
  let pending: Promise<void> = Promise.resolve();

  function track(work: Promise<void>): Promise<void> {
    pending = work;
    return work;
  }

  function render() {
    const nodes: HTMLElement[] = [];
    const header = el(doc, "header", "settings-header");
    header.append(el(doc, "h2", undefined, SETTINGS_TITLE), button(doc, "settings-close", "閉じる", close));
    nodes.push(header);
    if (loadError !== null) {
      nodes.push(el(doc, "p", "notice notice-error settings-load-error", loadError));
    }
    if (settings !== null) {
      const configError = configErrorText(settings);
      if (configError !== null) {
        nodes.push(el(doc, "p", "notice notice-error settings-config-error", configError));
      }
      nodes.push(renderRoots(settings), renderHayate(settings));
    }
    nodes.push(renderAddForm());
    if (status !== null) {
      const node = el(doc, "p", "notice settings-status", status);
      node.setAttribute("role", "status");
      nodes.push(node);
    }
    if (error !== null) {
      const node = el(doc, "p", "notice notice-error settings-error", error);
      node.setAttribute("role", "alert");
      nodes.push(node);
    }
    dialog.replaceChildren(...nodes);
  }

  function renderRoots(current: RootSettingsDTO): HTMLElement {
    const section = el(doc, "section", "settings-roots");
    section.append(el(doc, "h3", undefined, "ルート"));
    if (current.roots.length === 0) {
      section.append(el(doc, "p", "settings-roots-empty", "ルートはまだありません。"));
      return section;
    }
    const table = el(doc, "table", "settings-root-table");
    const headRow = el(doc, "tr");
    for (const title of ["出どころ", "環境", "パス", "状態", ""]) {
      headRow.append(el(doc, "th", undefined, title));
    }
    const head = el(doc, "thead");
    head.append(headRow);
    const body = el(doc, "tbody");
    for (const entry of current.roots) {
      const row = el(doc, "tr", "settings-root-row");
      row.dataset.source = entry.source;
      const action = el(doc, "td", "settings-root-action");
      if (canRemove(entry)) {
        const remove = button(doc, "settings-remove", "削除", () => void removeRoot(entry.path));
        remove.disabled = busy || !canEdit(current);
        action.append(remove);
      } else {
        action.append(el(doc, "span", "settings-managed", HAYATE_MANAGED_TEXT));
      }
      row.append(
        el(doc, "td", "settings-root-source", sourceText(entry)),
        el(doc, "td", "settings-root-env", environmentText(entry)),
        el(doc, "td", "settings-root-path", entry.path),
        el(doc, "td", "settings-root-state", rootStateText(entry)),
        action,
      );
      body.append(row);
    }
    table.append(head, body);
    section.append(table);
    return section;
  }

  function renderHayate(current: RootSettingsDTO): HTMLElement {
    const section = el(doc, "section", "settings-hayate");
    section.append(
      el(doc, "h3", undefined, "hayate"),
      el(doc, "p", "settings-hayate-path", `ファイル: ${current.hayate.path}`),
      el(doc, "p", "settings-hayate-state", `状態: ${hayateStateText(current.hayate)}`),
    );
    if (current.hayate.excluded.length > 0) {
      const list = el(doc, "ul", "settings-hayate-excluded");
      for (const exclusion of current.hayate.excluded) {
        list.append(el(doc, "li", undefined, exclusionText(exclusion)));
      }
      section.append(list);
    }
    return section;
  }

  function renderAddForm(): HTMLElement {
    const form = el(doc, "div", "settings-add");
    const disabled = busy || !canEdit(settings);
    input.disabled = disabled;
    const pick = button(doc, "settings-pick", "フォルダを選ぶ", () => void pickFolder());
    pick.disabled = disabled;
    const add = button(doc, "settings-add-button", "追加", () => void addRoot());
    add.disabled = disabled;
    form.append(input, pick, add);
    return form;
  }

  async function reload(): Promise<void> {
    try {
      settings = await opts.gateway.getRootSettings();
      loadError = null;
    } catch {
      loadError = SETTINGS_LOAD_FAILED_TEXT;
    }
  }

  async function runExclusive(work: () => Promise<void>): Promise<void> {
    if (busy) {
      return;
    }
    busy = true;
    render();
    try {
      await work();
    } finally {
      busy = false;
      render();
    }
  }

  function edit(call: (revision: string) => Promise<RootEditResult>, onSaved?: () => void) {
    return track(
      runExclusive(async () => {
        if (settings === null) {
          return;
        }
        error = null;
        status = SAVING_TEXT;
        render();
        let result: RootEditResult;
        try {
          result = await call(settings.revision);
        } catch (cause) {
          const failure = classifySettingsError(cause);
          status = null;
          error = failure.text;
          if (failure.reload) {
            await reload();
          }
          return;
        }
        settings = result.settings;
        status = result.scan_error === null ? SAVED_TEXT : SAVED_SCAN_FAILED_TEXT;
        onSaved?.();
        await opts.onEdited?.(result);
      }),
    );
  }

  function addRoot(): Promise<void> {
    const path = input.value;
    return edit(
      (revision) => opts.gateway.addRoot(path, revision),
      () => {
        input.value = "";
      },
    );
  }

  function removeRoot(path: string): Promise<void> {
    return edit((revision) => opts.gateway.removeRoot(path, revision));
  }

  function pickFolder(): Promise<void> {
    return track(
      runExclusive(async () => {
        error = null;
        try {
          const path = await opts.gateway.pickFolder();
          if (path !== "") {
            input.value = path;
          }
        } catch {
          error = "フォルダ選択ダイアログを開けませんでした。";
        }
      }),
    );
  }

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

  function open(): Promise<void> {
    root.hidden = false;
    status = null;
    error = null;
    return track(runExclusive(reload));
  }

  render();
  return { root, open, close, idle: () => pending };
}

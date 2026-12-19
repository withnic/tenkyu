// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as projectBindings from "../../../bindings/tenkyu/internal/presentation/projectservice.js";
import * as bindings from "../../../bindings/tenkyu/internal/presentation/settingsservice.js";
import {
  ConfigErrorDTO,
  HayateExclusionDTO,
  HayateSettingsDTO,
  RootEditResult,
  RootSettingEntryDTO,
  RootSettingsDTO,
  TriggerScanResult,
} from "../../../bindings/tenkyu/internal/presentation/models.js";
import {
  Environment,
  HayateExclusionReason,
  HayateState,
  RootSource,
} from "../../../bindings/tenkyu/internal/features/scan/models.js";
import { mountViewer } from "../project/components/viewer.js";
import { createProjectGateway } from "../project/repository.js";
import { list, project, root } from "../project/testing/fixtures.js";
import { SCAN_DONE_TEXT, SCAN_FAILED_TEXT } from "../scan/service.js";
import { createSettingsPanel } from "./components/panel.js";
import { createSettingsGateway } from "./repository.js";
import { HAYATE_MANAGED_TEXT, SAVED_SCAN_FAILED_TEXT, SAVED_TEXT } from "./service.js";

vi.mock("../../../bindings/tenkyu/internal/presentation/settingsservice.js", () => ({
  GetRootSettings: vi.fn(),
  AddRoot: vi.fn(),
  RemoveRoot: vi.fn(),
  PickFolder: vi.fn(),
}));
vi.mock("../../../bindings/tenkyu/internal/presentation/projectservice.js", () => ({
  ListProjects: vi.fn(),
  GetProjectDetail: vi.fn(),
  ToggleTask: vi.fn(),
}));

const getRootSettings = vi.mocked(bindings.GetRootSettings);
const addRoot = vi.mocked(bindings.AddRoot);
const removeRoot = vi.mocked(bindings.RemoveRoot);
const pickFolder = vi.mocked(bindings.PickFolder);
const listProjects = vi.mocked(projectBindings.ListProjects);

const CONFIG_PATH = "C:\\Users\\me\\AppData\\Roaming\\tenkyu\\config.jsonc";
const HAYATE_PATH = "C:\\Users\\me\\.hayate.jsonc";
const CFG_ROOT = "C:\\Users\\me\\projects";
const HAYATE_ROOT = "\\\\wsl.localhost\\Ubuntu\\home\\me\\src";
const INNER_ROOT = "C:\\Users\\me\\projects\\inner";

function settingsOf(overrides: Partial<RootSettingsDTO> = {}): RootSettingsDTO {
  return new RootSettingsDTO({
    config_path: CONFIG_PATH,
    config_error: null,
    revision: "rev-1",
    roots: [
      new RootSettingEntryDTO({
        source: RootSource.RootSourceConfig,
        environment: Environment.EnvironmentWindows,
        path: CFG_ROOT,
        scanned: true,
        covered_by: "",
      }),
      new RootSettingEntryDTO({
        source: RootSource.RootSourceHayate,
        environment: Environment.EnvironmentWSL2,
        path: HAYATE_ROOT,
        scanned: true,
        covered_by: "",
      }),
      new RootSettingEntryDTO({
        source: RootSource.RootSourceHayate,
        environment: Environment.EnvironmentWindows,
        path: INNER_ROOT,
        scanned: false,
        covered_by: CFG_ROOT,
      }),
    ],
    hayate: new HayateSettingsDTO({
      path: HAYATE_PATH,
      state: HayateState.HayateStateLoaded,
      error: "",
      excluded: [
        new HayateExclusionDTO({
          number: 4,
          reason: HayateExclusionReason.HayateExcludedMissingDistro,
          detail: "",
        }),
      ],
    }),
    ...overrides,
  });
}

function editResult(settings: RootSettingsDTO, scanOk = true): RootEditResult {
  return new RootEditResult({
    settings,
    scan: scanOk ? new TriggerScanResult({ roots: [] }) : null,
    scan_error: scanOk ? null : { code: "io_error" as never, message: "boom" },
  });
}

function ipcError(code: string, reason_code?: string, detail?: string): Error {
  return Object.assign(new Error(code), { cause: { code, reason_code, detail, message: "x" } });
}

// Generated bindings return CancellablePromise; a plain Promise is enough here.
function promiseOf<T>(value: T): never {
  return Promise.resolve(value) as never;
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

function q<T extends HTMLElement = HTMLElement>(container: ParentNode, selector: string): T {
  const node = container.querySelector<T>(selector);
  if (node === null) {
    throw new Error(`missing ${selector}`);
  }
  return node;
}

function texts(container: ParentNode, selector: string): string[] {
  return [...container.querySelectorAll(selector)].map((node) => node.textContent ?? "");
}

async function settle() {
  await new Promise((resolve) => setTimeout(resolve, 0));
}

describe("T8 settings screen", () => {
  let container: HTMLElement;

  beforeEach(() => {
    container = document.createElement("div");
    document.body.append(container);
    getRootSettings.mockReturnValue(promiseOf(settingsOf()));
  });

  afterEach(() => {
    container.remove();
    vi.clearAllMocks();
  });

  async function openPanel(onEdited?: (result: RootEditResult) => void) {
    const panel = createSettingsPanel(document, { gateway: createSettingsGateway(), onEdited });
    container.append(panel.root);
    await panel.open();
    return panel;
  }

  it("lists source, environment, path and state with hayate status (AC04)", async () => {
    const panel = await openPanel();
    expect(panel.root.hidden).toBe(false);
    const rows = [...panel.root.querySelectorAll(".settings-root-row")].map((row) =>
      [...row.querySelectorAll("td")].map((cell) => cell.textContent),
    );
    expect(rows).toEqual([
      ["tenkyu", "Windows", CFG_ROOT, "走査対象", "削除"],
      ["hayate", "WSL", HAYATE_ROOT, "走査対象", HAYATE_MANAGED_TEXT],
      ["hayate", "Windows", INNER_ROOT, `${CFG_ROOT} に含まれる`, HAYATE_MANAGED_TEXT],
    ]);
    expect(q(panel.root, ".settings-hayate-path").textContent).toBe(`ファイル: ${HAYATE_PATH}`);
    expect(q(panel.root, ".settings-hayate-state").textContent).toBe("状態: 読み込み済み");
    expect(texts(panel.root, ".settings-hayate-excluded li")).toEqual([
      "hayate の 4 番目: distro がありません",
    ]);
  });

  it("shows no remove button on hayate rows (AC06)", async () => {
    const panel = await openPanel();
    for (const row of panel.root.querySelectorAll<HTMLElement>(".settings-root-row")) {
      const hasRemove = row.querySelector(".settings-remove") !== null;
      expect(hasRemove).toBe(row.dataset.source === "config");
    }
  });

  it("shows hayate missing and error states", async () => {
    getRootSettings.mockReturnValueOnce(
      promiseOf(
        settingsOf({
          hayate: new HayateSettingsDTO({
            path: HAYATE_PATH,
            state: HayateState.HayateStateError,
            error: "invalid character",
            excluded: [],
          }),
        }),
      ),
    );
    const panel = await openPanel();
    expect(q(panel.root, ".settings-hayate-state").textContent).toBe("状態: エラー（invalid character）");
    getRootSettings.mockReturnValueOnce(
      promiseOf(
        settingsOf({
          hayate: new HayateSettingsDTO({
            path: HAYATE_PATH,
            state: HayateState.HayateStateMissing,
            error: "",
            excluded: [],
          }),
        }),
      ),
    );
    await panel.open();
    expect(q(panel.root, ".settings-hayate-state").textContent).toBe("状態: ファイルなし");
  });

  it("puts the picked folder in the input and keeps it on cancel (AC05)", async () => {
    const panel = await openPanel();
    pickFolder.mockReturnValueOnce(promiseOf("\\\\wsl.localhost\\Ubuntu\\home\\me\\new"));
    q(panel.root, ".settings-pick").click();
    await panel.idle();
    const input = q<HTMLInputElement>(panel.root, ".settings-path-input");
    expect(input.value).toBe("\\\\wsl.localhost\\Ubuntu\\home\\me\\new");
    pickFolder.mockReturnValueOnce(promiseOf(""));
    q(panel.root, ".settings-pick").click();
    await panel.idle();
    expect(input.value).toBe("\\\\wsl.localhost\\Ubuntu\\home\\me\\new");
  });

  it("adds a typed path with the revision and refreshes the list (AC05)", async () => {
    const edited: RootEditResult[] = [];
    const panel = await openPanel((result) => {
      edited.push(result);
    });
    const added = new RootSettingEntryDTO({
      source: RootSource.RootSourceConfig,
      environment: Environment.EnvironmentWindows,
      path: "D:\\work",
      scanned: true,
      covered_by: "",
    });
    const next = settingsOf({ revision: "rev-2", roots: [...settingsOf().roots, added] });
    addRoot.mockReturnValueOnce(promiseOf(editResult(next)));
    const input = q<HTMLInputElement>(panel.root, ".settings-path-input");
    input.value = "D:\\work";
    q(panel.root, ".settings-add-button").click();
    await panel.idle();
    expect(addRoot).toHaveBeenCalledWith("D:\\work", "rev-1");
    expect(texts(panel.root, ".settings-root-path")).toContain("D:\\work");
    expect(q(panel.root, ".settings-status").textContent).toBe(SAVED_TEXT);
    expect(input.value).toBe("");
    expect(edited).toHaveLength(1);
  });

  it("removes a tenkyu root and reports a failed rescan after the save (AC06)", async () => {
    const panel = await openPanel();
    const next = settingsOf({ revision: "rev-2", roots: settingsOf().roots.slice(1) });
    removeRoot.mockReturnValueOnce(promiseOf(editResult(next, false)));
    q(panel.root, ".settings-remove").click();
    await panel.idle();
    expect(removeRoot).toHaveBeenCalledWith(CFG_ROOT, "rev-1");
    expect(texts(panel.root, ".settings-root-path")).not.toContain(CFG_ROOT);
    expect(q(panel.root, ".settings-status").textContent).toBe(SAVED_SCAN_FAILED_TEXT);
  });

  it.each([
    ["invalid_input", "invalid_path", "", "このパスはルートにできません"],
    ["invalid_input", "duplicate_root", CFG_ROOT, `すでに登録されています（${CFG_ROOT}）。`],
    ["invalid_input", "contained_root", CFG_ROOT, `登録済みのルート ${CFG_ROOT} と重なっています。`],
    ["invalid_input", "hayate_root", HAYATE_ROOT, `hayate のルート ${HAYATE_ROOT} で走査済みです。`],
    ["not_found", "not_registered", "", "このルートは tenkyu の設定にありません。"],
    ["conflict", "revision_mismatch", "", "設定ファイルが外部で変更されました"],
    ["io_error", undefined, "", "保存できませんでした"],
  ])("shows the reason for %s/%s (AC07)", async (code, reason, detail, expected) => {
    const panel = await openPanel();
    addRoot.mockReturnValueOnce(Promise.reject(ipcError(code, reason, detail)) as never);
    q<HTMLInputElement>(panel.root, ".settings-path-input").value = "X:\\bad";
    q(panel.root, ".settings-add-button").click();
    await panel.idle();
    expect(q(panel.root, ".settings-error").textContent).toContain(expected);
    expect(panel.root.querySelector(".settings-status")).toBeNull();
  });

  it("re-reads settings after a conflict so the next edit uses the new revision", async () => {
    const panel = await openPanel();
    addRoot.mockReturnValueOnce(Promise.reject(ipcError("conflict", "revision_mismatch")) as never);
    getRootSettings.mockReturnValueOnce(promiseOf(settingsOf({ revision: "rev-ext" })));
    q<HTMLInputElement>(panel.root, ".settings-path-input").value = "D:\\a";
    q(panel.root, ".settings-add-button").click();
    await panel.idle();
    expect(getRootSettings).toHaveBeenCalledTimes(2);
    addRoot.mockReturnValueOnce(promiseOf(editResult(settingsOf({ revision: "rev-3" }))));
    q(panel.root, ".settings-add-button").click();
    await panel.idle();
    expect(addRoot).toHaveBeenLastCalledWith("D:\\a", "rev-ext");
  });

  it("disables add and remove while config.jsonc has an error (AC09)", async () => {
    getRootSettings.mockReturnValueOnce(
      promiseOf(
        settingsOf({
          config_error: new ConfigErrorDTO({ kind: "syntax", message: "invalid character '}'" }),
          roots: [],
        }),
      ),
    );
    const panel = await openPanel();
    const error = q(panel.root, ".settings-config-error").textContent ?? "";
    expect(error).toContain("invalid character '}'");
    expect(error).toContain(CONFIG_PATH);
    expect(q<HTMLButtonElement>(panel.root, ".settings-add-button").disabled).toBe(true);
    expect(q<HTMLButtonElement>(panel.root, ".settings-pick").disabled).toBe(true);
    expect(q<HTMLInputElement>(panel.root, ".settings-path-input").disabled).toBe(true);
    q(panel.root, ".settings-add-button").click();
    await panel.idle();
    expect(addRoot).not.toHaveBeenCalled();
  });

  it("sends one request for a double click while the save is pending", async () => {
    const panel = await openPanel();
    const pending = deferred<RootEditResult>();
    addRoot.mockReturnValueOnce(pending.promise as never);
    q<HTMLInputElement>(panel.root, ".settings-path-input").value = "D:\\a";
    const add = q(panel.root, ".settings-add-button");
    add.click();
    add.click();
    q(panel.root, ".settings-add-button").click();
    expect(q<HTMLButtonElement>(panel.root, ".settings-remove").disabled).toBe(true);
    pending.resolve(editResult(settingsOf({ revision: "rev-2" })));
    await panel.idle();
    expect(addRoot).toHaveBeenCalledTimes(1);
  });

  it("opens from the header and the empty-state guide, and refreshes list and rescan status", async () => {
    const empty = list({ roots: [], projects: [] });
    const filled = list({ roots: [root({})], projects: [project({ id: "1".repeat(32), name: "alpha" })] });
    listProjects.mockReturnValueOnce(promiseOf(empty)).mockReturnValueOnce(promiseOf(filled));
    const handle = mountViewer(container, {
      gateway: createProjectGateway(),
      settings: createSettingsGateway(),
      timeZone: "UTC",
    });
    await handle.ready;
    const panel = handle.settings;
    if (panel === null) {
      throw new Error("settings panel not mounted");
    }
    expect(panel.root.hidden).toBe(true);
    q(container, ".setup-guide .setup-open-settings").click();
    await panel.idle();
    expect(panel.root.hidden).toBe(false);
    panel.close();
    q(container, ".toolbar .settings-button").click();
    await panel.idle();
    expect(panel.root.hidden).toBe(false);
    expect(getRootSettings).toHaveBeenCalledTimes(2);

    addRoot.mockReturnValueOnce(promiseOf(editResult(settingsOf({ revision: "rev-2" }))));
    q<HTMLInputElement>(panel.root, ".settings-path-input").value = "D:\\a";
    q(panel.root, ".settings-add-button").click();
    await panel.idle();
    await settle();
    expect(listProjects).toHaveBeenCalledTimes(2);
    expect(texts(container, ".scan-status p")).toEqual([SCAN_DONE_TEXT]);
    expect(texts(container, ".project-name")).toContain("alpha");

    listProjects.mockReturnValueOnce(promiseOf(filled));
    removeRoot.mockReturnValueOnce(promiseOf(editResult(settingsOf({ revision: "rev-3" }), false)));
    q(panel.root, ".settings-remove").click();
    await panel.idle();
    await settle();
    expect(texts(container, ".scan-status p")).toEqual([SCAN_FAILED_TEXT]);
  });
});

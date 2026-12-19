// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { mountViewer, type ViewerHandle } from "../project/components/viewer.js";
import type { ProjectDetail, ProjectGateway, ProjectList } from "../project/schema.js";
import { ScanState } from "../project/testing/fixtures.js";
import { TriggerScanResult, RootScanResultDTO, ScanFailureDTO } from "../../../bindings/tenkyu/internal/presentation/models.js";
import type { ScanGateway } from "../scan/schema.js";
import type { SearchGateway, SearchResponse } from "../search/schema.js";
import type { TaskGateway, ToggleRequest, ToggleResult } from "./schema.js";
import {
  CONFLICT_TEXT,
  editReasonText,
  OFFLINE_TEXT,
  PENDING_RECONCILE_TEXT,
  READ_ONLY_PREFIX,
  REPLACE_OUTCOME_UNKNOWN_TEXT,
  SAVED_PENDING_INDEX_TEXT,
} from "./service.js";
import {
  ALPHA_DOC,
  ALPHA_ID,
  alpha,
  alphaDetail,
  click,
  type Deferred,
  deferred,
  fixtureList,
  flush,
  GAMMA_ID,
  gammaDetail,
  ipcError,
  REV_A,
  REV_B,
  result,
  TASK_OFFSET,
  taskBox,
  typeInto,
} from "./testing/harness.js";

const EDIT_REASONS: [string, string][] = [
  ["capability_unchecked", "WSL の編集能力をまだ確認していません"],
  ["boundary_check_failed", "文書が許可範囲内にあることを確認できません"],
  ["attributes_unavailable", "WSL の共有またはボリュームの属性を取得できません"],
  ["attributes_missing", "WSL の構成を識別するための属性が不足しています"],
  ["configuration_not_allowlisted", "この WSL 構成では安全な保存を確認できていません"],
];

interface Fakes {
  projects: ProjectGateway & { listCalls: number; detailCalls: string[] };
  details: Map<string, ProjectDetail>;
  list: { value: ProjectList };
  toggles: ToggleRequest[];
  toggleImpl: (request: ToggleRequest) => Promise<ToggleResult>;
  scanImpl: () => Promise<TriggerScanResult>;
  searchImpl: (query: string) => Promise<SearchResponse>;
}

function makeFakes(): Fakes {
  const details = new Map<string, ProjectDetail>([
    [ALPHA_ID, alphaDetail()],
    [GAMMA_ID, gammaDetail()],
  ]);
  const listBox = { value: fixtureList };
  const fakes: Fakes = {
    details,
    list: listBox,
    toggles: [],
    toggleImpl: async (r) => ({ ...r, revision: REV_B, changed: true }),
    scanImpl: async () => new TriggerScanResult({ roots: [] }),
    searchImpl: async () => ({ results: [] }),
    projects: {
      listCalls: 0,
      detailCalls: [],
      async listProjects() {
        fakes.projects.listCalls++;
        return listBox.value;
      },
      async getProjectDetail(id: string) {
        fakes.projects.detailCalls.push(id);
        const detail = details.get(id);
        if (detail === undefined) {
          throw new Error("not found");
        }
        return detail;
      },
      async openOrigin() {},
    },
  };
  return fakes;
}

function gateways(fakes: Fakes): { tasks: TaskGateway; scan: ScanGateway; search: SearchGateway } {
  return {
    tasks: {
      toggleTask(request) {
        fakes.toggles.push(request);
        return fakes.toggleImpl(request);
      },
    },
    scan: { triggerScan: () => fakes.scanImpl() },
    search: { search: (q) => fakes.searchImpl(q) },
  };
}

function failureText(container: HTMLElement): string | null | undefined {
  return container.querySelector(".task-failure-text")?.textContent;
}

describe("T-UI-01 search and task interaction states", () => {
  let container: HTMLElement;
  let fakes: Fakes;
  let handle: ViewerHandle | null;

  beforeEach(() => {
    container = document.createElement("div");
    document.body.append(container);
    fakes = makeFakes();
    handle = null;
  });

  afterEach(() => {
    handle?.dispose();
    container.remove();
    vi.restoreAllMocks();
  });

  async function mount(projectId: string = ALPHA_ID) {
    handle = mountViewer(container, { gateway: fakes.projects, timeZone: "UTC", scrollToBlock: () => {}, ...gateways(fakes) });
    await handle.ready;
    await handle.selectProject(projectId);
    return handle;
  }

  it("shows only the latest query when responses arrive out of order", async () => {
    const pending = new Map<string, Deferred<SearchResponse>>();
    fakes.searchImpl = (q) => {
      const d = deferred<SearchResponse>();
      pending.set(q, d);
      return d.promise;
    };
    await mount();
    const input = container.querySelector(".search-bar .search-input");
    typeInto(input, "進捗");
    typeInto(input, "進捗表");
    pending.get("進捗表")?.resolve({ results: [result({ excerpt: "新しい結果" })] });
    await flush();
    pending.get("進捗")?.resolve({ results: [result({ excerpt: "古い結果" }), result({ document_id: 99 })] });
    await flush();
    const excerpts = [...container.querySelectorAll(".search-bar .result-excerpt")].map((n) => n.textContent);
    expect(excerpts).toEqual(["新しい結果"]);
  });

  it("marks results from offline roots", async () => {
    fakes.searchImpl = async () => ({ results: [result({ root_scan_state: ScanState.ScanStateOffline })] });
    await mount();
    typeInto(container.querySelector(".search-bar .search-input"), "進捗");
    await flush();
    expect(container.querySelector(".search-bar .result-state")?.textContent).toContain("オフライン");
  });

  it("sends one toggle for a double click and refreshes progress after success", async () => {
    const reply = deferred<ToggleResult>();
    fakes.toggleImpl = () => reply.promise;
    await mount();
    expect(container.querySelector(".project-progress")?.textContent).toBe("タスク 0/1（0%）");
    click(taskBox(container));
    click(taskBox(container));
    expect(fakes.toggles).toEqual([
      { document_id: ALPHA_DOC, revision: REV_A, marker_offset: TASK_OFFSET, done: true },
    ]);
    expect(taskBox(container).disabled).toBe(true);

    fakes.details.set(
      ALPHA_ID,
      alphaDetail({ done: true, revision: REV_B }, { ...alpha, completed_tasks: 1, progress_percent: 100 } as typeof alpha),
    );
    const listBefore = fakes.projects.listCalls;
    reply.resolve({ document_id: ALPHA_DOC, revision: REV_B, marker_offset: TASK_OFFSET, done: true, changed: true });
    await flush();
    expect(fakes.projects.listCalls).toBe(listBefore + 1);
    expect(container.querySelector(".project-progress")?.textContent).toBe("タスク 1/1（100%）");
    expect(taskBox(container).checked).toBe(true);
    expect(taskBox(container).disabled).toBe(false);
    expect(fakes.toggles).toHaveLength(1);
  });

  it("shows conflict with a reload that clears it, and offline with a resync", async () => {
    fakes.toggleImpl = async () => {
      throw ipcError("conflict");
    };
    await mount();
    click(taskBox(container));
    await flush();
    expect(failureText(container)).toBe(CONFLICT_TEXT);
    expect(taskBox(container).disabled).toBe(true);
    fakes.details.set(ALPHA_ID, alphaDetail({ revision: REV_B }));
    click(container.querySelector(".task-failure .reload-button"));
    await flush();
    expect(container.querySelector(".task-failure")).toBeNull();
    expect(taskBox(container).disabled).toBe(false);

    fakes.toggleImpl = async () => {
      throw ipcError("offline");
    };
    click(taskBox(container));
    await flush();
    expect(failureText(container)).toBe(OFFLINE_TEXT);
    expect(container.querySelector(".task-failure .resync-button")).not.toBeNull();
    expect(fakes.toggles.at(-1)?.revision).toBe(REV_B);
  });

  it("shows the same design 02 §5 text for read-only details and direct permission_denied", async () => {
    for (const [code, text] of EDIT_REASONS) {
      expect(editReasonText(code)).toBe(text);
      fakes.details.set(GAMMA_ID, gammaDetail({ editable: false, reason: code }));
      const h = await mount(GAMMA_ID);
      click([...container.querySelectorAll<HTMLElement>(".document-entry")].find((n) => n.dataset.path === "docs/progress.md"));
      expect(container.querySelector(".read-only")?.textContent).toBe(`${READ_ONLY_PREFIX}${text}`);
      expect(taskBox(container).disabled).toBe(true);
      click(taskBox(container));
      expect(fakes.toggles).toHaveLength(0);
      h.dispose();

      fakes.details.set(ALPHA_ID, alphaDetail());
      fakes.toggleImpl = async () => {
        throw ipcError("permission_denied", code);
      };
      await mount(ALPHA_ID);
      click(taskBox(container));
      await flush();
      expect(failureText(container)).toBe(text);
      expect(taskBox(container).disabled).toBe(true);
      handle?.dispose();
      fakes.toggles.length = 0;
    }
  });

  it("shows saved_pending_index as saved with a resync until update_pending clears", async () => {
    fakes.toggleImpl = async () => {
      fakes.details.set(ALPHA_ID, alphaDetail({ pending: true }));
      throw ipcError("saved_pending_index");
    };
    await mount();
    click(taskBox(container));
    await flush();
    expect(failureText(container)).toBe(SAVED_PENDING_INDEX_TEXT);
    expect(container.querySelector(".task-failure .resync-button")).not.toBeNull();
    expect(taskBox(container).disabled).toBe(true);

    fakes.details.set(ALPHA_ID, alphaDetail({ done: true, revision: REV_B }));
    click(container.querySelector(".task-failure .resync-button"));
    await flush();
    expect(container.querySelector(".task-failure")).toBeNull();
    expect(taskBox(container).checked).toBe(true);
    expect(taskBox(container).disabled).toBe(false);
  });

  it("guides a resync for update_pending_reconcile", async () => {
    fakes.toggleImpl = async () => {
      fakes.details.set(ALPHA_ID, alphaDetail({ pending: true }));
      throw ipcError("conflict", "update_pending_reconcile");
    };
    await mount();
    click(taskBox(container));
    await flush();
    expect(failureText(container)).toBe(PENDING_RECONCILE_TEXT);
    expect(container.querySelector(".task-failure .resync-button")).not.toBeNull();
    expect(taskBox(container).disabled).toBe(true);
  });

  it("keeps the unknown-outcome guidance, disabled checks and confirmed view until update_pending is false", async () => {
    fakes.toggleImpl = async () => {
      // The pending index still holds the pre-replace state, but a different revision must not be shown.
      fakes.details.set(ALPHA_ID, alphaDetail({ pending: true, done: true, revision: REV_B }));
      throw ipcError("io_error", "replace_outcome_unknown");
    };
    await mount();
    click(taskBox(container));
    await flush();
    const detailCallsAfterFailure = fakes.projects.detailCalls.length;
    expect(detailCallsAfterFailure).toBeGreaterThanOrEqual(2);
    const expectHeld = () => {
      expect(failureText(container)).toBe(REPLACE_OUTCOME_UNKNOWN_TEXT);
      expect(container.querySelector(".task-failure .resync-button")).not.toBeNull();
      expect(taskBox(container).disabled).toBe(true);
      expect(taskBox(container).checked).toBe(false);
    };
    expectHeld();

    // Another root scanned fine; the target document still awaits reconciliation.
    fakes.scanImpl = async () =>
      new TriggerScanResult({
        roots: [new RootScanResultDTO({ display_path: "D:\\other", reached: true, state: ScanState.ScanStateReady })],
      });
    click(container.querySelector(".task-failure .resync-button"));
    await flush();
    expectHeld();

    // The target document's root scanned partially; reconciliation was deferred.
    fakes.scanImpl = async () =>
      new TriggerScanResult({
        roots: [
          new RootScanResultDTO({
            display_path: "D:\\projects",
            reached: true,
            state: ScanState.ScanStatePartial,
            failures: [new ScanFailureDTO({ scope: "alpha/docs/progress.md", kind: "io" as never, message: "secret body" })],
          }),
        ],
      });
    await handle?.rescan();
    await flush();
    expectHeld();
    const scanStatus = container.querySelector(".scan-status")?.textContent ?? "";
    expect(scanStatus).toContain("alpha/docs/progress.md");
    expect(scanStatus).toContain("読み取りエラー");
    expect(scanStatus).not.toContain("secret body");
    click(taskBox(container));
    expect(fakes.toggles).toHaveLength(1);

    // Reconciled: the refetched detail reports update_pending false.
    fakes.scanImpl = async () => new TriggerScanResult({ roots: [] });
    fakes.details.set(ALPHA_ID, alphaDetail({ done: true, revision: REV_B }));
    await handle?.rescan();
    await flush();
    expect(container.querySelector(".task-failure")).toBeNull();
    expect(container.querySelector(".update-pending")).toBeNull();
    expect(taskBox(container).checked).toBe(true);
    expect(taskBox(container).disabled).toBe(false);
  });
});

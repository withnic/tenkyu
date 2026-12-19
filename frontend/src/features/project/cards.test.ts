// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ImageData, ImageReasonCode } from "../../../bindings/tenkyu/internal/features/project/models.js";
import * as bindings from "../../../bindings/tenkyu/internal/presentation/projectservice.js";
import type { ScanGateway } from "../scan/schema.js";
import { mountViewer } from "./components/viewer.js";
import { createImageGateway, createProjectGateway } from "./repository.js";
import { projectInitial } from "./service.js";
import {
  Environment,
  list,
  ProgressBasis,
  project,
  ProjectStatus,
  root,
  ScanState,
} from "./testing/fixtures.js";
import { FakeIntersectionObserver } from "./testing/visibility.js";

vi.mock("../../../bindings/tenkyu/internal/presentation/projectservice.js", () => ({
  ListProjects: vi.fn(),
  GetProjectDetail: vi.fn(),
  GetImage: vi.fn(),
}));

const getImage = vi.mocked(bindings.GetImage);
const ALPHA_ICON = 1;
const ALPHA_BANNER = 2;
const BETA_ICON = 3;

const alpha = project({
  id: "1".repeat(32),
  name: "alpha",
  preset: "minimal",
  tech_stack: ["go"],
  progress_basis: ProgressBasis.ProgressBasisPhases,
  phases_completed: 3,
  phases_total: 4,
  progress_percent: 75,
  icon_image_id: ALPHA_ICON,
  banner_image_id: ALPHA_BANNER,
});
const beta = project({
  id: "2".repeat(32),
  name: "beta",
  environment: Environment.EnvironmentWSL2,
  status: ProjectStatus.ProjectStatusIdle,
  icon_image_id: BETA_ICON,
});
const gamma = project({
  id: "3".repeat(32),
  name: "gamma",
  status: ProjectStatus.ProjectStatusOffline,
  root_scan_state: ScanState.ScanStateOffline,
  completed_tasks: 0,
  total_tasks: 0,
  progress_percent: null,
});

const urlOf = (id: number) => `data:image/png;base64,${id}`;

function promiseOf<T>(value: T): never {
  return Promise.resolve(value) as never;
}

async function settle() {
  await new Promise((resolve) => setTimeout(resolve, 0));
}

describe("T6 一覧のカード", () => {
  let container: HTMLElement;

  beforeEach(() => {
    container = document.createElement("div");
    document.body.append(container);
    FakeIntersectionObserver.instances = [];
    vi.stubGlobal("IntersectionObserver", FakeIntersectionObserver);
    vi.mocked(bindings.ListProjects).mockReturnValue(
      promiseOf(list({ roots: [root()], projects: [alpha, beta, gamma] })),
    );
    getImage.mockImplementation((id) => promiseOf(new ImageData({ data_url: urlOf(id) })));
  });

  afterEach(() => {
    container.remove();
    vi.unstubAllGlobals();
    vi.resetAllMocks();
  });

  async function mount(scan?: ScanGateway) {
    const handle = mountViewer(container, {
      gateway: createProjectGateway(),
      images: createImageGateway(),
      scan,
      timeZone: "UTC",
    });
    await handle.ready;
    return handle;
  }

  function entry(selector: string, id: string): HTMLElement {
    const node = container.querySelector<HTMLElement>(`${selector}[data-project-id="${id}"]`);
    if (node === null) {
      throw new Error(`${selector} ${id} not rendered`);
    }
    return node;
  }

  const card = (id: string) => entry(".project-card", id);

  async function scrollIntoView(target: Element) {
    FakeIntersectionObserver.notify(target, true);
    await settle();
  }

  it("画面に入ったカードの画像だけを読み、バナーとアイコンを出す", async () => {
    await mount();
    expect(getImage).not.toHaveBeenCalled();
    FakeIntersectionObserver.notify(card(beta.id), false);
    await scrollIntoView(card(alpha.id));
    expect(getImage.mock.calls.map(([id]) => id).sort()).toEqual([ALPHA_ICON, ALPHA_BANNER]);

    const banner = card(alpha.id).querySelector<HTMLImageElement>(".card-banner img");
    const icon = card(alpha.id).querySelector<HTMLImageElement>(".card-header .project-icon img");
    expect(banner?.src).toBe(urlOf(ALPHA_BANNER));
    expect(icon?.src).toBe(urlOf(ALPHA_ICON));
    expect(icon?.getAttributeNames().sort()).toEqual(["alt", "src"]);
    expect(icon?.parentElement?.nextElementSibling?.textContent).toBe("alpha");
    expect(card(beta.id).querySelector("img")).toBeNull();
  });

  it("画像のないカードと読めない画像は頭文字を出す", async () => {
    getImage.mockImplementation(() =>
      promiseOf(new ImageData({ reason_code: ImageReasonCode.ImageReasonTooLarge })),
    );
    await mount();
    for (const [target, initial] of [[alpha, "A"], [gamma, "G"]] as const) {
      await scrollIntoView(card(target.id));
      expect(card(target.id).querySelector(".card-banner")?.textContent).toBe(initial);
      expect(card(target.id).querySelector(".project-icon")?.textContent).toBe(initial);
    }
    expect(getImage).toHaveBeenCalledTimes(2);
    expect(container.querySelector("img")).toBeNull();
  });

  it("ツリーとテーブルにもアイコンを出し、同じ ID は 2 回読まない", async () => {
    await mount();
    await scrollIntoView(card(alpha.id));
    container.querySelector<HTMLElement>(".layout-table")?.click();
    const row = entry(".project-row", alpha.id);
    const item = entry(".tree-project", alpha.id);
    expect(row.querySelector<HTMLImageElement>(".project-icon-small img")?.src).toBe(urlOf(ALPHA_ICON));
    expect(item.querySelector<HTMLImageElement>(".project-icon-small img")?.src).toBe(urlOf(ALPHA_ICON));
    expect(item.firstElementChild?.classList.contains("project-icon")).toBe(true);
    expect(getImage).toHaveBeenCalledTimes(2);

    await scrollIntoView(entry(".project-row", beta.id));
    await scrollIntoView(entry(".tree-project", beta.id));
    expect(entry(".project-row", beta.id).querySelector("img")).not.toBeNull();
    expect(entry(".tree-project", beta.id).querySelector("img")).not.toBeNull();
    expect(getImage.mock.calls.filter(([id]) => id === BETA_ICON)).toHaveLength(1);
  });

  it("再スキャンの後は画像を読み直す", async () => {
    const handle = await mount({ triggerScan: () => Promise.reject(new Error("offline")) });
    await scrollIntoView(card(alpha.id));
    await handle.rescan();
    expect(card(alpha.id).querySelector("img")).toBeNull();
    await scrollIntoView(card(alpha.id));
    expect(getImage).toHaveBeenCalledTimes(4);
  });

  it("描画し直しと破棄で前の要素の監視を残さない", async () => {
    const handle = await mount();
    const before = FakeIntersectionObserver.observedCount();
    expect(before).toBeGreaterThan(0);
    container.querySelector<HTMLElement>(".layout-cards")?.click();
    expect(FakeIntersectionObserver.observedCount()).toBe(before);
    handle.dispose();
    expect(FakeIntersectionObserver.observedCount()).toBe(0);
  });

  it("概要・プリセットとタグ・進捗バー・環境と状態を文字つきで出す", async () => {
    await mount();
    const node = card(alpha.id);
    expect(node.querySelector(".project-summary")?.textContent).toBe("アルファの概要");
    expect([...node.querySelectorAll(".tag")].map((n) => n.textContent)).toEqual(["minimal", "go"]);
    expect(node.querySelector(".project-progress")?.textContent).toBe("フェーズ 3/4（75%）");
    const bar = node.querySelector("progress");
    expect([bar?.value, bar?.max]).toEqual([75, 100]);
    expect(card(beta.id).querySelector(".project-progress")?.textContent).toContain("タスク ");
    expect(card(gamma.id).querySelector("progress")).toBeNull();

    const marks = [alpha, beta, gamma].map((p) =>
      [...card(p.id).querySelectorAll(".card-marks .badge")].map((n) => n.textContent),
    );
    expect(marks).toEqual([
      ["Windows", "進行中"],
      ["WSL2", "待機"],
      ["Windows", "オフライン"],
    ]);
  });

  it.each([
    ["tenkyu", "T"],
    [" 天球", "天"],
    ["𠮷野", "𠮷"],
    ["", "?"],
  ])("頭文字: %j → %s", (name, initial) => {
    expect(projectInitial(name)).toBe(initial);
  });
});

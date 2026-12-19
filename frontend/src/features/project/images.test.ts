// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ImageData, ImageReasonCode } from "../../../bindings/tenkyu/internal/features/project/models.js";
import * as bindings from "../../../bindings/tenkyu/internal/presentation/projectservice.js";
import { mountViewer } from "./components/viewer.js";
import { createImageGateway, createProjectGateway } from "./repository.js";
import { createImageStore, MAX_IMAGE_STORE_BYTES } from "./service.js";
import {
  block,
  DocumentBlockKind,
  documentDetail,
  list,
  project,
  projectDetail,
  root,
} from "./testing/fixtures.js";
import { FakeIntersectionObserver } from "./testing/visibility.js";

vi.mock("../../../bindings/tenkyu/internal/presentation/projectservice.js", () => ({
  ListProjects: vi.fn(),
  GetProjectDetail: vi.fn(),
  GetImage: vi.fn(),
}));

const getImage = vi.mocked(bindings.GetImage);
const PNG_URL = "data:image/png;base64,iVBORw0KGgo=";
const IMAGE_ID = 7;

function promiseOf<T>(value: T): never {
  return Promise.resolve(value) as never;
}

async function settle() {
  await new Promise((resolve) => setTimeout(resolve, 0));
}

function found(dataUrl: string): ImageData {
  return new ImageData({ data_url: dataUrl });
}

function failed(reason: ImageReasonCode): ImageData {
  return new ImageData({ reason_code: reason });
}

describe("T6 本文の画像", () => {
  let container: HTMLElement;
  const summary = project();

  beforeEach(() => {
    container = document.createElement("div");
    document.body.append(container);
    FakeIntersectionObserver.instances = [];
    vi.stubGlobal("IntersectionObserver", FakeIntersectionObserver);
    vi.mocked(bindings.ListProjects).mockReturnValue(
      promiseOf(list({ roots: [root()], projects: [summary] })),
    );
  });

  afterEach(() => {
    container.remove();
    vi.unstubAllGlobals();
    vi.resetAllMocks();
  });

  async function open(alt = "構成図") {
    const readme = documentDetail({
      id: 10,
      blocks: [
        block(DocumentBlockKind.BlockKindParagraph, "前の段落", 1),
        block(DocumentBlockKind.BlockKindImage, alt, 3, 3, { image_id: IMAGE_ID }),
        block(DocumentBlockKind.BlockKindParagraph, "後の段落", 5),
      ],
    });
    const other = documentDetail({ id: 11, relative_path: "docs/a.md" });
    vi.mocked(bindings.GetProjectDetail).mockReturnValue(
      promiseOf(projectDetail(summary, [readme, other])),
    );
    const handle = mountViewer(container, {
      gateway: createProjectGateway(),
      images: createImageGateway(),
      timeZone: "UTC",
    });
    await handle.ready;
    await handle.selectProject(summary.id);
    await settle();
  }

  it("本文の順に data: URL の src と alt だけの img を作り、a は作らない", async () => {
    getImage.mockReturnValue(promiseOf(found(PNG_URL)));
    await open();
    expect(getImage).toHaveBeenCalledExactlyOnceWith(IMAGE_ID);
    const blocks = [...container.querySelectorAll(".document-body > .doc-block")];
    const img = blocks[1]?.querySelector("img");
    expect(blocks).toHaveLength(3);
    expect(img?.getAttributeNames().sort()).toEqual(["alt", "src"]);
    expect(img?.getAttribute("src")).toBe(PNG_URL);
    expect(img?.alt).toBe("構成図");
    expect(blocks[1]?.textContent).toBe("");
    expect(container.querySelector("a, [srcset]")).toBeNull();
  });

  it.each([
    ["not_found", () => promiseOf(failed(ImageReasonCode.ImageReasonNotFound))],
    ["offline", () => promiseOf(failed(ImageReasonCode.ImageReasonOffline))],
    ["too_large", () => promiseOf(failed(ImageReasonCode.ImageReasonTooLarge))],
    ["unsupported", () => promiseOf(failed(ImageReasonCode.ImageReasonUnsupported))],
    ["IPC の失敗", () => Promise.reject(new Error("boom")) as never],
    ["data: でない URL", () => promiseOf(found("https://evil.example/pixel.png"))],
  ])("%s は代わりの文字を出す", async (_name, response) => {
    getImage.mockImplementation(response);
    await open("<b>構成図</b>");
    expect(getImage).toHaveBeenCalledTimes(1);
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector(".doc-image")?.textContent).toBe("<b>構成図</b>");
  });

  it("描画できない画像は代わりの文字に戻す", async () => {
    getImage.mockReturnValue(promiseOf(found(PNG_URL)));
    await open();
    container.querySelector(".doc-image img")?.dispatchEvent(new Event("error"));
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector(".doc-image")?.textContent).toBe("構成図");
  });

  it("文書を開き直しても同じ画像は読み直さず、すぐに出す", async () => {
    getImage.mockReturnValue(promiseOf(found(PNG_URL)));
    await open();
    container.querySelector<HTMLElement>('.document-entry[data-path="docs/a.md"]')?.click();
    expect(container.querySelector(".doc-image")).toBeNull();
    container.querySelector<HTMLElement>('.document-entry[data-path="README.md"]')?.click();
    expect(container.querySelector<HTMLImageElement>(".doc-image img")?.src).toBe(PNG_URL);
    expect(getImage).toHaveBeenCalledTimes(1);
  });
});

describe("T6 画像の結果の記憶", () => {
  const urlOf = (id: number) => `data:image/png;base64,${id}`;
  const size = urlOf(1).length;

  it("合計の上限は 50 MiB", () => {
    expect(MAX_IMAGE_STORE_BYTES).toBe(52_428_800);
  });

  it("上限を超えたら古いものから捨て、捨てたものだけ読み直す", async () => {
    const read = vi.fn((id: number) => Promise.resolve(found(urlOf(id))));
    const store = createImageStore({ getImage: read }, size * 2);
    await store.load(1);
    await store.load(2);
    expect(store.peek(1)).toBe(urlOf(1));
    await store.load(3);
    expect([1, 2, 3].map((id) => store.peek(id))).toEqual([undefined, urlOf(2), urlOf(3)]);
    await store.load(2);
    await store.load(1);
    expect(read.mock.calls.map(([id]) => id)).toEqual([1, 2, 3, 1]);
  });

  it("読み込み中の同じ ID は 1 回にまとめ、失敗も覚える", async () => {
    const read = vi.fn(() => Promise.resolve(failed(ImageReasonCode.ImageReasonNotFound)));
    const store = createImageStore({ getImage: read });
    expect(await Promise.all([store.load(1), store.load(1)])).toEqual([null, null]);
    expect(await store.load(1)).toBeNull();
    expect(store.peek(1)).toBeNull();
    expect(read).toHaveBeenCalledTimes(1);
  });

  it("消す前に始めた読み込みの結果は覚えない", async () => {
    let release: (value: ImageData) => void = () => {};
    const read = vi
      .fn((id: number) => Promise.resolve(found(urlOf(id))))
      .mockImplementationOnce(() => new Promise((resolve) => (release = resolve)));
    const store = createImageStore({ getImage: read });
    const stale = store.load(1);
    store.clear();
    const fresh = store.load(1);
    release(found(urlOf(99)));
    expect(await stale).toBe(urlOf(99));
    expect(await fresh).toBe(urlOf(1));
    expect(store.peek(1)).toBe(urlOf(1));
  });
});

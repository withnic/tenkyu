// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as bindings from "../../../bindings/tenkyu/internal/presentation/projectservice.js";
import { installNavigationGuards } from "./components/guards.js";
import { mountViewer } from "./components/viewer.js";
import { createProjectGateway } from "./repository.js";
import { list, project, projectDetail, root } from "./testing/fixtures.js";

vi.mock("../../../bindings/tenkyu/internal/presentation/projectservice.js", () => ({
  ListProjects: vi.fn(),
  GetProjectDetail: vi.fn(),
  OpenOrigin: vi.fn(),
  ToggleTask: vi.fn(),
}));

const listProjects = vi.mocked(bindings.ListProjects);
const getProjectDetail = vi.mocked(bindings.GetProjectDetail);
const openOrigin = vi.mocked(bindings.OpenOrigin);

function promiseOf<T>(value: T): never {
  return Promise.resolve(value) as never;
}

function rejectOf(error: unknown): never {
  return Promise.reject(error) as never;
}

async function settle() {
  await new Promise((resolve) => setTimeout(resolve, 0));
}

const withOrigin = project({
  id: "1".repeat(32),
  name: "alpha",
  origin_url: "https://github.com/acme/alpha",
  origin_label: "github.com/acme/alpha",
});
const withoutOrigin = project({ id: "2".repeat(32), name: "beta" });

describe("T7 origin button", () => {
  let container: HTMLElement;
  let removeGuards: () => void;

  beforeEach(() => {
    container = document.createElement("div");
    document.body.append(container);
    removeGuards = installNavigationGuards(document);
    listProjects.mockReturnValue(promiseOf(list({ roots: [root()], projects: [withOrigin, withoutOrigin] })));
    getProjectDetail.mockImplementation((id: string) =>
      promiseOf(projectDetail(id === withOrigin.id ? withOrigin : withoutOrigin, [])),
    );
    openOrigin.mockReturnValue(promiseOf(undefined));
  });

  afterEach(() => {
    removeGuards();
    container.remove();
    vi.clearAllMocks();
  });

  it("renders host/path as a button and calls OpenOrigin once with only the project ID", async () => {
    const viewer = mountViewer(container, { gateway: createProjectGateway(), timeZone: "UTC" });
    await viewer.ready;
    await viewer.selectProject(withOrigin.id);

    const origin = container.querySelector<HTMLButtonElement>(".project-overview .origin-button");
    expect(origin).not.toBeNull();
    expect(origin?.tagName).toBe("BUTTON");
    expect(origin?.type).toBe("button");
    expect(origin?.textContent).toBe("github.com/acme/alpha");
    expect(container.querySelector("a")).toBeNull();
    expect(container.querySelector("[href]")).toBeNull();

    origin?.click();
    await settle();
    expect(openOrigin).toHaveBeenCalledTimes(1);
    expect(openOrigin).toHaveBeenCalledWith(withOrigin.id);
    expect(container.querySelector(".origin-error")).toBeNull();
    viewer.dispose();
  });

  it("shows nothing without an origin", async () => {
    const viewer = mountViewer(container, { gateway: createProjectGateway(), timeZone: "UTC" });
    await viewer.ready;
    await viewer.selectProject(withoutOrigin.id);
    expect(container.querySelector(".project-overview")).not.toBeNull();
    expect(container.querySelector(".origin-button")).toBeNull();
    expect(openOrigin).not.toHaveBeenCalled();
    viewer.dispose();
  });

  it("shows a failure in the error notice and keeps the detail", async () => {
    openOrigin.mockReturnValueOnce(rejectOf({ code: "invalid_input", message: "invalid origin url" }));
    const viewer = mountViewer(container, { gateway: createProjectGateway(), timeZone: "UTC" });
    await viewer.ready;
    await viewer.selectProject(withOrigin.id);
    container.querySelector<HTMLElement>(".origin-button")?.click();
    await settle();
    const error = container.querySelector(".notice-error.origin-error");
    expect(error?.textContent).toBe("origin をブラウザで開けませんでした。");
    expect(error?.getAttribute("role")).toBe("alert");
    expect(container.querySelector(".project-overview .origin-button")).not.toBeNull();

    container.querySelector<HTMLElement>(".origin-button")?.click();
    await settle();
    expect(openOrigin).toHaveBeenCalledTimes(2);
    expect(container.querySelector(".origin-error")).toBeNull();
    viewer.dispose();
  });

  it("renders a hostile label as inert text", async () => {
    const hostile = project({
      id: "3".repeat(32),
      name: "hostile",
      origin_label: '<img src=x onerror="window.__pwned=1">',
    });
    listProjects.mockReturnValue(promiseOf(list({ roots: [root()], projects: [hostile] })));
    getProjectDetail.mockReturnValue(promiseOf(projectDetail(hostile, [])));
    const viewer = mountViewer(container, { gateway: createProjectGateway(), timeZone: "UTC" });
    await viewer.ready;
    await viewer.selectProject(hostile.id);
    expect(container.querySelector(".origin-button")?.textContent).toBe(hostile.origin_label);
    expect(container.querySelector("img")).toBeNull();
    viewer.dispose();
  });
});

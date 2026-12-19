import { Window } from "@wailsio/runtime";
import { Name } from "../bindings/tenkyu/internal/presentation/appservice.js";
import { formatWindowTitle } from "./features/app/service.js";
import { installNavigationGuards } from "./features/project/components/guards.js";
import { createListPaintRecorder } from "./features/project/components/paint.js";
import { mountViewer } from "./features/project/components/viewer.js";
import { createImageGateway, createProjectGateway } from "./features/project/repository.js";
import { createScanGateway } from "./features/scan/repository.js";
import { createSearchGateway } from "./features/search/repository.js";
import { createSettingsGateway } from "./features/settings/repository.js";
import { createTaskGateway } from "./features/task/repository.js";
import { performanceSink } from "./shared/ipcTiming.js";
import "./style.css";

async function showAppName() {
  const heading = document.querySelector("#app-name");
  if (!heading) {
    throw new Error("Missing app heading");
  }
  const name = await Name();
  heading.textContent = name;
  await Window.SetTitle(formatWindowTitle(name));
}

function startViewer() {
  const container = document.querySelector<HTMLElement>("#viewer");
  if (!container) {
    throw new Error("Missing viewer container");
  }
  const timing = { clock: performance, sink: performanceSink(performance) };
  mountViewer(container, {
    gateway: createProjectGateway(timing),
    images: createImageGateway(),
    search: createSearchGateway(timing),
    tasks: createTaskGateway(),
    scan: createScanGateway(),
    settings: createSettingsGateway(),
    recordListPaint: createListPaintRecorder({
      mark: (name, options) => performance.mark(name, options),
      requestAnimationFrame: (callback) => window.requestAnimationFrame(() => callback()),
    }),
  });
}

installNavigationGuards(document);
startViewer();
void showAppName();

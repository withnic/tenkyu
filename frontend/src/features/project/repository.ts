import {
  GetImage,
  GetProjectDetail,
  ListProjects,
  OpenOrigin,
} from "../../../bindings/tenkyu/internal/presentation/projectservice.js";
import type { IpcClock, IpcSampleSink } from "../../shared/ipcTiming.js";
import { timeIpc } from "../../shared/ipcTiming.js";
import type { ImageData, ImageGateway, ProjectDetail, ProjectGateway, ProjectList } from "./schema.js";

export interface ProjectGatewayTiming {
  clock: IpcClock;
  sink: IpcSampleSink;
}

export function createImageGateway(): ImageGateway {
  return {
    getImage(imageId: number): Promise<ImageData> {
      return GetImage(imageId);
    },
  };
}

export function createProjectGateway(timing?: ProjectGatewayTiming): ProjectGateway {
  return {
    listProjects(): Promise<ProjectList> {
      if (timing === undefined) {
        return ListProjects();
      }
      return timeIpc(
        timing.clock,
        timing.sink,
        { operation: "list" },
        () => ListProjects(),
        (list) => list.projects.length,
      );
    },
    getProjectDetail(id: string, worktree: string): Promise<ProjectDetail> {
      return GetProjectDetail(id, worktree);
    },
    openOrigin(id: string): Promise<void> {
      return OpenOrigin(id);
    },
  };
}

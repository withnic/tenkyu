import { ToggleTask } from "../../../bindings/tenkyu/internal/presentation/projectservice.js";
import type { TaskGateway, ToggleRequest, ToggleResult } from "./schema.js";

export function createTaskGateway(): TaskGateway {
  return {
    toggleTask(request: ToggleRequest): Promise<ToggleResult> {
      return ToggleTask(request);
    },
  };
}

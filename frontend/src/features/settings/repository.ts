import {
  AddRoot,
  GetRootSettings,
  PickFolder,
  RemoveRoot,
} from "../../../bindings/tenkyu/internal/presentation/settingsservice.js";
import type { RootEditResult, RootSettingsDTO, SettingsGateway } from "./schema.js";

export function createSettingsGateway(): SettingsGateway {
  return {
    getRootSettings(): Promise<RootSettingsDTO> {
      return GetRootSettings();
    },
    addRoot(path: string, revision: string): Promise<RootEditResult> {
      return AddRoot(path, revision);
    },
    removeRoot(path: string, revision: string): Promise<RootEditResult> {
      return RemoveRoot(path, revision);
    },
    pickFolder(): Promise<string> {
      return PickFolder();
    },
  };
}

import type {
  HayateExclusionDTO,
  HayateSettingsDTO,
  RootEditResult,
  RootSettingEntryDTO,
  RootSettingsDTO,
} from "../../../bindings/tenkyu/internal/presentation/models.js";

export type {
  HayateExclusionDTO,
  HayateSettingsDTO,
  RootEditResult,
  RootSettingEntryDTO,
  RootSettingsDTO,
};

// Port to the generated SettingsService bindings; implemented by repository.ts.
export interface SettingsGateway {
  getRootSettings(): Promise<RootSettingsDTO>;
  addRoot(path: string, revision: string): Promise<RootEditResult>;
  removeRoot(path: string, revision: string): Promise<RootEditResult>;
  pickFolder(): Promise<string>;
}

export interface SettingsFailure {
  text: string;
  // Settings must be re-read before the next edit (stale revision).
  reload: boolean;
}

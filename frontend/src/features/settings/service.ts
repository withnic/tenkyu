import type {
  HayateExclusionDTO,
  HayateSettingsDTO,
  RootSettingEntryDTO,
  RootSettingsDTO,
  SettingsFailure,
} from "./schema.js";

export const SETTINGS_TITLE = "設定";
export const SETTINGS_LOAD_FAILED_TEXT = "設定を読み込めませんでした。";
export const HAYATE_MANAGED_TEXT = "hayate の設定で管理";
export const SAVING_TEXT = "保存して再スキャン中…";
export const SAVED_TEXT = "保存しました。";
export const SAVED_SCAN_FAILED_TEXT = "保存しましたが、再スキャンできませんでした。";

const SOURCE_TEXT: Record<string, string> = { config: "tenkyu", hayate: "hayate" };
const ENV_TEXT: Record<string, string> = { windows: "Windows", wsl2: "WSL" };

const EXCLUSION_TEXT: Record<string, string> = {
  invalid_entry: "形式が正しくありません",
  unknown_env: "env が windows・wsl ではありません",
  missing_path: "path がありません",
  missing_distro: "distro がありません",
  invalid_distro: "distro が正しくありません",
  wsl_path_not_absolute: "WSL の path が / で始まっていません",
  home_unavailable: "ホームディレクトリが分かりません",
  invalid_path: "このパスはルートにできません",
};

export function sourceText(entry: RootSettingEntryDTO): string {
  return SOURCE_TEXT[entry.source] ?? entry.source;
}

export function environmentText(entry: RootSettingEntryDTO): string {
  return ENV_TEXT[entry.environment] ?? entry.environment;
}

export function rootStateText(entry: RootSettingEntryDTO): string {
  return entry.scanned ? "走査対象" : `${entry.covered_by} に含まれる`;
}

export function canRemove(entry: RootSettingEntryDTO): boolean {
  return entry.source === "config";
}

// AC09: a broken config.jsonc must never be overwritten from the screen.
export function canEdit(settings: RootSettingsDTO | null): boolean {
  return settings !== null && settings.config_error === null;
}

export function configErrorText(settings: RootSettingsDTO): string | null {
  if (settings.config_error === null) {
    return null;
  }
  return `設定ファイルにエラーがあるため追加・削除できません（${settings.config_error.message}）。ファイル: ${settings.config_path}`;
}

export function hayateStateText(hayate: HayateSettingsDTO): string {
  switch (hayate.state) {
    case "loaded":
      return "読み込み済み";
    case "missing":
      return "ファイルなし";
    case "error":
      return `エラー（${hayate.error}）`;
    default:
      return hayate.state;
  }
}

export function exclusionText(exclusion: HayateExclusionDTO): string {
  const reason = EXCLUSION_TEXT[exclusion.reason] ?? "使えません";
  return `hayate の ${exclusion.number} 番目: ${reason}`;
}

interface IpcCause {
  code: string;
  reasonCode: string | null;
  detail: string;
}

function ipcCause(error: unknown): IpcCause | null {
  let cause = (error as { cause?: unknown } | null)?.cause;
  if (typeof cause === "string") {
    try {
      cause = JSON.parse(cause);
    } catch {
      return null;
    }
  }
  if (typeof cause !== "object" || cause === null) {
    return null;
  }
  const record = cause as { code?: unknown; reason_code?: unknown; detail?: unknown };
  if (typeof record.code !== "string") {
    return null;
  }
  return {
    code: record.code,
    reasonCode: typeof record.reason_code === "string" ? record.reason_code : null,
    detail: typeof record.detail === "string" ? record.detail : "",
  };
}

function invalidInputText(reason: string | null, detail: string): string {
  switch (reason) {
    case "invalid_path":
      return "このパスはルートにできません（空のパス、ネットワーク共有、デバイス名、「..」などは使えません）。";
    case "duplicate_root":
      return `すでに登録されています（${detail}）。`;
    case "contained_root":
      return `登録済みのルート ${detail} と重なっています。`;
    case "hayate_root":
      return `hayate のルート ${detail} で走査済みです。`;
    default:
      return "設定ファイルにエラーがあるため変更できません。";
  }
}

export function classifySettingsError(error: unknown): SettingsFailure {
  const cause = ipcCause(error);
  switch (cause?.code) {
    case "invalid_input":
      return { text: invalidInputText(cause.reasonCode, cause.detail), reload: false };
    case "not_found":
      return { text: "このルートは tenkyu の設定にありません。", reload: true };
    case "conflict":
      return {
        text: "設定ファイルが外部で変更されました。読み込み直した内容を確かめてから、もう一度操作してください。",
        reload: true,
      };
    default:
      return { text: "保存できませんでした。設定ファイルは変更していません。", reload: false };
  }
}

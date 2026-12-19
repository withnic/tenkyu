import type {
  DocumentBlock,
  DocumentDetail,
  ImageData,
  ProjectDetail,
  ProjectList,
  ProjectSummary,
  RootSummary,
  WorktreeSummary,
} from "../../../bindings/tenkyu/internal/features/project/models.js";
import type { Heading } from "../../../bindings/tenkyu/internal/features/scan/models.js";

export type {
  DocumentBlock,
  DocumentDetail,
  Heading,
  ImageData,
  ProjectDetail,
  ProjectList,
  ProjectSummary,
  RootSummary,
  WorktreeSummary,
};

export type EnvironmentCode = "windows" | "wsl2";

export type ListLayout = "cards" | "table";

export type ListFilter =
  | { kind: "all" }
  | { kind: "environment"; environment: string }
  | { kind: "root"; rootId: number };

// Kept only while the app is open; "" preset means every preset (spec 004).
export interface PresetTagFilter {
  preset: string;
  tags: string[];
}

export interface PresetTagOptions {
  presets: string[];
  tags: string[];
}

// Port to the generated ProjectService bindings; implemented by repository.ts.
export interface ProjectGateway {
  listProjects(): Promise<ProjectList>;
  // An empty worktree name asks for the representative worktree.
  getProjectDetail(id: string, worktree: string): Promise<ProjectDetail>;
  // Go opens the stored origin; the client never sends a URL (ADR-013).
  openOrigin(id: string): Promise<void>;
}

// Reads one indexed image by ID; no path leaves the client (ADR-014).
export interface ImageGateway {
  getImage(imageId: number): Promise<ImageData>;
}

// Remembers results by image ID; null is an image that cannot be shown.
export interface ImageStore {
  // undefined means the image has not been loaded yet.
  peek(imageId: number): string | null | undefined;
  load(imageId: number): Promise<string | null>;
  clear(): void;
}

export type GitView =
  | { kind: "missing"; text: string }
  | {
      kind: "present";
      branchText: string;
      committedAtText: string;
      subjectText: string;
    };

export type ListNotice =
  | { kind: "config_error"; text: string }
  | { kind: "setup"; text: string; example: string }
  | { kind: "no_projects"; text: string }
  | { kind: "none" };

export interface RootNotice {
  rootId: number;
  text: string;
}

export interface TreeRoot {
  root: RootSummary;
  stateText: string | null;
  projects: ProjectSummary[];
}

export interface TreeEnvironment {
  environment: string;
  label: string;
  roots: TreeRoot[];
}

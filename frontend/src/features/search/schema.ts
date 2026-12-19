import type {
  SearchResponse,
  SearchResult,
} from "../../../bindings/tenkyu/internal/features/search/models.js";

export type { SearchResponse, SearchResult };

// Port to the generated SearchService bindings; implemented by repository.ts.
export interface SearchGateway {
  search(query: string): Promise<SearchResponse>;
}

export type QueryCheck =
  | { kind: "ok"; query: string; chars: number }
  | { kind: "too_short" }
  | { kind: "too_long" };

export interface LineBlock {
  start_line: number;
  end_line: number;
}

import { Search } from "../../../bindings/tenkyu/internal/presentation/searchservice.js";
import type { IpcClock, IpcSampleSink } from "../../shared/ipcTiming.js";
import { timeIpc } from "../../shared/ipcTiming.js";
import type { SearchGateway, SearchResponse } from "./schema.js";

export interface SearchGatewayTiming {
  clock: IpcClock;
  sink: IpcSampleSink;
}

export function createSearchGateway(timing?: SearchGatewayTiming): SearchGateway {
  return {
    search(query: string): Promise<SearchResponse> {
      if (timing === undefined) {
        return Search(query);
      }
      return timeIpc(
        timing.clock,
        timing.sink,
        { operation: "search", queryChars: [...query].length },
        () => Search(query),
        (response) => response.results.length,
      );
    },
  };
}

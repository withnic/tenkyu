import { TriggerScan } from "../../../bindings/tenkyu/internal/presentation/scanservice.js";
import type { ScanGateway, TriggerScanResult } from "./schema.js";

export function createScanGateway(): ScanGateway {
  return {
    triggerScan(): Promise<TriggerScanResult> {
      return TriggerScan();
    },
  };
}

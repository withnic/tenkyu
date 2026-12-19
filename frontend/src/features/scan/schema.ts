import type {
  RootScanResultDTO,
  TriggerScanResult,
} from "../../../bindings/tenkyu/internal/presentation/models.js";

export type { RootScanResultDTO, TriggerScanResult };

// Port to the generated ScanService bindings; implemented by repository.ts.
export interface ScanGateway {
  triggerScan(): Promise<TriggerScanResult>;
}

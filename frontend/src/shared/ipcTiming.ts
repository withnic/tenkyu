export const IPC_MEASURE_PREFIX = "tenkyu:ipc:";

export interface IpcSample {
  operation: string;
  ms: number;
  count: number;
  queryChars?: number;
}

export interface IpcClock {
  now(): number;
}

export type IpcSampleSink = (sample: IpcSample) => void;

// M-IPC: elapsed ms from just before the generated binding call to just after it resolves.
export async function timeIpc<T>(
  clock: IpcClock,
  sink: IpcSampleSink,
  sample: Omit<IpcSample, "ms" | "count">,
  call: () => Promise<T>,
  countOf: (value: T) => number,
): Promise<T> {
  const start = clock.now();
  const value = await call();
  const end = clock.now();
  sink({ ...sample, ms: end - start, count: countOf(value) });
  return value;
}

// Records only the operation name, time, count and query length; never the query text.
export function performanceSink(perf: Performance): IpcSampleSink {
  return (sample) => {
    perf.mark(`${IPC_MEASURE_PREFIX}${sample.operation}`, { detail: sample });
  };
}

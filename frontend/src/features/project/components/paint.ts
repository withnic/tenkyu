export const LIST_DOM_APPLIED_MARK = "tenkyu:list-dom-applied";
export const LIST_FRAME_MARK = "tenkyu:list-frame";

export interface PaintClock {
  mark(name: string, options: { detail: { projects: number } }): void;
  requestAnimationFrame(callback: () => void): void;
}

export type ListPaintRecorder = (projectCount: number) => void;

// M-PAINT: marks the first indexed-list DOM update and the frame after it, once per page load.
export function createListPaintRecorder(clock: PaintClock): ListPaintRecorder {
  let recorded = false;
  return (projectCount) => {
    if (recorded) {
      return;
    }
    recorded = true;
    const detail = { projects: projectCount };
    clock.mark(LIST_DOM_APPLIED_MARK, { detail });
    clock.requestAnimationFrame(() => {
      clock.requestAnimationFrame(() => clock.mark(LIST_FRAME_MARK, { detail }));
    });
  };
}

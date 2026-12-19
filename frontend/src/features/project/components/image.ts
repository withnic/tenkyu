import { el } from "../../../shared/dom.js";
import type { ImageStore } from "../schema.js";
import { projectInitial } from "../service.js";

export interface ImageLoading {
  store: ImageStore;
  // Runs the task once, when the element first scrolls into view.
  whenVisible: (target: Element, task: () => void) => void;
}

export interface VisibilityQueue {
  whenVisible: ImageLoading["whenVisible"];
  reset(): void;
}

export function createVisibilityQueue(): VisibilityQueue {
  const tasks = new Map<Element, (() => void)[]>();
  let observer: IntersectionObserver | null = null;

  function onEntries(entries: IntersectionObserverEntry[]) {
    for (const entry of entries) {
      if (!entry.isIntersecting) {
        continue;
      }
      const ready = tasks.get(entry.target) ?? [];
      tasks.delete(entry.target);
      observer?.unobserve(entry.target);
      for (const task of ready) {
        task();
      }
    }
  }

  return {
    whenVisible(target, task) {
      const waiting = tasks.get(target);
      if (waiting !== undefined) {
        waiting.push(task);
        return;
      }
      tasks.set(target, [task]);
      observer ??= new IntersectionObserver(onEntries);
      observer.observe(target);
    },
    reset() {
      observer?.disconnect();
      observer = null;
      tasks.clear();
    },
  };
}

// Swaps the slot's fallback for the image; a picture that cannot be decoded puts the fallback back.
function showImage(slot: HTMLElement, dataUrl: string | null, alt: string) {
  if (dataUrl === null) {
    return;
  }
  const fallback = [...slot.childNodes];
  const img = el(slot.ownerDocument, "img");
  img.alt = alt;
  img.addEventListener("error", () => slot.replaceChildren(...fallback), { once: true });
  img.src = dataUrl;
  slot.replaceChildren(img);
}

const MISSING_ALT_TEXT = "画像";

export function renderDocumentImage(
  doc: Document,
  alt: string,
  imageId: number | undefined,
  images: ImageLoading | undefined,
): HTMLElement {
  const slot = el(doc, "div", "doc-image");
  slot.append(el(doc, "span", "doc-image-alt", alt === "" ? MISSING_ALT_TEXT : alt));
  if (imageId !== undefined && images !== undefined) {
    const known = images.store.peek(imageId);
    if (known !== undefined) {
      showImage(slot, known, alt);
    } else {
      void images.store.load(imageId).then((dataUrl) => showImage(slot, dataUrl, alt));
    }
  }
  return slot;
}

// Decorative picture beside the project name: its initial until the image is shown.
export function renderProjectImage(
  doc: Document,
  className: string,
  name: string,
  imageId: number | null,
  target: Element,
  images: ImageLoading | undefined,
): HTMLElement {
  const slot = el(doc, "span", className);
  slot.setAttribute("aria-hidden", "true");
  slot.append(el(doc, "span", "image-initial", projectInitial(name)));
  if (imageId !== null && images !== undefined) {
    const known = images.store.peek(imageId);
    if (known !== undefined) {
      showImage(slot, known, "");
    } else {
      images.whenVisible(target, () => {
        void images.store.load(imageId).then((dataUrl) => showImage(slot, dataUrl, ""));
      });
    }
  }
  return slot;
}

const LINK_SELECTOR = "a[href], area[href]";

function blockLinkActivation(event: Event) {
  const target = event.target;
  if (target instanceof Element && target.closest(LINK_SELECTOR) !== null) {
    event.preventDefault();
    event.stopPropagation();
  }
}

function blockDefault(event: Event) {
  event.preventDefault();
}

// Front-end half of the navigation lockdown; the host guard (ADR-010) cancels anything that slips through.
export function installNavigationGuards(target: Document): () => void {
  const linkEvents = ["click", "auxclick"] as const;
  const defaultEvents = ["dragover", "drop", "submit"] as const;
  for (const name of linkEvents) {
    target.addEventListener(name, blockLinkActivation, true);
  }
  for (const name of defaultEvents) {
    target.addEventListener(name, blockDefault, true);
  }
  return () => {
    for (const name of linkEvents) {
      target.removeEventListener(name, blockLinkActivation, true);
    }
    for (const name of defaultEvents) {
      target.removeEventListener(name, blockDefault, true);
    }
  };
}

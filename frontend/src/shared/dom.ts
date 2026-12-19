// Builds elements with fixed tags and plain text only; no HTML string is ever parsed.
export function el<K extends keyof HTMLElementTagNameMap>(
  doc: Document,
  tag: K,
  className?: string,
  text?: string,
): HTMLElementTagNameMap[K] {
  const node = doc.createElement(tag);
  if (className !== undefined && className !== "") {
    node.className = className;
  }
  if (text !== undefined) {
    node.textContent = text;
  }
  return node;
}

export function button(doc: Document, className: string, text: string, onClick: () => void) {
  const node = el(doc, "button", className, text);
  node.type = "button";
  node.addEventListener("click", onClick);
  return node;
}

export function $<T extends Element = HTMLElement>(sel: string, root: ParentNode = document): T | null {
  return root.querySelector<T>(sel);
}

export function $$<T extends Element = HTMLElement>(sel: string, root: ParentNode = document): T[] {
  return Array.from(root.querySelectorAll<T>(sel));
}

/** Event delegation: fn runs for events whose target lies inside an element matching sel. Returns an unsubscribe function. */
export function delegate<K extends keyof HTMLElementEventMap>(
  root: HTMLElement | Document,
  type: K,
  sel: string,
  fn: (e: HTMLElementEventMap[K], match: HTMLElement) => void,
): () => void {
  const handler = (e: Event) => {
    const t = e.target;
    if (!(t instanceof Element)) return;
    const match = t.closest<HTMLElement>(sel);
    if (match && (root === document || (root as HTMLElement).contains(match))) fn(e as HTMLElementEventMap[K], match);
  };
  root.addEventListener(type, handler);
  return () => root.removeEventListener(type, handler);
}

/** Parses an HTML string into a fragment without executing scripts. */
export function parseHTML(html: string): DocumentFragment {
  const tpl = document.createElement("template");
  tpl.innerHTML = html;
  return tpl.content;
}

export const isPhone = (): boolean => window.matchMedia("(max-width: 760px)").matches;

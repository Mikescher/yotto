import { parseHTML } from "./dom";
import { getHTML } from "./http";

const inflight = new WeakMap<Element, AbortController>();

/**
 * Replaces el with the first element of the HTML fragment served at url (e.g. "?fragment=jobs").
 * Controllers inside the new markup connect through the registry's MutationObserver.
 * A newer swap of the same element aborts an older one still in flight.
 */
export async function swap(el: Element, url: string): Promise<Element> {
  inflight.get(el)?.abort();
  const ac = new AbortController();
  inflight.set(el, ac);
  try {
    const next = parseHTML(await getHTML(url, ac.signal)).firstElementChild;
    if (!next) throw new Error(`swap: empty fragment from ${url}`);
    if (!el.isConnected) return el;
    el.replaceWith(next);
    return next;
  } finally {
    if (inflight.get(el) === ac) inflight.delete(el);
  }
}

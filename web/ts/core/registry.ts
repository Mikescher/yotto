import { readProps } from "./props";

type Cleanup = () => void;

export abstract class Controller<E extends HTMLElement = HTMLElement> {
  readonly el: E;
  private cleanups: Cleanup[] = [];

  constructor(el: E) {
    this.el = el;
  }

  connect(): void {}

  disconnect(): void {}

  /** Adds an event listener that is removed automatically on disconnect. */
  protected listen<K extends keyof WindowEventMap>(target: Window, type: K, fn: (e: WindowEventMap[K]) => void, opts?: AddEventListenerOptions): void;
  protected listen<K extends keyof DocumentEventMap>(target: Document, type: K, fn: (e: DocumentEventMap[K]) => void, opts?: AddEventListenerOptions): void;
  protected listen<K extends keyof HTMLElementEventMap>(target: HTMLElement, type: K, fn: (e: HTMLElementEventMap[K]) => void, opts?: AddEventListenerOptions): void;
  protected listen(target: EventTarget, type: string, fn: (e: Event) => void, opts?: AddEventListenerOptions): void;
  protected listen(target: EventTarget, type: string, fn: (e: Event) => void, opts?: AddEventListenerOptions): void {
    target.addEventListener(type, fn, opts);
    this.cleanups.push(() => target.removeEventListener(type, fn, opts));
  }

  protected onCleanup(fn: Cleanup): void {
    this.cleanups.push(fn);
  }

  protected props<T>(fallback: T): T {
    return readProps(this.el, fallback);
  }

  teardown(): void {
    try {
      this.disconnect();
    } finally {
      for (const fn of this.cleanups.splice(0)) fn();
    }
  }
}

type ControllerClass = new (el: HTMLElement) => Controller;

const classes = new Map<string, ControllerClass>();
const instances = new WeakMap<Element, Map<string, Controller>>();

const SELECTOR = "[data-ctrl]";

/** The element type is not checked at runtime: register a controller only for the markup it was written for. */
export function register<E extends HTMLElement>(name: string, cls: new (el: E) => Controller<E>): void {
  classes.set(name, cls as unknown as ControllerClass);
  if (started) connectTree(document.documentElement);
}

function names(el: Element): string[] {
  return (el.getAttribute("data-ctrl") ?? "").split(/\s+/).filter(Boolean);
}

function connectElement(el: HTMLElement): void {
  let map = instances.get(el);
  for (const name of names(el)) {
    if (map?.has(name)) continue;
    const cls = classes.get(name);
    if (!cls) continue;
    const inst = new cls(el);
    if (!map) {
      map = new Map();
      instances.set(el, map);
    }
    map.set(name, inst);
    try {
      inst.connect();
    } catch (err) {
      console.error(`controller "${name}" failed to connect`, err);
    }
  }
}

function disconnectElement(el: Element): void {
  const map = instances.get(el);
  if (!map) return;
  instances.delete(el);
  for (const [name, inst] of map) {
    try {
      inst.teardown();
    } catch (err) {
      console.error(`controller "${name}" failed to disconnect`, err);
    }
  }
}

function elementsIn(root: Node): HTMLElement[] {
  if (!(root instanceof Element) && !(root instanceof Document) && !(root instanceof DocumentFragment)) return [];
  const out: HTMLElement[] = [];
  if (root instanceof HTMLElement && root.matches(SELECTOR)) out.push(root);
  out.push(...root.querySelectorAll<HTMLElement>(SELECTOR));
  return out;
}

export function connectTree(root: Node): void {
  for (const el of elementsIn(root)) connectElement(el);
}

export function disconnectTree(root: Node): void {
  for (const el of elementsIn(root)) disconnectElement(el);
}

export function controllerFor<T extends Controller>(el: Element, name: string): T | undefined {
  return instances.get(el)?.get(name) as T | undefined;
}

let started = false;

/** Connects all controllers in the document and keeps fragments added or removed later in sync. */
export function start(): void {
  if (started) return;
  started = true;
  connectTree(document.documentElement);

  new MutationObserver((mutations) => {
    for (const m of mutations) {
      for (const node of m.removedNodes) {
        // a node moved within the document is reported as removed and added
        if (!node.isConnected) disconnectTree(node);
      }
      for (const node of m.addedNodes) {
        if (node.isConnected) connectTree(node);
      }
    }
  }).observe(document.documentElement, { childList: true, subtree: true });
}

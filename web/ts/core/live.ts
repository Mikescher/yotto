/** Shared SSE connection to /api/events. Opened on the first subscription, closed when the last one ends. */

type Handler = (data: unknown) => void;

/** Sent to subscribers after the stream was interrupted: they must reload what they show. */
export const RESYNC = "resync";

const handlers = new Map<string, Set<Handler>>();
let source: EventSource | null = null;
let connectedOnce = false;
let retryTimer = 0;
let retryDelay = 2000;

function dispatch(kind: string, data: unknown): void {
  for (const fn of [...(handlers.get(kind) ?? [])]) {
    try {
      fn(data);
    } catch (err) {
      console.error(`live handler for "${kind}" failed`, err);
    }
  }
}

function listen(es: EventSource, kind: string): void {
  if (kind === RESYNC) {
    es.addEventListener(RESYNC, () => dispatch(RESYNC, null));
    return;
  }
  es.addEventListener(kind, (e) => {
    let data: unknown = null;
    try {
      data = JSON.parse((e as MessageEvent<string>).data);
    } catch {
      return;
    }
    dispatch(kind, data);
  });
}

function open(): void {
  if (source || handlers.size === 0) return;
  const es = new EventSource("/api/events");
  source = es;
  for (const kind of handlers.keys()) listen(es, kind);
  if (!handlers.has(RESYNC)) listen(es, RESYNC);
  es.addEventListener("open", () => {
    retryDelay = 2000;
    if (connectedOnce) dispatch(RESYNC, null);
    connectedOnce = true;
  });
  es.addEventListener("error", () => {
    // the browser reconnects by itself unless the server answered with an error status
    if (es.readyState !== EventSource.CLOSED) return;
    es.close();
    if (source === es) source = null;
    window.clearTimeout(retryTimer);
    retryTimer = window.setTimeout(open, retryDelay);
    retryDelay = Math.min(retryDelay * 2, 60000);
  });
}

function close(): void {
  window.clearTimeout(retryTimer);
  source?.close();
  source = null;
  connectedOnce = false;
}

/** Calls fn for every message of the kind; returns the unsubscribe function. */
export function subscribe<T>(kind: string, fn: (data: T) => void): () => void {
  let set = handlers.get(kind);
  const isNew = !set;
  if (!set) {
    set = new Set();
    handlers.set(kind, set);
  }
  const h = fn as Handler;
  set.add(h);
  if (source && isNew && kind !== RESYNC) listen(source, kind);
  else open();
  return () => {
    set.delete(h);
    if (set.size === 0) handlers.delete(kind);
    if (handlers.size === 0) close();
  };
}

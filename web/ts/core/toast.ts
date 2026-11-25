export type ToastKind = "info" | "ok" | "bad";

export interface ToastOptions {
  kind?: ToastKind;
  /** ms until the toast disappears; 0 keeps it until closed */
  timeout?: number;
}

let container: HTMLElement | null = null;

function root(): HTMLElement {
  if (container?.isConnected) return container;
  container = document.createElement("div");
  container.className = "toasts";
  container.setAttribute("role", "status");
  container.setAttribute("aria-live", "polite");
  document.body.append(container);
  return container;
}

export function toast(message: string, opts: ToastOptions = {}): () => void {
  const kind = opts.kind ?? "info";
  const el = document.createElement("div");
  el.className = "toast" + (kind === "info" ? "" : " " + kind);
  const text = document.createElement("span");
  text.textContent = message;
  const close = document.createElement("button");
  close.type = "button";
  close.setAttribute("aria-label", "Schließen");
  close.textContent = "×";
  el.append(text, close);

  const host = root();
  host.append(el);
  while (host.childElementCount > 4) host.firstElementChild?.remove();

  let timer = 0;
  const dismiss = () => {
    window.clearTimeout(timer);
    el.remove();
  };
  close.addEventListener("click", dismiss);
  const timeout = opts.timeout ?? (kind === "bad" ? 6000 : 3000);
  if (timeout > 0) timer = window.setTimeout(dismiss, timeout);
  return dismiss;
}

/** Shows an error toast; for use in catch blocks. */
export function toastError(err: unknown, prefix = ""): void {
  if (err instanceof DOMException && err.name === "AbortError") return;
  const msg = err instanceof Error ? err.message : String(err);
  console.error(err);
  toast(prefix ? `${prefix}: ${msg}` : msg, { kind: "bad" });
}

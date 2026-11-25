import { RESYNC, subscribe } from "../core/live";
import { Controller } from "../core/registry";
import { swap } from "../core/swap";
import { toastError } from "../core/toast";

interface Props {
  /** fragment URL that renders the [data-live] element; empty = not live */
  url: string;
  /** SSE message kinds that trigger a reload */
  kinds: string[];
  /** debounce in ms */
  delay?: number;
}

const DEFAULT_DELAY = 300;

/**
 * Reloads the [data-live] child from a server fragment whenever one of the configured live messages arrives.
 * Open <details data-keep="…"> stay open across the swap; a hidden tab reloads once it becomes visible.
 */
export class LiveRegion extends Controller {
  private p: Props = { url: "", kinds: [] };
  private timer = 0;
  private pending = false;

  connect(): void {
    this.p = this.props(this.p);
    if (!this.p.url) return;
    for (const kind of [...this.p.kinds, RESYNC]) this.onCleanup(subscribe(kind, () => this.schedule()));
    this.listen(document, "visibilitychange", () => {
      if (!document.hidden && this.pending) this.schedule();
    });
    this.onCleanup(() => window.clearTimeout(this.timer));
  }

  private schedule(): void {
    if (document.hidden) {
      this.pending = true;
      return;
    }
    this.pending = false;
    window.clearTimeout(this.timer);
    this.timer = window.setTimeout(() => this.reload(), this.p.delay || DEFAULT_DELAY);
  }

  private reload(): void {
    const el = this.el.querySelector("[data-live]");
    if (!el) return;
    const open = new Set([...el.querySelectorAll<HTMLElement>("details[data-keep][open]")].map((d) => d.dataset.keep));
    swap(el, this.p.url)
      .then((next) => {
        for (const d of next.querySelectorAll<HTMLDetailsElement>("details[data-keep]")) {
          if (open.has(d.dataset.keep)) d.open = true;
        }
      })
      .catch((err) => toastError(err, "Aktualisieren"));
  }
}

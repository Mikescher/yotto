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
  /** a reload is in flight; further triggers queue exactly one follow-up instead of piling up requests */
  private loading = false;
  private again = false;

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
    if (this.loading) {
      this.again = true;
      return;
    }
    const el = this.el.querySelector("[data-live]");
    if (!el) return;
    this.loading = true;
    const open = new Set([...el.querySelectorAll<HTMLElement>("details[data-keep][open]")].map((d) => d.dataset.keep));
    swap(el, this.p.url)
      .then((next) => {
        for (const d of next.querySelectorAll<HTMLDetailsElement>("details[data-keep]")) {
          if (open.has(d.dataset.keep)) d.open = true;
        }
      })
      .catch((err) => toastError(err, "Aktualisieren"))
      .finally(() => {
        this.loading = false;
        if (this.again) {
          this.again = false;
          this.schedule();
        }
      });
  }
}

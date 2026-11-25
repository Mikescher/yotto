import { isPhone } from "../core/dom";
import { Controller } from "../core/registry";

const ITEM = ".it:not(:disabled):not([hidden])";

/** Enhances <details class="dd"> menus: one open at a time, outside click / Escape closes, viewport-aware placement, bottom sheet on phones. */
export class Dropdown extends Controller<HTMLDetailsElement> {
  private pop!: HTMLElement;
  private summary!: HTMLElement;
  private docCleanup: (() => void) | null = null;

  connect(): void {
    const pop = this.el.querySelector<HTMLElement>(":scope > .pop");
    const summary = this.el.querySelector<HTMLElement>(":scope > summary");
    if (!pop || !summary) return;
    this.pop = pop;
    this.summary = summary;
    summary.setAttribute("aria-expanded", String(this.el.open));

    this.listen(this.el, "toggle", () => (this.el.open ? this.opened() : this.closed()));
    this.listen(this.el, "keydown", (e) => this.onKey(e));
    this.listen(pop, "click", (e) => {
      const it = (e.target as Element).closest(ITEM);
      if (it && !it.closest("[data-keep-open]")) window.setTimeout(() => this.close(), 0);
    });
    if (this.el.open) this.opened();
  }

  disconnect(): void {
    this.unbindDocument();
  }

  close(focusTrigger = false): void {
    if (!this.el.open) return;
    this.el.open = false;
    if (focusTrigger) this.summary.focus();
  }

  private opened(): void {
    this.summary.setAttribute("aria-expanded", "true");
    for (const other of document.querySelectorAll<HTMLDetailsElement>("details.dd[open]")) {
      if (other !== this.el && !other.contains(this.el)) other.open = false;
    }
    this.place();
    this.bindDocument();
  }

  private closed(): void {
    this.summary.setAttribute("aria-expanded", "false");
    this.unbindDocument();
    this.el.classList.remove("sheet-open");
    this.pop.classList.remove("sheet", "placed");
    this.pop.style.left = this.pop.style.top = "";
  }

  private bindDocument(): void {
    this.unbindDocument();
    const onDown = (e: PointerEvent) => {
      const t = e.target as Node;
      if (!this.pop.contains(t) && !this.summary.contains(t)) this.close();
    };
    const onReflow = () => this.place();
    document.addEventListener("pointerdown", onDown, true);
    window.addEventListener("resize", onReflow);
    window.addEventListener("scroll", onReflow, true);
    this.docCleanup = () => {
      document.removeEventListener("pointerdown", onDown, true);
      window.removeEventListener("resize", onReflow);
      window.removeEventListener("scroll", onReflow, true);
    };
  }

  private unbindDocument(): void {
    this.docCleanup?.();
    this.docCleanup = null;
  }

  private place(): void {
    const sheet = isPhone();
    this.pop.classList.toggle("sheet", sheet);
    this.el.classList.toggle("sheet-open", sheet);
    if (sheet) {
      this.pop.classList.remove("placed");
      this.pop.style.left = this.pop.style.top = "";
      return;
    }
    this.pop.classList.add("placed");
    const r = this.summary.getBoundingClientRect();
    const w = this.pop.offsetWidth;
    const h = this.pop.offsetHeight;
    const vw = document.documentElement.clientWidth;
    const vh = window.innerHeight;
    let left = this.el.classList.contains("start") ? r.left : r.right - w;
    left = Math.max(8, Math.min(left, vw - w - 8));
    let top = r.bottom + 4;
    if (top + h > vh - 8 && r.top - 4 - h >= 8) top = r.top - 4 - h;
    this.pop.style.left = `${Math.round(left)}px`;
    this.pop.style.top = `${Math.round(top)}px`;
  }

  private onKey(e: KeyboardEvent): void {
    if (e.key === "Escape" && this.el.open) {
      e.preventDefault();
      this.close(true);
      return;
    }
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp" && e.key !== "Home" && e.key !== "End") return;
    // keep caret movement and option switching inside form fields
    const t = e.target as Element;
    if (t.closest("select, textarea") || (t.closest("input") && (e.key === "Home" || e.key === "End"))) return;
    const items = Array.from(this.pop.querySelectorAll<HTMLElement>(ITEM));
    if (!items.length) return;
    e.preventDefault();
    if (!this.el.open) this.el.open = true;
    const cur = items.indexOf(document.activeElement as HTMLElement);
    let next: number;
    if (e.key === "Home") next = 0;
    else if (e.key === "End") next = items.length - 1;
    else if (cur < 0) next = e.key === "ArrowDown" ? 0 : items.length - 1;
    else next = (cur + (e.key === "ArrowDown" ? 1 : -1) + items.length) % items.length;
    items[next].focus();
  }
}

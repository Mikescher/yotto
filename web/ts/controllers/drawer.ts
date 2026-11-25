import { isPhone } from "../core/dom";
import { Controller } from "../core/registry";

/** Toggle button for the admin nav drawer on phones (body.drawer). */
export class Drawer extends Controller<HTMLButtonElement> {
  connect(): void {
    this.listen(this.el, "click", () => this.set(!document.body.classList.contains("drawer")));
    this.listen(document, "click", (e) => {
      const t = e.target as Element;
      if (t.closest("[data-drawer-close]") || t.closest(".rail a")) this.set(false);
    });
    this.listen(document, "keydown", (e) => {
      if (e.key === "Escape" && document.body.classList.contains("drawer")) {
        this.set(false);
        this.el.focus();
      }
    });
    this.listen(window, "resize", () => {
      if (!isPhone()) this.set(false);
    });
  }

  disconnect(): void {
    this.set(false);
  }

  private set(open: boolean): void {
    document.body.classList.toggle("drawer", open);
    this.el.setAttribute("aria-expanded", String(open));
    if (open) document.querySelector<HTMLElement>(".rail a")?.focus();
  }
}

import { isPhone } from "../core/dom";
import { fold } from "../core/fold";
import { Controller } from "../core/registry";

/** Filters the playlist dropdown by name; Enter opens the first match. Sits on the same <details> as the dropdown controller. */
export class PlaylistPicker extends Controller<HTMLDetailsElement> {
  connect(): void {
    const input = this.el.querySelector<HTMLInputElement>("[data-pl-find]");
    if (!input) return;

    this.listen(input, "input", () => this.filter(input.value));
    this.listen(input, "keydown", (e) => {
      if (e.key !== "Enter") return;
      e.preventDefault();
      this.el.querySelector<HTMLAnchorElement>("a.it:not([hidden])")?.click();
    });
    this.listen(this.el, "toggle", () => {
      if (!this.el.open) return;
      input.value = "";
      this.filter("");
      if (!isPhone()) input.focus();
    });
  }

  private filter(raw: string): void {
    const terms = fold(raw).split(/\s+/).filter(Boolean);
    let any = false;
    for (const el of this.el.querySelectorAll<HTMLElement>("a.it")) {
      const name = el.dataset.name ?? "";
      const show = terms.every((t) => name.includes(t));
      el.hidden = !show;
      any ||= show;
    }
    const none = this.el.querySelector<HTMLElement>("[data-pl-none]");
    if (none) none.hidden = any;
  }
}

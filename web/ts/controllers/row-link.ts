import { Controller } from "../core/registry";

/** Makes a whole table row open data-href; clicks on links, buttons and inputs keep their own behaviour. */
export class RowLink extends Controller<HTMLTableRowElement> {
  connect(): void {
    this.listen(this.el, "click", (e) => {
      const t = e.target as Element;
      if (t.closest("a, button, input, select, textarea, label, form, details")) return;
      if (window.getSelection()?.toString()) return;
      const href = this.el.dataset.href;
      if (!href) return;
      if (e.ctrlKey || e.metaKey || e.button === 1) window.open(href, "_blank");
      else window.location.href = href;
    });
  }
}

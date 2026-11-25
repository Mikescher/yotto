import { Controller } from "../core/registry";
import { getTheme, setTheme, THEME_EVENT, type Theme } from "../core/theme";

/** Radio items with data-theme-value="system|light|dark". */
export class ThemeMenu extends Controller {
  connect(): void {
    this.sync();
    this.listen(document, THEME_EVENT, () => this.sync());
    this.listen(this.el, "click", (e) => {
      const btn = (e.target as Element).closest<HTMLElement>("[data-theme-value]");
      if (btn) setTheme(btn.dataset.themeValue as Theme);
    });
  }

  private sync(): void {
    const cur = getTheme();
    for (const btn of this.el.querySelectorAll<HTMLElement>("[data-theme-value]")) {
      btn.setAttribute("aria-checked", String(btn.dataset.themeValue === cur));
    }
  }
}

import { Controller } from "../core/registry";

/** Asks for confirmation before a form submits; message in data-confirm. */
export class Confirm extends Controller<HTMLFormElement> {
  connect(): void {
    this.listen(this.el, "submit", (e) => {
      const msg = this.el.dataset.confirm ?? "Wirklich?";
      if (!window.confirm(msg)) e.preventDefault();
    });
  }
}

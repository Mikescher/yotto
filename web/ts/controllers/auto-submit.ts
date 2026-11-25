import { Controller } from "../core/registry";

/** Submits a GET filter form as soon as one of its fields changes. */
export class AutoSubmit extends Controller<HTMLFormElement> {
  connect(): void {
    this.listen(this.el, "change", () => this.el.requestSubmit());
  }
}

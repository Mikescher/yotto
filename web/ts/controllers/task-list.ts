import { Controller } from "../core/registry";

/** Download tasks in the playlist form: "+ Task" clones the <template> row, "Entfernen" drops a row (deleted on
 *  save); an empty archive path follows the target path as "<target>.archive". */
export class TaskList extends Controller {
  connect(): void {
    this.listen(this.el, "click", (e) => {
      const btn = (e.target as Element).closest<HTMLButtonElement>("button[data-action]");
      if (!btn || !this.el.contains(btn)) return;
      if (btn.dataset.action === "add") this.add();
      else if (btn.dataset.action === "remove") btn.closest(".dl-task")?.remove();
    });
    this.listen(this.el, "change", (e) => {
      const input = e.target as HTMLInputElement;
      if (input.dataset.role !== "target") return;
      const task = input.closest(".dl-task");
      const archive = task?.querySelector<HTMLInputElement>("input[data-role=archive]");
      const target = input.value.trim().replace(/\/+$/, "");
      if (archive && archive.value.trim() === "" && target !== "") archive.value = target + ".archive";
    });
  }

  private add(): void {
    const tpl = this.el.querySelector<HTMLTemplateElement>(":scope > template");
    const list = this.el.querySelector<HTMLElement>(".dl-list");
    if (!tpl || !list) return;
    const row = tpl.content.firstElementChild?.cloneNode(true) as HTMLElement | undefined;
    if (!row) return;
    list.append(row);
    row.querySelector<HTMLInputElement>("input[name=dl_task_name]")?.focus();
  }
}

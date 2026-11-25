import { RESYNC, subscribe } from "../core/live";
import { Controller } from "../core/registry";
import { swap } from "../core/swap";
import { toastError } from "../core/toast";

interface Props {
  /** jobs list URL with the current filter */
  fragment: string;
  /** ID of the job shown in the detail box */
  selected: string;
}

interface JobMsg {
  id: string;
  state: string;
  progress: number | null;
  progressText: string | null;
}

const REFRESH_DELAY = 300;

function withParam(url: string, key: string, value: string): string {
  const u = new URL(url, window.location.origin);
  u.searchParams.set(key, value);
  return u.pathname + u.search;
}

/** Keeps job table and detail header of the jobs page live: progress in place, everything else as re-rendered fragment. */
export class JobsPage extends Controller {
  private p: Props = { fragment: "/admin/jobs", selected: "" };
  private listTimer = 0;
  private headTimer = 0;
  /** last state per job that caused a refresh without finding its row (e.g. filtered out) */
  private absent = new Map<string, string>();

  connect(): void {
    this.p = this.props(this.p);
    this.onCleanup(subscribe<JobMsg>("job", (m) => this.onJob(m)));
    this.onCleanup(subscribe("jobs.summary", () => this.refreshList()));
    this.onCleanup(
      subscribe(RESYNC, () => {
        this.refreshList();
        this.refreshHead();
      }),
    );
    this.onCleanup(() => {
      window.clearTimeout(this.listTimer);
      window.clearTimeout(this.headTimer);
    });
  }

  private onJob(m: JobMsg): void {
    const row = this.el.querySelector<HTMLElement>(`[data-jobs-list] tr[data-job="${CSS.escape(m.id)}"]`);
    if (row && row.dataset.state === m.state && m.state === "running") updateProgress(row, m);
    else if (row || this.absent.get(m.id) !== m.state) {
      if (!row) this.absent.set(m.id, m.state);
      this.refreshList();
    }

    if (m.id !== this.p.selected) return;
    const head = this.el.querySelector<HTMLElement>("[data-job-head]");
    if (head && head.dataset.state === m.state && m.state === "running") updateProgress(head, m);
    else this.refreshHead();
  }

  private refreshList(): void {
    window.clearTimeout(this.listTimer);
    this.listTimer = window.setTimeout(() => {
      const el = this.el.querySelector("[data-jobs-list]");
      if (el) swap(el, withParam(this.p.fragment, "fragment", "table")).catch((err) => toastError(err, "Jobs laden"));
    }, REFRESH_DELAY);
  }

  private refreshHead(): void {
    if (!this.p.selected) return;
    window.clearTimeout(this.headTimer);
    this.headTimer = window.setTimeout(() => {
      const el = this.el.querySelector("[data-job-head]");
      const url = withParam(this.p.fragment.replace(/^\/admin\/jobs/, "/admin/jobs/" + encodeURIComponent(this.p.selected)), "fragment", "detail");
      if (el) swap(el, url).catch((err) => toastError(err, "Job laden"));
    }, REFRESH_DELAY);
  }
}

function updateProgress(root: HTMLElement, m: JobMsg): void {
  const box = root.querySelector<HTMLElement>("[data-prog]");
  if (!box) return;
  const bar = box.querySelector("progress");
  if (bar) {
    if (m.progress === null) bar.removeAttribute("value");
    else bar.value = m.progress;
  }
  const text = box.querySelector(".pt");
  if (text) text.textContent = m.progressText ?? (m.progress === null ? "" : `${Math.floor(m.progress * 100)} %`);
}

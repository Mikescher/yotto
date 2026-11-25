import { subscribe } from "../core/live";
import { Controller } from "../core/registry";

interface Summary {
  running: number;
  queued: number;
}

/** Must match pillText in views/admin_jobs.go. */
export function jobsPillText(s: Summary): string {
  if (s.running > 0 && s.queued > 0) return `${s.running} laufen · ${s.queued} wartend`;
  if (s.running > 0) return `${s.running} laufen`;
  if (s.queued > 0) return `${s.queued} wartend`;
  return "Keine Jobs";
}

/** Top-bar pill with the number of running and queued jobs, live via SSE. */
export class JobsPill extends Controller<HTMLAnchorElement> {
  connect(): void {
    // the pill is hidden on phones; no stream just for it there
    if (getComputedStyle(this.el).display === "none") return;
    this.onCleanup(subscribe<Summary>("jobs.summary", (s) => this.render(s)));
  }

  private render(s: Summary): void {
    this.el.classList.remove("idle", "run", "wait");
    this.el.classList.add(s.running > 0 ? "run" : s.queued > 0 ? "wait" : "idle");
    const text = this.el.querySelector("[data-pill-text]");
    if (text) text.textContent = jobsPillText(s);
  }
}

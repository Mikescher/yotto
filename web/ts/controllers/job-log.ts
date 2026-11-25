import { delegate } from "../core/dom";
import { getJSON } from "../core/http";
import { RESYNC, subscribe } from "../core/live";
import { Controller } from "../core/registry";
import { toast, toastError } from "../core/toast";

interface Props {
  id: string;
  /** byte offset after the server-rendered tail */
  next: number;
  active: boolean;
}

interface Chunk {
  text: string;
  next: number;
  state: string;
}

// keep in sync with services/jobs (LogTimeFormat, level markers)
const TIME_LEN = "2006-01-02 15:04:05.000".length;
const LEVEL_CLASS: Record<string, string> = { E: "e", W: "w", $: "g", ">": "o" };
const MAX_LINES = 5000;
const FULL_CHUNK = 200 << 10;

function lineElement(raw: string): HTMLDivElement {
  const div = document.createElement("div");
  const ts = raw.slice(0, TIME_LEN);
  if (raw.length >= TIME_LEN + 3 && raw[TIME_LEN] === " " && raw[TIME_LEN + 2] === " " && /^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d{3}$/.test(ts)) {
    const cls = LEVEL_CLASS[raw[TIME_LEN + 1]];
    if (cls) div.className = cls;
    const d = document.createElement("span");
    d.className = "d";
    d.title = ts;
    d.textContent = ts.slice(11, 19);
    div.append(d, " " + raw.slice(TIME_LEN + 3));
  } else {
    div.textContent = raw;
  }
  return div;
}

/** Job log with live tail: appends new lines while the job runs and follows the end unless scrolled up. */
export class JobLog extends Controller {
  private p: Props = { id: "", next: 0, active: false };
  private busy = false;
  private again = false;
  private stops: (() => void)[] = [];

  connect(): void {
    this.p = this.props(this.p);
    this.el.scrollTop = this.el.scrollHeight;
    this.onCleanup(delegate(document, "click", "[data-log-copy]", () => this.copy()));
    if (!this.p.active) return;

    this.stops.push(
      subscribe<{ id: string }>("job.log", (m) => {
        if (m.id === this.p.id) this.load();
      }),
      subscribe<{ id: string; state: string }>("job", (m) => {
        if (m.id === this.p.id && m.state !== "running" && m.state !== "queued") this.load(true);
      }),
      subscribe(RESYNC, () => this.load()),
    );
    this.onCleanup(() => this.stop());
    this.load();
  }

  private stop(): void {
    for (const fn of this.stops.splice(0)) fn();
  }

  private async load(final = false): Promise<void> {
    if (this.busy) {
      this.again = true;
      return;
    }
    this.busy = true;
    try {
      for (;;) {
        this.again = false;
        const c = await getJSON<Chunk>(`/admin/jobs/${encodeURIComponent(this.p.id)}/log?offset=${this.p.next}`);
        if (!this.el.isConnected) return;
        this.append(c.text);
        this.p.next = c.next;
        if (c.state !== "running" && c.state !== "queued") final = true;
        if (c.text.length >= FULL_CHUNK) continue;
        if (!this.again) break;
      }
      if (final) this.stop();
    } catch (err) {
      toastError(err, "Log laden");
    } finally {
      this.busy = false;
    }
  }

  private append(text: string): void {
    if (!text) return;
    const follow = this.el.scrollTop + this.el.clientHeight >= this.el.scrollHeight - 8;
    this.el.querySelector("[data-log-empty]")?.remove();
    const frag = document.createDocumentFragment();
    for (const raw of text.replace(/\n$/, "").split("\n")) frag.append(lineElement(raw));
    this.el.append(frag);
    while (this.el.childElementCount > MAX_LINES) this.el.firstElementChild?.remove();
    if (follow) this.el.scrollTop = this.el.scrollHeight;
  }

  private copy(): void {
    navigator.clipboard
      .writeText(this.el.innerText)
      .then(() => toast("Log kopiert", { kind: "ok" }))
      .catch((err) => toastError(err, "Kopieren"));
  }
}

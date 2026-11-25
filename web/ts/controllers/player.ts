import { prefs } from "../core/prefs";
import { Controller } from "../core/registry";
import { swap } from "../core/swap";
import { toast } from "../core/toast";

/** modes the player handles itself; the external ones only change what a click in the library does */
const INLINE = ["auto", "file"];
const MODES = ["auto", "file", "download", "vlc", "youtube"];
const EXTERNAL_HINT: Record<string, string> = {
  download: "lädt die Datei herunter",
  vlc: "öffnet VLC",
  youtube: "öffnet die Originalseite",
};
const SEEK_STEP = 5;

interface Props {
  key: string;
  defaultMode: string;
  /** MIME types with codecs; the file is playable when canPlayType accepts any of them */
  types: string[];
  format: string;
  back: string;
  sort: string;
  seed: string;
  missing: boolean;
}

interface LibPrefs {
  mode?: string;
  sort?: string;
  seed?: string;
  [k: string]: unknown;
}

const isTyping = (t: EventTarget | null): boolean =>
  t instanceof Element && !!t.closest("input, textarea, select, [contenteditable]:not([contenteditable=false])");

/**
 * Watch page: picks file playback or the "not supported" hint (mode auto), switches the playlist's play mode
 * (stored in the same preference as the library), tabs, description timestamps and keyboard shortcuts.
 */
export class Player extends Controller {
  private p!: Props;
  private video: HTMLVideoElement | null = null;
  private note: HTMLElement | null = null;
  private mode = "auto";

  connect(): void {
    this.p = this.props<Props>({ key: "", defaultMode: "auto", types: [], format: "", back: "/", sort: "", seed: "", missing: false });
    this.video = this.el.querySelector("video");
    this.note = this.el.querySelector("[data-player-note]");
    this.mode = this.storedMode();

    this.bind();
    this.renderMode();
    if (this.video) this.start(this.inlineMode(), true);
    void this.syncUpNext();
  }

  // ---------- mode ----------

  private libPrefs(): LibPrefs {
    return prefs.get<LibPrefs>(`lib.${this.p.key}`, {}) ?? {};
  }

  private storedMode(): string {
    const m = this.libPrefs().mode;
    return typeof m === "string" && MODES.includes(m) ? m : this.p.defaultMode;
  }

  /** the watch page always plays inline; for an external mode it falls back to the default, else auto */
  private inlineMode(): string {
    if (INLINE.includes(this.mode)) return this.mode;
    return INLINE.includes(this.p.defaultMode) ? this.p.defaultMode : "auto";
  }

  private setMode(mode: string): void {
    this.mode = mode;
    const stored = this.libPrefs();
    if (mode === this.p.defaultMode) delete stored.mode;
    else stored.mode = mode;
    if (Object.keys(stored).length) prefs.set(`lib.${this.p.key}`, stored);
    else prefs.remove(`lib.${this.p.key}`);
    this.renderMode();
    if (EXTERNAL_HINT[mode]) toast(`Ein Klick auf ein Video in der Bibliothek ${EXTERNAL_HINT[mode]} – ⓘ führt zur Detailseite`);
    else if (this.video) this.start(mode, false);
  }

  private renderMode(): void {
    let label = "";
    for (const it of document.querySelectorAll<HTMLElement>("[data-player-mode]")) {
      const on = it.dataset.playerMode === this.mode;
      it.setAttribute("aria-checked", String(on));
      if (it.dataset.playerMode === this.inlineMode()) label = it.querySelector(".lbl")?.firstChild?.textContent?.trim() ?? "";
    }
    const el = document.querySelector<HTMLElement>("[data-player-mode-label]");
    if (el && label) el.textContent = label;
  }

  // ---------- playback ----------

  private canPlay(): boolean {
    const v = this.video;
    if (!v) return false;
    return this.p.types.some((t) => v.canPlayType(t) !== "");
  }

  private start(mode: string, initial: boolean): void {
    const v = this.video;
    if (!v) return;
    if (mode === "auto" && !this.canPlay()) {
      this.showNote(`Dieser Browser kann ${this.p.format || "dieses Format"} wahrscheinlich nicht abspielen.`, "Format wird vermutlich nicht unterstützt");
      v.preload = "none";
      v.pause();
      return;
    }
    this.hideNote();
    v.preload = "auto";
    if (!initial && v.error) v.load();
    v.play().catch(() => {
      /* autoplay refused; the native controls remain */
    });
  }

  private showNote(text: string, title: string): void {
    if (!this.note) return;
    const t = this.note.querySelector("[data-player-note-text]");
    if (t) t.textContent = text;
    const h = this.note.querySelector("[data-player-note-title]");
    if (h) h.textContent = title;
    this.note.hidden = false;
    this.el.classList.add("noted");
  }

  private hideNote(): void {
    if (this.note) this.note.hidden = true;
    this.el.classList.remove("noted");
  }

  private seekTo(sec: number): void {
    const v = this.video;
    if (!v) return;
    v.currentTime = sec;
    if (v.paused) v.play().catch(() => {});
    this.el.scrollIntoView({ block: "nearest", behavior: "smooth" });
  }

  private toggleFullscreen(): void {
    if (document.fullscreenElement) {
      void document.exitFullscreen();
      return;
    }
    const v = this.video;
    if (!v) return;
    if (v.requestFullscreen) void v.requestFullscreen().catch(() => {});
    else (v as HTMLVideoElement & { webkitEnterFullscreen?: () => void }).webkitEnterFullscreen?.();
  }

  // ---------- up next ----------

  /** "Weiter in …" follows the playlist's current sort; without ?sort= in the URL that is the browser preference. */
  private async syncUpNext(): Promise<void> {
    if (new URLSearchParams(location.search).has("sort")) return;
    const st = this.libPrefs();
    const sort = typeof st.sort === "string" ? st.sort : "";
    if (!sort || (sort === this.p.sort && (sort !== "random" || st.seed === this.p.seed))) return;
    const box = document.getElementById("upnext");
    if (!box) return;
    const q = new URLSearchParams({ fragment: "upnext", sort });
    if (sort === "random" && typeof st.seed === "string") q.set("seed", st.seed);
    try {
      await swap(box, `${location.pathname}?${q.toString()}`);
    } catch {
      /* the server-rendered list stays */
    }
  }

  // ---------- events ----------

  private bind(): void {
    const v = this.video;
    if (v) {
      this.listen(v, "error", () => {
        if (!v.error || v.error.code === MediaError.MEDIA_ERR_ABORTED) return;
        this.showNote(`Die Datei (${this.p.format || "unbekanntes Format"}) ließ sich nicht abspielen.`, "Wiedergabe fehlgeschlagen");
      });
    }

    this.listen(document, "click", (e) => {
      const t = e.target as Element;

      const m = t.closest<HTMLElement>("[data-player-mode]");
      if (m) {
        if (m.dataset.playerMode) this.setMode(m.dataset.playerMode);
        return;
      }

      if (t.closest("[data-player-force]")) {
        this.hideNote();
        if (v) {
          v.preload = "auto";
          if (v.error) v.load();
          v.play().catch(() => {});
        }
        return;
      }

      const tab = t.closest<HTMLAnchorElement>("a[data-tab]");
      if (tab && !(e instanceof MouseEvent && (e.ctrlKey || e.metaKey || e.shiftKey || e.button !== 0))) {
        e.preventDefault();
        this.showTab(tab.dataset.tab ?? "desc");
        return;
      }

      const seek = t.closest<HTMLElement>("[data-seek]");
      if (seek && v && !(e instanceof MouseEvent && (e.ctrlKey || e.metaKey || e.shiftKey))) {
        e.preventDefault();
        this.seekTo(Number(seek.dataset.seek));
      }
    });

    this.listen(document, "keydown", (e) => this.onKey(e));
  }

  private showTab(key: string): void {
    for (const a of document.querySelectorAll<HTMLElement>("a[data-tab]")) a.setAttribute("aria-selected", String(a.dataset.tab === key));
    for (const p of document.querySelectorAll<HTMLElement>(".panel[role=tabpanel]")) p.hidden = p.id !== `tab-${key}`;
    const q = new URLSearchParams(location.search);
    if (key === "desc") q.delete("tab");
    else q.set("tab", key);
    const qs = q.toString();
    history.replaceState(history.state, "", location.pathname + (qs ? `?${qs}` : ""));
  }

  private onKey(e: KeyboardEvent): void {
    if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey || isTyping(e.target)) return;
    if (document.querySelector("details.dd[open]")) return;
    const v = this.video;
    const t = e.target instanceof Element ? e.target : null;

    switch (e.key) {
      case " ":
      case "k":
        // Space activates a focused button/link; on the focused <video> the native controls toggle playback themselves
        if (!v || (e.key === " " && (t === v || t?.closest("button, a, summary")))) return;
        e.preventDefault();
        if (v.paused) {
          this.hideNote();
          v.preload = "auto";
          v.play().catch(() => {});
        } else v.pause();
        break;
      case "ArrowLeft":
      case "ArrowRight":
        if (!v || !Number.isFinite(v.duration)) return;
        e.preventDefault();
        v.currentTime = Math.max(0, Math.min(v.duration, v.currentTime + (e.key === "ArrowLeft" ? -SEEK_STEP : SEEK_STEP)));
        break;
      case "f":
      case "F":
        if (!v) return;
        e.preventDefault();
        this.toggleFullscreen();
        break;
      case "Escape":
        if (document.fullscreenElement) return;
        e.preventDefault();
        location.href = this.p.back;
        break;
    }
  }
}

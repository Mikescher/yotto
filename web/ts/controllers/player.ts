import { type Caps, chooseSource, INFO_HASH, isAppleMobile, nativeDoubleTapSeek, type Source, transcodeSource } from "../core/playback";
import { prefs } from "../core/prefs";
import { Controller } from "../core/registry";
import { swap } from "../core/swap";
import { toast } from "../core/toast";

/** modes the player handles itself; the external ones only change what a click in the library does */
const INLINE = ["auto", "transcode", "file"];
const MODES = ["auto", "transcode", "file", "download", "vlc", "youtube"];
const EXTERNAL_HINT: Record<string, string> = {
  download: "lädt die Datei herunter",
  vlc: "öffnet VLC",
  youtube: "öffnet die Originalseite",
};
const SEEK_STEP = 5;
/** arrow keys in a live transcode collect presses before the stream restarts */
const LIVE_SEEK_DELAY = 400;
/** a live stream that stops further than this before the end broke off (e.g. the server ended it during a pause) */
const LIVE_END_SLACK = 3;
/** double tap on the left/right of the video: seconds per tap, longest gap between taps (ms) */
const TAP_STEP = 10;
const TAP_GAP = 300;
/** taps this close to the bottom edge belong to the native controls (px) */
const TAP_CONTROLS = 56;

interface Props {
  key: string;
  defaultMode: string;
  /** MIME types with codecs; the file is playable when canPlayType accepts any of them */
  types: string[];
  /** the same on iPhone/iPad */
  appleTypes: string[];
  format: string;
  back: string;
  sort: string;
  seed: string;
  missing: boolean;
  start: number;
  /** exact length in seconds (ffprobe); a live stream does not know it */
  duration: number;
  file: string;
  cached: string;
  cachedType: string;
  live: string;
  liveType: string;
  /** signed HLS playlist, "" when the duration is unknown */
  hls: string;
}

interface LibPrefs {
  mode?: string;
  sort?: string;
  seed?: string;
  [k: string]: unknown;
}

const isTyping = (t: EventTarget | null): boolean =>
  t instanceof Element && !!t.closest("input, textarea, select, [contenteditable]:not([contenteditable=false])");

const clock = (sec: number): string => {
  const s = Math.max(0, Math.floor(sec));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const ss = String(s % 60).padStart(2, "0");
  return h > 0 ? `${h}:${String(m).padStart(2, "0")}:${ss}` : `${m}:${ss}`;
};

/**
 * Watch page: picks the source per play mode (auto: file if the browser can play it, else the cached transcode,
 * else a live transcode), switches the playlist's play mode (stored in the same preference as the library),
 * drives the seek bar of live transcodes (a seek restarts the stream at ?t=), tabs, description timestamps
 * and keyboard shortcuts.
 */
export class Player extends Controller {
  private p!: Props;
  private video: HTMLVideoElement | null = null;
  private note: HTMLElement | null = null;
  private bar: HTMLElement | null = null;
  private seekInput: HTMLInputElement | null = null;
  private mode = "auto";
  private source: Source = "file";
  /** position of the live stream's first frame in the video */
  private liveOffset = 0;
  private dragging = false;
  private pendingSeek: number | null = null;
  private seekTimer = 0;
  /** auto mode switched to a transcode after the file failed; a second failure does not loop */
  private fellBack = false;
  /** position to seek to once an HLS stream knows its duration */
  private hlsStart = 0;
  private lastTap = { at: 0, side: 0 };
  private tapEl: HTMLElement | null = null;
  private tapTimer = 0;
  private tapSum = 0;

  connect(): void {
    this.p = this.props<Props>({
      key: "", defaultMode: "auto", types: [], appleTypes: [], format: "", back: "/", sort: "", seed: "", missing: false,
      start: 0, duration: 0, file: "", cached: "", cachedType: "", live: "", liveType: "", hls: "",
    });
    this.video = this.el.querySelector("video");
    this.note = this.el.querySelector("[data-player-note]");
    this.bar = document.querySelector("[data-player-bar]");
    this.seekInput = this.bar?.querySelector<HTMLInputElement>("[data-player-seek]") ?? null;
    this.mode = this.storedMode();

    this.bind();
    this.renderMode();
    if (this.video) this.play(this.choose(this.inlineMode()), this.p.start, true, location.hash !== INFO_HASH);
    void this.syncUpNext();
  }

  disconnect(): void {
    window.clearTimeout(this.seekTimer);
    window.clearTimeout(this.tapTimer);
    this.stopStream();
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
    else if (this.video) {
      this.fellBack = false;
      const next = this.choose(mode);
      if (next !== this.source || this.video.error) this.play(next, this.position(), false);
    }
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

  private caps(): Caps {
    const v = this.video;
    return {
      canPlay: (t) => !!v && v.canPlayType(t) !== "",
      appleMobile: isAppleMobile(navigator.userAgent, navigator.maxTouchPoints),
    };
  }

  private transcodeSource(): Source {
    return transcodeSource(this.caps(), this.p);
  }

  private choose(mode: string): Source {
    return chooseSource(mode, this.caps(), this.p);
  }

  private live(): boolean {
    return this.source === "live";
  }

  /** current position in the video (a live stream starts at liveOffset) */
  private position(): number {
    const v = this.video;
    if (!v) return 0;
    return this.live() ? this.liveOffset + v.currentTime : v.currentTime;
  }

  /** start = false only loads the source on the next play (preload none: a live stream does not start ffmpeg yet) */
  private play(source: Source, at: number, initial: boolean, start = true): void {
    const v = this.video;
    if (!v) return;
    this.hideNote();
    const t = Math.max(0, Math.floor(at));
    this.source = source;
    if (source === "live") {
      this.liveOffset = this.p.duration > 0 ? Math.min(t, Math.max(0, Math.floor(this.p.duration) - 1)) : t;
      v.src = `${this.p.live}?t=${this.liveOffset}`;
    } else if (source === "hls") {
      // media fragments (#t=) are not reliable on playlists
      this.hlsStart = t;
      v.src = this.p.hls;
    } else if (!(initial && source === "file")) {
      // the server renders the file URL (with #t=) as src; anything else replaces it
      const base = source === "cached" ? this.p.cached : this.p.file;
      v.src = t > 0 ? `${base}#t=${t}` : base;
    }
    v.preload = start ? "auto" : "none";
    this.renderBar();
    if (!start) return;
    v.play().catch(() => {
      /* autoplay refused; the native controls remain */
    });
  }

  /** ends a live request (ffmpeg on the server stops right away) or the segment requests of an HLS stream */
  private stopStream(): void {
    const v = this.video;
    if (!v || !(this.live() || this.source === "hls")) return;
    v.pause();
    v.removeAttribute("src");
    v.load();
  }

  private renderBar(): void {
    if (!this.bar) return;
    const on = this.live();
    this.bar.hidden = !on;
    if (!on) return;
    this.updateBar(this.pendingSeek ?? this.position());
  }

  private updateBar(pos: number): void {
    if (!this.bar || this.bar.hidden) return;
    const posEl = this.bar.querySelector("[data-player-pos]");
    if (posEl) posEl.textContent = clock(pos);
    if (this.seekInput && !this.dragging) this.seekInput.value = String(Math.floor(pos));
  }

  private showNote(text: string, title: string): void {
    if (!this.note) return;
    const t = this.note.querySelector("[data-player-note-text]");
    if (t) t.textContent = text;
    const h = this.note.querySelector("[data-player-note-title]");
    if (h) h.textContent = title;
    const tc = this.note.querySelector<HTMLElement>("[data-player-transcode]");
    if (tc) tc.hidden = this.source !== "file";
    const fb = this.note.querySelector<HTMLElement>("[data-player-force]");
    if (fb) fb.hidden = this.source === "file";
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
    if (this.live()) {
      this.play("live", sec, false);
    } else {
      v.currentTime = sec;
      if (v.paused) v.play().catch(() => {});
    }
    this.el.scrollIntoView({ block: "nearest", behavior: "smooth" });
  }

  /** arrow keys: in a live stream the restart waits until the presses stop */
  private step(delta: number): void {
    const v = this.video;
    if (!v) return;
    const dur = this.live() ? this.p.duration : v.duration;
    if (!Number.isFinite(dur) || dur <= 0) return;
    const from = this.pendingSeek ?? this.position();
    const to = Math.max(0, Math.min(dur, from + delta));
    if (!this.live()) {
      v.currentTime = to;
      return;
    }
    this.pendingSeek = to;
    this.updateBar(to);
    window.clearTimeout(this.seekTimer);
    this.seekTimer = window.setTimeout(() => {
      const target = this.pendingSeek;
      this.pendingSeek = null;
      if (target !== null) this.play("live", target, false);
    }, LIVE_SEEK_DELAY);
  }

  /** after a failed live request: the status says whether the server was busy or ffmpeg failed */
  private async explainLiveError(): Promise<void> {
    const url = `${this.p.live}?t=${this.liveOffset}`;
    const ac = new AbortController();
    let text = "Der Live-Transcode ließ sich nicht abspielen.";
    try {
      const r = await fetch(url, { signal: ac.signal, cache: "no-store" });
      if (!r.ok) text = (await r.text()).trim() || `HTTP ${r.status}`;
    } catch {
      /* network error: keep the generic text */
    } finally {
      ac.abort();
    }
    if (this.live()) this.showNote(text, "Transcode fehlgeschlagen");
  }

  /**
   * the live stream ended before the video does: the server stops streams that a paused player stopped reading.
   * A stream that played less than 2 s is not resumed, so a file that breaks at one spot does not restart forever.
   */
  private brokeOff(): boolean {
    const v = this.video;
    if (!v || !this.live() || this.p.duration <= 0 || v.currentTime < 2) return false;
    return this.position() < this.p.duration - LIVE_END_SLACK;
  }

  /** continues a broken-off live stream at the current position; while paused, it starts with the next play */
  private resumeLive(): void {
    const v = this.video;
    if (!v) return;
    this.play("live", this.position(), false, !v.paused);
  }

  private onError(): void {
    const v = this.video;
    if (!v || !v.error || v.error.code === MediaError.MEDIA_ERR_ABORTED || !v.getAttribute("src")) return;
    if (this.source === "file" && this.mode !== "file" && !this.fellBack) {
      this.fellBack = true;
      toast("Die Datei lässt sich hier nicht abspielen – weiter als Transcode");
      this.play(this.transcodeSource(), this.position(), false);
      return;
    }
    if (this.source === "cached" || this.source === "hls") {
      this.play("live", this.position(), false);
      return;
    }
    if (this.live()) {
      // a stream that played and broke off is resumed; one that fails from the start (busy, ffmpeg error) is explained
      if (this.brokeOff()) this.resumeLive();
      else void this.explainLiveError();
      return;
    }
    this.showNote(`Die Datei (${this.p.format || "unbekanntes Format"}) ließ sich nicht abspielen.`, "Wiedergabe fehlgeschlagen");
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

  // ---------- touch gestures ----------

  /**
   * double tap on the left or right third of the video jumps 10 s back or ahead; every further tap within the gap
   * adds another 10 s. Single taps stay with the native controls, and so does the double tap where they seek themselves.
   */
  private onTap(e: PointerEvent): void {
    const v = this.video;
    if (!v || e.pointerType !== "touch" || (nativeDoubleTapSeek(navigator.userAgent) && !this.live())) return;
    const r = v.getBoundingClientRect();
    const x = (e.clientX - r.left) / r.width;
    const side = e.clientY > r.bottom - TAP_CONTROLS ? 0 : x < 0.35 ? -1 : x > 0.65 ? 1 : 0;
    const prev = this.lastTap;
    this.lastTap = { at: e.timeStamp, side };
    if (side === 0 || prev.side !== side || e.timeStamp - prev.at > TAP_GAP) return;
    e.preventDefault();
    this.step(side * TAP_STEP);
    this.showTap(side);
  }

  private showTap(side: number): void {
    if (!this.tapEl) {
      this.tapEl = document.createElement("div");
      this.tapEl.className = "ptap";
      this.tapEl.setAttribute("aria-hidden", "true");
      this.el.append(this.tapEl);
    }
    const el = this.tapEl;
    if (el.dataset.side !== String(side) || el.hidden) this.tapSum = 0;
    this.tapSum += TAP_STEP;
    el.dataset.side = String(side);
    el.textContent = `${side < 0 ? "−" : "+"}${this.tapSum} s`;
    el.hidden = false;
    // restart the fade
    el.classList.remove("on");
    void el.offsetWidth;
    el.classList.add("on");
    window.clearTimeout(this.tapTimer);
    this.tapTimer = window.setTimeout(() => {
      el.hidden = true;
      el.classList.remove("on");
    }, 700);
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
      this.listen(v, "error", () => this.onError());
      this.listen(v, "timeupdate", () => {
        if (this.live() && this.pendingSeek === null) this.updateBar(this.position());
      });
      // "ended" pauses the element, so this one always plays on
      this.listen(v, "ended", () => {
        if (this.brokeOff()) this.play("live", this.position(), false);
      });
      this.listen(v, "loadedmetadata", () => {
        if (this.source !== "hls" || this.hlsStart <= 0) return;
        v.currentTime = this.hlsStart;
        this.hlsStart = 0;
      });
      this.listen(v, "pointerup", (e) => this.onTap(e));
    }
    const si = this.seekInput;
    if (si) {
      this.listen(si, "input", () => {
        this.dragging = true;
        const posEl = this.bar?.querySelector("[data-player-pos]");
        if (posEl) posEl.textContent = clock(Number(si.value));
      });
      this.listen(si, "change", () => {
        this.dragging = false;
        this.play("live", Number(si.value), false);
      });
    }
    // a page kept in the back/forward cache must not keep its transcode running
    this.listen(window, "pagehide", () => this.stopStream());

    this.listen(document, "click", (e) => {
      const t = e.target as Element;

      const m = t.closest<HTMLElement>("[data-player-mode]");
      if (m) {
        if (m.dataset.playerMode) this.setMode(m.dataset.playerMode);
        return;
      }

      if (t.closest("[data-player-force]")) {
        this.play("file", this.position(), false);
        return;
      }

      if (t.closest("[data-player-transcode]")) {
        this.fellBack = true;
        this.play(this.transcodeSource(), this.position(), false);
        return;
      }

      const tab = t.closest<HTMLAnchorElement>("a[data-tab]");
      if (tab && !(e instanceof MouseEvent && (e.ctrlKey || e.metaKey || e.shiftKey || e.button !== 0))) {
        e.preventDefault();
        this.showTab(tab.dataset.tab ?? "desc");
        if (!tab.closest(".tabs")) document.getElementById("tabs")?.scrollIntoView({ block: "start" });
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
    for (const a of document.querySelectorAll<HTMLElement>(".tabs a[data-tab]")) a.setAttribute("aria-selected", String(a.dataset.tab === key));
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
        if (!v) return;
        e.preventDefault();
        this.step(e.key === "ArrowLeft" ? -SEEK_STEP : SEEK_STEP);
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

import { $$, isPhone } from "../core/dom";
import { fold } from "../core/fold";
import { getJSON } from "../core/http";
import { prefs } from "../core/prefs";
import { INFO_HASH } from "../core/playback";
import { buildStrip, readSprite } from "../core/preview";
import { Controller } from "../core/registry";
import { toastError } from "../core/toast";

const VIEWS = ["grid", "grid-small", "grid-large", "detailed", "compact", "timeline"];
const SORTS = ["order-desc", "order-asc", "date-desc", "date-asc", "title", "duration", "uploader", "filename", "random"];
/** the playlist order only exists within one playlist, not on the global search page */
const ORDER_SORTS = ["order-desc", "order-asc"];
const WIDTHS = ["narrow", "normal", "wide", "full"];
const MODES = ["auto", "transcode", "file", "download", "vlc", "youtube"];
const DURATIONS: Record<string, string> = { s: "< 4 min", m: "4–20 min", l: "> 20 min" };
const STATUSES: Record<string, string> = { new: "Neu", gone: "Gelöscht", pending: "Ausstehend" };
/** modes in which a click on a video opens the target directly; ⓘ leads to the watch page */
const EXTERNAL = ["download", "vlc", "youtube"];
const INFO_ICON =
  '<svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="12" cy="5.8" r="1.8"/><path d="M9.5 9.6h3.8v8h1.9v2.1H9.5v-2.1h1.6v-5.9H9.5z"/></svg>';

interface State {
  view: string;
  sort: string;
  seed: string;
  width: string;
  mode: string;
}

interface Filter {
  q: string;
  /** a card matches when it has any of these statuses */
  status: string[];
  dur: string;
  from: string;
  to: string;
  up: string;
}

interface Props {
  key: string;
  defaults: State;
  total: number;
  /** global search page: the query runs on the server, the search field submits instead of filtering */
  global: boolean;
  /** the statuses cards of this page can have (filter toggles) */
  statuses: string[];
}

interface Item {
  el: HTMLElement;
  id: string;
  title: string;
  up: string;
  file: string;
  /** YYYYMMDD or "" */
  date: string;
  /** whole seconds, -1 when unknown */
  dur: number;
  /** position in the playlist order (data-o, computed by the server) */
  ord: number;
  /** "new", "gone" (removed or unavailable on YouTube), "pending" (listed on YouTube, no file) */
  status: string[];
  /** a placeholder for a YouTube entry without local file; its link opens YouTube */
  ph: boolean;
  hay: string;
}

type Chip = [key: string, label: string, value: string];

const emptyFilter = (): Filter => ({ q: "", status: [], dur: "", from: "", to: "", up: "" });

const pick = (v: unknown, allowed: string[]): string | undefined => (typeof v === "string" && allowed.includes(v) ? v : undefined);

const year = (v: string): string => (/^\d{4}$/.test(v) ? v : "");

/** FNV-1a over seed + id; identical to library.RandomKey on the server. */
function fnv(s: string): number {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 0x01000193) >>> 0;
  }
  return h >>> 0;
}

function fmtInt(n: number): string {
  return String(n).replace(/\B(?=(\d{3})+(?!\d))/g, " ");
}

const newSeed = (): string => Math.random().toString(36).slice(2, 8);

/**
 * Sorts, filters and searches the server-rendered cards in place. Sort keys come from data-* on each card
 * (data-d date, data-du duration, data-f file, data-o playlist order, data-n new, data-g gone on YouTube, data-p pending,
 * data-yt placeholder of a YouTube entry); title, uploader and video ID are read from the card text.
 * Effective state: URL query > per-playlist preference (localStorage) > playlist default from the server.
 * Menu changes are stored as preference; filters and search live only in the URL.
 */
export class Library extends Controller {
  private p!: Props;
  private items: Item[] = [];
  private list: HTMLElement | null = null;
  private state!: State;
  private filter: Filter = emptyFilter();
  private sortedKey = "";
  private collator = new Intl.Collator("de", { numeric: true, sensitivity: "base" });
  private searchTimer = 0;
  private descLoading = false;
  private watchQuery = "";
  private infoButtons = false;
  private stripObserver: IntersectionObserver | null = null;

  connect(): void {
    this.p = this.props<Props>({ key: "", defaults: { view: "grid", sort: "date-desc", seed: "", width: "normal", mode: "auto" }, total: 0, global: false, statuses: ["new"] });
    this.list = this.el.querySelector<HTMLElement>("[data-lib-list]");
    this.index();

    const url = new URLSearchParams(location.search);
    this.state = this.readState(url);
    this.filter = this.readFilter(url);
    // the server already rendered the order of the URL (or default) sort
    const serverSort = pick(url.get("sort"), this.sorts()) ?? this.p.defaults.sort;
    this.sortedKey = serverSort === "random" ? `random:${url.get("seed") ?? ""}` : serverSort;

    this.fillUploaders();
    this.bind();
    this.syncControls();
    this.render();

    const q = this.searchInput();
    if (q && !this.p.global) q.value = this.filter.q;
    if (q?.value) this.toggleSearch(true, false);
  }

  disconnect(): void {
    window.clearTimeout(this.searchTimer);
    this.stripObserver?.disconnect();
  }

  // ---------- state ----------

  private prefKey(): string {
    return `lib.${this.p.key}`;
  }

  private sorts(): string[] {
    return this.p.global ? SORTS.filter((s) => !ORDER_SORTS.includes(s)) : SORTS;
  }

  private readState(url: URLSearchParams): State {
    const d = this.p.defaults;
    const stored = prefs.get<Partial<State>>(this.prefKey(), {}) ?? {};
    const sorts = this.sorts();
    const sort = pick(url.get("sort"), sorts) ?? pick(stored.sort, sorts) ?? d.sort;
    let seed = "";
    if (sort === "random") seed = url.get("seed") || (url.get("sort") ? "" : stored.seed) || newSeed();
    return {
      view: pick(url.get("view"), VIEWS) ?? pick(stored.view, VIEWS) ?? d.view,
      sort,
      seed,
      width: pick(url.get("width"), WIDTHS) ?? pick(stored.width, WIDTHS) ?? d.width,
      mode: pick(stored.mode, MODES) ?? d.mode,
    };
  }

  private readFilter(url: URLSearchParams): Filter {
    const f = emptyFilter();
    if (!this.p.global) f.q = url.get("q") ?? "";
    for (const raw of url.getAll("f")) {
      const i = raw.indexOf(":");
      const k = i < 0 ? raw : raw.slice(0, i);
      const v = i < 0 ? "" : raw.slice(i + 1);
      if (k in STATUSES && i < 0) {
        if (this.p.statuses.includes(k) && !f.status.includes(k)) f.status.push(k);
      } else if (k === "dur" && v in DURATIONS) f.dur = v;
      else if (k === "from") f.from = year(v);
      else if (k === "to") f.to = year(v);
      else if (k === "up") f.up = v;
    }
    return f;
  }

  private savePrefs(): void {
    const d = this.p.defaults;
    const s = this.state;
    const out: Partial<State> = {};
    if (s.view !== d.view) out.view = s.view;
    if (s.sort !== d.sort) out.sort = s.sort;
    if (s.sort === "random") out.seed = s.seed;
    if (s.width !== d.width) out.width = s.width;
    if (s.mode !== d.mode) out.mode = s.mode;
    if (Object.keys(out).length) prefs.set(this.prefKey(), out);
    else prefs.remove(this.prefKey());
  }

  private syncURL(): void {
    const d = this.p.defaults;
    const s = this.state;
    const f = this.filter;
    const cur = new URLSearchParams(location.search);
    const q = new URLSearchParams();
    if (this.p.global) {
      const gq = cur.get("q");
      if (gq) q.set("q", gq);
    } else if (f.q) q.set("q", f.q);
    if (s.view !== d.view) q.set("view", s.view);
    if (s.sort !== d.sort || s.sort === "random") q.set("sort", s.sort);
    if (s.sort === "random") q.set("seed", s.seed);
    if (s.width !== d.width) q.set("width", s.width);
    for (const st of Object.keys(STATUSES)) if (f.status.includes(st)) q.append("f", st);
    if (f.dur) q.append("f", `dur:${f.dur}`);
    if (f.from) q.append("f", `from:${f.from}`);
    if (f.to) q.append("f", `to:${f.to}`);
    if (f.up) q.append("f", `up:${f.up}`);
    const qs = q.toString();
    const next = location.pathname + (qs ? `?${qs}` : "") + location.hash;
    if (next !== location.pathname + location.search + location.hash) history.replaceState(history.state, "", next);
  }

  // ---------- cards ----------

  private index(): void {
    this.items = $$<HTMLElement>(".vc", this.el).map((el) => {
      const ttl = el.querySelector<HTMLAnchorElement>(".ttl");
      const yt = el.dataset.yt;
      const status: string[] = [];
      if (el.hasAttribute("data-n")) status.push("new");
      if (el.hasAttribute("data-g")) status.push("gone");
      if (el.hasAttribute("data-p")) status.push("pending");
      const title = ttl?.textContent ?? "";
      const up = el.querySelector(".up")?.textContent ?? "";
      const vid = el.querySelector(".id")?.textContent ?? "";
      const file = el.dataset.f ?? "";
      const du = el.dataset.du;
      const o = el.dataset.o;
      return {
        el,
        // identical to the ID the server gives placeholders (random order)
        id: yt ? `yt:${yt}` : (ttl?.getAttribute("href") ?? "").replace(/^\/watch\//, "").replace(/\?.*$/, ""),
        title,
        up,
        file,
        date: el.dataset.d ?? "",
        dur: du ? Number(du) : -1,
        ord: o ? Number(o) : 0,
        status,
        ph: !!yt,
        hay: fold(`${title} ${up} ${file} ${vid}`),
      };
    });
  }

  private compare(): (a: Item, b: Item) => number {
    const c = this.collator;
    const byTitle = (a: Item, b: Item) => c.compare(a.title, b.title) || (a.file < b.file ? -1 : a.file > b.file ? 1 : 0);
    const byDate = (a: Item, b: Item, desc: boolean) => {
      if (a.date === b.date) return byTitle(a, b);
      if (!a.date) return 1;
      if (!b.date) return -1;
      return (a.date < b.date ? -1 : 1) * (desc ? -1 : 1);
    };
    switch (this.state.sort) {
      case "order-asc":
        return (a, b) => a.ord - b.ord;
      case "order-desc":
        return (a, b) => b.ord - a.ord;
      case "date-asc":
        return (a, b) => byDate(a, b, false);
      case "title":
        return byTitle;
      case "duration":
        return (a, b) => {
          if (a.dur === b.dur) return byTitle(a, b);
          if (a.dur < 0) return 1;
          if (b.dur < 0) return -1;
          return b.dur - a.dur;
        };
      case "uploader":
        return (a, b) => {
          if (a.up !== b.up) {
            if (!a.up) return 1;
            if (!b.up) return -1;
            const r = c.compare(a.up, b.up);
            if (r) return r;
          }
          return byDate(a, b, true);
        };
      case "filename":
        return (a, b) => c.compare(a.file, b.file) || (a.file < b.file ? -1 : a.file > b.file ? 1 : 0);
      case "random": {
        const seed = this.state.seed;
        const keys = new Map(this.items.map((it) => [it, fnv(seed + it.id)]));
        return (a, b) => keys.get(a)! - keys.get(b)! || (a.id < b.id ? -1 : 1);
      }
      default:
        return (a, b) => byDate(a, b, true);
    }
  }

  private applySort(): void {
    const key = this.state.sort === "random" ? `random:${this.state.seed}` : this.state.sort;
    if (key === this.sortedKey || !this.list) return;
    this.sortedKey = key;
    const sorted = [...this.items].sort(this.compare());
    const frag = document.createDocumentFragment();
    for (const it of sorted) frag.append(it.el);
    this.list.append(frag);
  }

  private matches(it: Item, terms: string[]): boolean {
    const f = this.filter;
    if (f.status.length && !f.status.some((st) => it.status.includes(st))) return false;
    if (f.dur) {
      if (it.dur < 0) return false;
      if (f.dur === "s" && it.dur >= 240) return false;
      if (f.dur === "m" && (it.dur < 240 || it.dur > 1200)) return false;
      if (f.dur === "l" && it.dur <= 1200) return false;
    }
    if (f.from || f.to) {
      const y = it.date.slice(0, 4);
      if (!y || (f.from && y < f.from) || (f.to && y > f.to)) return false;
    }
    if (f.up && it.up !== f.up) return false;
    return terms.every((t) => it.hay.includes(t));
  }

  private applyFilter(): number {
    const terms = this.p.global ? [] : fold(this.filter.q).split(/\s+/).filter(Boolean);
    let shown = 0;
    for (const it of this.items) {
      const ok = this.matches(it, terms);
      if (it.el.hidden === ok) it.el.hidden = !ok;
      if (ok) shown++;
    }
    return shown;
  }

  // ---------- rendering ----------

  private render(): void {
    const s = this.state;
    this.el.dataset.view = s.view;
    this.el.dataset.width = s.width;
    this.el.dataset.mode = s.mode;

    for (const it of $$<HTMLElement>("[data-lib-set]")) {
      const key = it.dataset.libSet as keyof State;
      if (it.dataset.value === "") continue;
      it.setAttribute("aria-checked", String(s[key] === it.dataset.value));
    }
    for (const ic of $$<HTMLElement>("[data-view-icon]")) ic.hidden = ic.dataset.viewIcon !== s.view;
    const modeDD = document.querySelector<HTMLElement>(".lib-mode");
    modeDD?.querySelector(":scope > summary")?.classList.toggle("active", s.mode !== this.p.defaults.mode);
    const modeReset = document.querySelector<HTMLElement>("[data-lib-mode-reset]");
    if (modeReset) modeReset.hidden = s.mode === this.p.defaults.mode;

    if (s.view === "detailed") void this.loadDescriptions();
    this.syncStrips(s.view === "timeline");
    if (EXTERNAL.includes(s.mode)) this.addInfoButtons();
    this.applySort();
    this.updateWatchLinks();
    const shown = this.applyFilter();
    this.renderChips();

    const count = document.querySelector<HTMLElement>("[data-lib-count]");
    if (count) {
      const total = this.items.length;
      const unit = total === 1 ? "Video" : "Videos";
      count.textContent = shown === total ? `${fmtInt(total)} ${unit}` : `${fmtInt(shown)} von ${fmtInt(total)} ${unit}`;
    }
    const empty = this.el.querySelector<HTMLElement>("[data-lib-empty]");
    if (empty && this.items.length) empty.hidden = shown > 0;
    const global = this.el.querySelector<HTMLAnchorElement>("[data-lib-global]");
    if (global) global.href = this.globalURL();
    if (this.list) this.list.hidden = shown === 0;
  }

  /** Watch links carry a non-default sort, so "Weiter in …" continues in the order shown here. */
  private updateWatchLinks(): void {
    const s = this.state;
    let q = "";
    if (s.sort !== this.p.defaults.sort || s.sort === "random") {
      const u = new URLSearchParams({ sort: s.sort });
      if (s.sort === "random") u.set("seed", s.seed);
      q = `?${u.toString()}`;
    }
    if (q === this.watchQuery) return;
    this.watchQuery = q;
    for (const it of this.items) {
      if (it.ph) continue;
      const href = `/watch/${it.id}${q}`;
      it.el.querySelector("a.ttl")?.setAttribute("href", href);
      it.el.querySelector("a.info-btn")?.setAttribute("href", href + INFO_HASH);
    }
  }

  /** ⓘ buttons exist only once an external mode was chosen; CSS shows them only in those modes. */
  private addInfoButtons(): void {
    if (this.infoButtons) return;
    this.infoButtons = true;
    for (const it of this.items) {
      if (it.ph) continue;
      const a = document.createElement("a");
      a.className = "info-btn";
      a.href = `/watch/${it.id}${this.watchQuery}${INFO_HASH}`;
      a.title = "Details";
      a.setAttribute("aria-label", "Details");
      a.innerHTML = INFO_ICON;
      it.el.querySelector(".th")?.append(a);
    }
  }

  /** Opens a video in an external mode through /go, which redirects to the freshly signed target. */
  private openExternal(id: string, mode: string): void {
    const url = `/go/${encodeURIComponent(id)}/${mode}`;
    if (mode === "youtube") window.open(url, "_blank", "noopener");
    else location.href = url;
  }

  /**
   * Timeline strips (up to 32 frame links per video) are built from the card's sprite data once a card comes near
   * the viewport; rendering them for a whole playlist on the server would multiply the page size.
   */
  private syncStrips(on: boolean): void {
    if (!on) {
      this.stripObserver?.disconnect();
      this.stripObserver = null;
      return;
    }
    if (this.stripObserver || typeof IntersectionObserver === "undefined") return;
    const obs = new IntersectionObserver(
      (entries) => {
        for (const en of entries) {
          if (!en.isIntersecting) continue;
          const card = en.target as HTMLElement;
          obs.unobserve(card);
          const sprite = readSprite(card);
          const it = this.items.find((x) => x.el === card);
          if (sprite && it && !card.querySelector(".strip")) card.append(buildStrip(sprite, `/watch/${encodeURIComponent(it.id)}`));
        }
      },
      { rootMargin: "800px 0px" },
    );
    this.stripObserver = obs;
    for (const it of this.items) if (it.el.dataset.pv && !it.el.querySelector(".strip")) obs.observe(it.el);
  }

  /** The server renders description snippets only when it renders the detailed view itself. */
  private async loadDescriptions(): Promise<void> {
    if (this.descLoading || this.p.global || this.el.hasAttribute("data-desc")) return;
    this.descLoading = true;
    try {
      const map = await getJSON<Record<string, string>>(`/api/playlists/${encodeURIComponent(this.p.key)}/descriptions`);
      for (const it of this.items) {
        const text = map[it.id];
        if (!text || it.el.querySelector(".desc")) continue;
        const d = document.createElement("div");
        d.className = "desc";
        d.textContent = text;
        it.el.append(d);
      }
      this.el.setAttribute("data-desc", "");
    } catch (err) {
      toastError(err, "Beschreibungen");
    } finally {
      this.descLoading = false;
    }
  }

  private globalURL(): string {
    return this.filter.q ? `/search?q=${encodeURIComponent(this.filter.q)}` : "/search";
  }

  private chips(): Chip[] {
    const f = this.filter;
    const out: Chip[] = [];
    if (f.q && !this.p.global) out.push(["q", "Suche", `„${f.q}“`]);
    for (const st of f.status) out.push([`st:${st}`, "Status", STATUSES[st]]);
    if (f.dur) out.push(["dur", "Dauer", DURATIONS[f.dur]]);
    if (f.from || f.to) out.push(["year", "Upload", `${f.from || "…"}–${f.to || "…"}`]);
    if (f.up) out.push(["up", "Uploader", f.up]);
    return out;
  }

  private renderChips(): void {
    const box = this.el.querySelector<HTMLElement>("[data-lib-chips]");
    const chips = this.chips();
    const badge = document.querySelector<HTMLElement>("[data-lib-badge]");
    const nFilters = chips.filter((c) => c[0] !== "q").length;
    if (badge) {
      badge.hidden = nFilters === 0;
      badge.textContent = String(nFilters);
      badge.closest(".icon-btn")?.classList.toggle("active", nFilters > 0);
    }
    if (!box) return;
    box.replaceChildren();
    box.hidden = chips.length === 0;
    for (const [key, label, value] of chips) {
      const chip = document.createElement("span");
      chip.className = "fchip";
      const l = document.createElement("span");
      l.textContent = `${label}:`;
      const x = document.createElement("button");
      x.type = "button";
      x.dataset.unf = key;
      x.setAttribute("aria-label", `${label} entfernen`);
      x.innerHTML = '<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" aria-hidden="true"><path d="M6 6l12 12M18 6 6 18"/></svg>';
      chip.append(l, ` ${value}`, x);
      box.append(chip);
    }
    if (chips.length > 1) {
      const all = document.createElement("button");
      all.type = "button";
      all.className = "clear-all";
      all.dataset.unf = "*";
      all.textContent = "Alle zurücksetzen";
      box.append(all);
    }
    if (this.filter.q && !this.p.global) {
      const a = document.createElement("a");
      a.className = "clear-all";
      a.href = this.globalURL();
      a.textContent = "In allen Playlists suchen →";
      box.append(a);
    }
  }

  /** Writes the filter state into the popover fields (after chips were removed or the URL set them). */
  private syncControls(): void {
    const f = this.filter;
    for (const el of $$<HTMLElement>("[data-lib-f]")) {
      const k = el.dataset.libF;
      if (k === "status") el.setAttribute("aria-pressed", String(f.status.includes(el.dataset.value ?? "")));
      else if (el instanceof HTMLInputElement || el instanceof HTMLSelectElement) {
        const v = k === "dur" ? f.dur : k === "from" ? f.from : k === "to" ? f.to : k === "up" ? f.up : "";
        if (el.value !== v) el.value = v;
      }
    }
  }

  private fillUploaders(): void {
    const sel = document.querySelector<HTMLSelectElement>('select[data-lib-f="up"]');
    if (!sel) return;
    const counts = new Map<string, number>();
    for (const it of this.items) if (it.up) counts.set(it.up, (counts.get(it.up) ?? 0) + 1);
    if (this.filter.up && !counts.has(this.filter.up)) counts.set(this.filter.up, 0);
    const names = [...counts.keys()].sort((a, b) => this.collator.compare(a, b));
    const frag = document.createDocumentFragment();
    for (const n of names) frag.append(new Option(`${n} (${counts.get(n)})`, n));
    sel.append(frag);
  }

  // ---------- events ----------

  private searchInput(): HTMLInputElement | null {
    return document.getElementById("lib-q") as HTMLInputElement | null;
  }

  private toggleSearch(open: boolean, focus: boolean): void {
    const top = document.querySelector<HTMLElement>(".top");
    top?.classList.toggle("search-open", open);
    document.querySelector("[data-lib-search-toggle]")?.setAttribute("aria-expanded", String(open));
    if (open && focus) this.searchInput()?.focus();
  }

  private changed(prefs: boolean): void {
    if (prefs) this.savePrefs();
    this.render();
    this.syncURL();
  }

  private bind(): void {
    this.listen(document, "click", (e) => {
      const t = e.target as Element;

      const ttl = t.closest<HTMLAnchorElement>(".vc a.ttl");
      if (ttl && EXTERNAL.includes(this.state.mode) && !(e instanceof MouseEvent && (e.ctrlKey || e.metaKey || e.shiftKey || e.altKey || e.button !== 0))) {
        const it = this.items.find((x) => x.el === ttl.closest(".vc"));
        if (it && !it.ph) {
          e.preventDefault();
          this.openExternal(it.id, this.state.mode);
          return;
        }
      }

      const set = t.closest<HTMLElement>("[data-lib-set]");
      if (set) {
        if (e instanceof MouseEvent && (e.ctrlKey || e.metaKey || e.shiftKey || e.button === 1)) return;
        e.preventDefault();
        const key = set.dataset.libSet as keyof State;
        const value = set.dataset.value || this.p.defaults[key];
        if (key === "sort" && value === "random") this.state.seed = newSeed();
        this.state[key] = value;
        this.changed(true);
        return;
      }

      const unf = t.closest<HTMLElement>("[data-unf]");
      if (unf) {
        const k = unf.dataset.unf;
        const f = this.filter;
        if (k === "*") {
          this.filter = emptyFilter();
          if (this.p.global) this.filter.q = f.q;
        } else if (k === "q") f.q = "";
        else if (k?.startsWith("st:")) f.status = f.status.filter((st) => st !== k.slice(3));
        else if (k === "dur") f.dur = "";
        else if (k === "year") f.from = f.to = "";
        else if (k === "up") f.up = "";
        if (k === "q" || k === "*") {
          const q = this.searchInput();
          if (q && !this.p.global) q.value = "";
        }
        this.syncControls();
        this.changed(false);
        return;
      }

      if (t.closest("[data-lib-reset]")) {
        this.filter = { ...emptyFilter(), q: this.filter.q };
        this.syncControls();
        this.changed(false);
        return;
      }
      if (t.closest("[data-lib-close]")) {
        const dd = t.closest<HTMLDetailsElement>("details.dd");
        if (dd) dd.open = false;
        return;
      }

      const tog = t.closest<HTMLElement>('[data-lib-f="status"]');
      if (tog) {
        const st = tog.dataset.value ?? "";
        const f = this.filter;
        f.status = f.status.includes(st) ? f.status.filter((x) => x !== st) : [...f.status, st];
        this.syncControls();
        this.changed(false);
        return;
      }

      if (t.closest("[data-lib-search-toggle]")) {
        const open = !document.querySelector(".top")?.classList.contains("search-open");
        this.toggleSearch(open, true);
      }
    });

    const onField = (e: Event) => {
      const el = e.target as HTMLInputElement | HTMLSelectElement;
      const k = el.dataset?.libF;
      if (!k || k === "status") return;
      if (k === "dur") this.filter.dur = el.value in DURATIONS ? el.value : "";
      else if (k === "up") this.filter.up = el.value;
      else if (k === "from" || k === "to") {
        const v = el.value.trim();
        if (v !== "" && !/^\d{4}$/.test(v)) return;
        this.filter[k] = v;
      }
      this.changed(false);
    };
    this.listen(document, "input", onField);
    this.listen(document, "change", onField);

    const q = this.searchInput();
    if (q && !this.p.global) {
      this.listen(q, "input", () => {
        window.clearTimeout(this.searchTimer);
        this.searchTimer = window.setTimeout(() => {
          this.filter.q = q.value.trim();
          this.changed(false);
        }, 80);
      });
      // the form falls back to the global search without JS; here Enter only confirms the filter
      if (q.form) {
        this.listen(q.form, "submit", (e) => {
          e.preventDefault();
          if (isPhone()) q.blur();
        });
      }
      this.listen(q, "keydown", (e) => {
        if (e.key === "Escape" && q.value) {
          q.value = "";
          this.filter.q = "";
          this.changed(false);
        }
      });
    }

    this.listen(document, "keydown", (e) => {
      if (e.key !== "/" || e.ctrlKey || e.metaKey || e.altKey) return;
      const t = e.target as Element;
      if (t.closest("input, textarea, select, [contenteditable]")) return;
      e.preventDefault();
      this.toggleSearch(true, true);
    });

    // a thumbnail that fails to load falls back to the placeholder
    this.listen(
      this.el,
      "error",
      (e) => {
        const img = e.target;
        if (!(img instanceof HTMLImageElement)) return;
        img.parentElement?.classList.add("nothumb");
        img.remove();
      },
      { capture: true },
    );
  }
}

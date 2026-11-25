/** Preview sprite of a library card: data-pv = sprite URL, data-pvm = "frames cols step". */
export interface Sprite {
  url: string;
  frames: number;
  cols: number;
  rows: number;
  step: number;
}

export function readSprite(card: HTMLElement): Sprite | null {
  const url = card.dataset.pv;
  const [frames, cols, step] = (card.dataset.pvm ?? "").split(" ").map(Number);
  if (!url || !(frames > 0) || !(cols > 0) || !(step >= 0)) return null;
  return { url, frames, cols, rows: Math.ceil(frames / cols), step };
}

const pct = (i: number, n: number): string => (n <= 1 ? "0%" : `${((i * 100) / (n - 1)).toFixed(4)}%`);

/** background-position of frame i; identical to views.Frames on the server. */
export function framePosition(s: Sprite, i: number): string {
  return `${pct(i % s.cols, s.cols)} ${pct(Math.floor(i / s.cols), s.rows)}`;
}

/** Applies the sprite to an element whose cells use background-size from --cols/--rows (see .strip, .tl, .pv). */
export function applySprite(el: HTMLElement, s: Sprite): void {
  el.style.setProperty("--sprite", `url("${s.url.replace(/["\\()]/g, encodeURIComponent)}")`);
  el.style.setProperty("--cols", String(s.cols));
  el.style.setProperty("--rows", String(s.rows));
}

export function fmtTime(sec: number): string {
  const s = Math.floor(sec);
  const h = Math.floor(s / 3600);
  const m = Math.floor(s / 60) % 60;
  const ss = String(s % 60).padStart(2, "0");
  return h > 0 ? `${h}:${String(m).padStart(2, "0")}:${ss}` : `${m}:${ss}`;
}

/** Frame strip of the timeline view; every frame links to the watch page at its position. */
export function buildStrip(s: Sprite, watchURL: string): HTMLElement {
  const strip = document.createElement("div");
  strip.className = "strip";
  applySprite(strip, s);
  for (let i = 0; i < s.frames; i++) {
    const sec = Math.floor(Math.round(i * s.step * 1000) / 1000);
    const a = document.createElement("a");
    a.className = "f";
    a.href = `${watchURL}?t=${sec}`;
    a.style.backgroundPosition = framePosition(s, i);
    const label = document.createElement("span");
    label.textContent = fmtTime(sec);
    a.append(label);
    strip.append(a);
  }
  return strip;
}

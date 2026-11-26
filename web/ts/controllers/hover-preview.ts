import { Controller } from "../core/registry";
import { applySprite, framePosition, readSprite } from "../core/preview";

const FRAME_MS = 400;
/** extra ticks on the last frame before the loop starts again */
const END_PAUSE = 2;

interface Active {
  card: HTMLElement;
  layer: HTMLElement;
  timer: number;
}

/**
 * Library hover preview: while the mouse rests on a card, the frames of the preview sprite play one by one
 * (one image request per video). On touch screens a tap on the thumbnail starts the preview and a second tap on it
 * (or a tap on the title) opens the video.
 */
export class HoverPreview extends Controller {
  private cur: Active | null = null;
  private lastPointer = "";
  private scrollCheck = 0;

  connect(): void {
    this.listen(document, "pointerdown", (e) => {
      this.lastPointer = e.pointerType;
      const cur = this.cur;
      if (cur && e.pointerType !== "mouse" && !cur.card.contains(e.target as Node)) this.stop();
    });
    // runs before the library's click handler on document, which would open external modes
    this.listen(this.el, "click", (e) => this.onTap(e));
    this.listen(window, "scroll", () => this.onScroll(), { passive: true });
    this.listen(this.el, "pointerover", (e) => {
      if (e.pointerType !== "mouse") return;
      // the stretched title link covers the whole card, so the card (not the thumbnail) is the hover target
      const card = (e.target as Element).closest<HTMLElement>(".vc");
      if (!card || this.cur?.card === card) return;
      this.stop();
      const th = card.querySelector<HTMLElement>(".th");
      if (th) this.start(card, th);
    });
    this.listen(this.el, "pointerout", (e) => {
      // touch pointers fire pointerout (relatedTarget null) after every pointerup, before the click
      if (e.pointerType !== "mouse") return;
      const cur = this.cur;
      if (!cur) return;
      const to = e.relatedTarget as Node | null;
      if (to && cur.card.contains(to)) return;
      this.stop();
    });
    this.listen(window, "blur", () => this.stop());
  }

  disconnect(): void {
    window.cancelAnimationFrame(this.scrollCheck);
    this.stop();
  }

  /** a touch on the thumbnail of a card with a preview plays it instead of opening the video, unless it already plays */
  private onTap(e: MouseEvent): void {
    // detail 0: a click from the keyboard (Enter on the title link) always opens
    if (e.detail === 0 || this.lastPointer === "mouse" || this.lastPointer === "" || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
    const ttl = (e.target as Element).closest<HTMLElement>(".vc a.ttl");
    const card = ttl?.closest<HTMLElement>(".vc");
    const th = card?.querySelector<HTMLElement>(".th");
    if (!card || !th || this.cur?.card === card || !readSprite(card)) return;
    const r = th.getBoundingClientRect();
    if (r.width === 0 || e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) return;
    e.preventDefault();
    e.stopPropagation();
    this.stop();
    this.start(card, th, true);
  }

  private onScroll(): void {
    if (!this.cur || this.scrollCheck) return;
    this.scrollCheck = window.requestAnimationFrame(() => {
      this.scrollCheck = 0;
      const cur = this.cur;
      if (!cur) return;
      const r = cur.card.getBoundingClientRect();
      if (r.bottom < 0 || r.top > window.innerHeight) this.stop();
    });
  }

  private start(card: HTMLElement, th: HTMLElement, touch = false): void {
    const s = readSprite(card);
    if (!s || th.offsetWidth === 0) return;
    const layer = document.createElement("div");
    layer.className = "pv";
    layer.setAttribute("aria-hidden", "true");
    layer.innerHTML = touch ? '<span class="tap">Tippen öffnet</span><span class="scrub"><i></i></span>' : '<span class="scrub"><i></i></span>';
    applySprite(layer, s);
    th.append(layer);
    const bar = layer.querySelector<HTMLElement>(".scrub i");
    const cur: Active = { card, layer, timer: 0 };
    this.cur = cur;

    let i = 0;
    const show = () => {
      if (i < s.frames) {
        layer.style.backgroundPosition = framePosition(s, i);
        if (bar) bar.style.width = `${((i + 1) * 100) / s.frames}%`;
      }
      i = (i + 1) % (s.frames + END_PAUSE);
    };
    const img = new Image();
    img.onload = () => {
      if (this.cur !== cur) return;
      layer.classList.add("on");
      show();
      cur.timer = window.setInterval(show, FRAME_MS);
    };
    img.src = s.url;
  }

  private stop(): void {
    const cur = this.cur;
    if (!cur) return;
    this.cur = null;
    window.clearInterval(cur.timer);
    cur.layer.remove();
  }
}

/** what the <video> plays: the file, the cached transcode, an HLS transcode or a live fMP4 transcode from an offset */
export type Source = "file" | "cached" | "hls" | "live";

export const HLS_TYPE = "application/vnd.apple.mpegurl";

export interface Caps {
  /** canPlayType answered anything but "" */
  canPlay(type: string): boolean;
  /** iPhone or iPad (also iPadOS posing as a Mac) */
  appleMobile: boolean;
}

export interface Sources {
  /** MIME types with codecs; the file is playable when any of them is */
  types: string[];
  /** the same for iPhone/iPad, empty for containers Safari on iOS does not play reliably */
  appleTypes: string[];
  cached: string;
  cachedType: string;
  hls: string;
  live: string;
}

/** iPadOS reports a Mac user agent; touch points tell it apart from a real Mac. */
export function isAppleMobile(ua: string, maxTouchPoints: number): boolean {
  return /\b(iPhone|iPad|iPod)\b/.test(ua) || (/\bMacintosh\b/.test(ua) && maxTouchPoints > 1);
}

/** Chromium on Android seeks ±10 s itself on a double tap left/right of its video controls; a second jump on top would double it. */
export function nativeDoubleTapSeek(ua: string): boolean {
  return /\bAndroid\b/.test(ua) && /\bChrome\//.test(ua);
}

export function fileplayable(c: Caps, s: Sources): boolean {
  return (c.appleMobile ? s.appleTypes : s.types).some((t) => c.canPlay(t));
}

/** cached transcode (seekable file) first, then HLS where the browser plays it natively, else the live stream */
export function transcodeSource(c: Caps, s: Sources): Source {
  const cachedOK = s.cached && (!s.cachedType || c.canPlay(s.cachedType)) && !(c.appleMobile && !s.cachedType.startsWith("video/mp4"));
  if (cachedOK) return "cached";
  if (s.hls && c.canPlay(HLS_TYPE)) return "hls";
  return "live";
}

/** mode "file" forces the file, "transcode" a transcode, anything else ("auto") the file when it is playable */
export function chooseSource(mode: string, c: Caps, s: Sources): Source {
  if (mode === "file") return "file";
  if (mode === "transcode") return transcodeSource(c, s);
  return fileplayable(c, s) ? "file" : transcodeSource(c, s);
}

/** watch links from the ⓘ button carry this hash; the player then loads without starting */
export const INFO_HASH = "#info";

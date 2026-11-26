// Run by web/playback_test.go (bundled with esbuild, executed with node).
import { type Caps, chooseSource, isAppleMobile, nativeDoubleTapSeek, type Sources } from "./playback";

const UA = {
  iphone: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1",
  ipadDesktop: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15",
  mac: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15",
  android: "Mozilla/5.0 (Linux; Android 15; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Mobile Safari/537.36",
  firefox: "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0",
};

/** browsers as canPlayType describes them */
const iosSafari = (t: string) => /^video\/(mp4|quicktime)/.test(t) && !/vp09|av01|opus/.test(t) || t.startsWith("video/webm") || t === "application/vnd.apple.mpegurl";
const chrome = (t: string) => !t.startsWith("video/quicktime") && !t.startsWith("video/x-msvideo");
const firefox = (t: string) => chrome(t) && t !== "application/vnd.apple.mpegurl";

const mkv: Sources = {
  types: ['video/x-matroska; codecs="vp09.00.10.08, opus"', 'video/webm; codecs="vp09.00.10.08, opus"'],
  appleTypes: [],
  cached: "",
  cachedType: "",
  hls: "/media/hls/VIDx/index.m3u8?s=1",
  live: "/media/live/VIDx",
};
const mp4: Sources = { ...mkv, types: ['video/mp4; codecs="avc1.640028, mp4a.40.2"'], appleTypes: ['video/mp4; codecs="avc1.640028, mp4a.40.2"'] };
const avi: Sources = { ...mkv, types: ["video/x-msvideo"], appleTypes: [] };

const caps = (ua: string, touch: number, canPlay: (t: string) => boolean): Caps => ({ canPlay, appleMobile: isAppleMobile(ua, touch) });
const iphone = caps(UA.iphone, 5, iosSafari);
const ipad = caps(UA.ipadDesktop, 5, iosSafari);
const mac = caps(UA.mac, 0, iosSafari);
const android = caps(UA.android, 5, chrome);
const ff = caps(UA.firefox, 0, firefox);

const cases: [string, string, Caps, Sources, string][] = [
  ["iPhone: WebM/Matroska is transcoded although Safari claims WebM", "auto", iphone, mkv, "hls"],
  ["iPad in desktop mode counts as iOS", "auto", ipad, mkv, "hls"],
  ["iPhone: H.264 MP4 plays as file", "auto", iphone, mp4, "file"],
  ["iPhone: AVI is transcoded", "auto", iphone, avi, "hls"],
  ["iPhone: a cached H.264 transcode wins over HLS", "auto", iphone, { ...mkv, cached: "/media/transcode/VIDx", cachedType: 'video/mp4; codecs="avc1.640028, mp4a.40.2"' }, "cached"],
  ["iPhone: a cached VP9/WebM transcode is skipped", "auto", iphone, { ...mkv, cached: "/media/transcode/VIDx", cachedType: 'video/webm; codecs="vp9, opus"' }, "hls"],
  ["iPhone: forced transcode of an MP4", "transcode", iphone, mp4, "hls"],
  ["iPhone: forced file", "file", iphone, mkv, "file"],
  ["Mac Safari trusts canPlayType for WebM", "auto", mac, mkv, "file"],
  ["Android Chrome plays VP9 directly", "auto", android, mkv, "file"],
  ["Android Chrome transcodes AVI via HLS", "auto", android, avi, "hls"],
  ["Firefox without HLS streams live", "auto", ff, avi, "live"],
  ["no duration, no HLS URL: live", "auto", iphone, { ...avi, hls: "" }, "live"],
];

let failed = 0;
for (const [name, mode, c, s, want] of cases) {
  const got = chooseSource(mode, c, s);
  if (got !== want) {
    failed++;
    console.error(`FAIL ${name}: ${got}, want ${want}`);
  }
}
if (isAppleMobile(UA.mac, 0) || isAppleMobile(UA.android, 5) || !isAppleMobile(UA.iphone, 0)) {
  failed++;
  console.error("FAIL isAppleMobile");
}
if (!nativeDoubleTapSeek(UA.android) || nativeDoubleTapSeek(UA.iphone) || nativeDoubleTapSeek(UA.firefox)) {
  failed++;
  console.error("FAIL nativeDoubleTapSeek");
}
if (failed > 0) throw new Error(`${failed} playback cases failed`);
console.log(`${cases.length} playback cases ok`);

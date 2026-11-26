package media

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"yotto/db"
	"yotto/models"
	"yotto/services/jobs"
)

func argIndex(args []string, a string) int {
	return slices.Index(args, a)
}

func argAfter(args []string, a string) string {
	if i := argIndex(args, a); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func TestTranscodeArgs(t *testing.T) {
	def := DefaultTranscodeSettings()
	h := def.Build()
	if h.Variant != ProfileH264 || h.Format != FormatMP4 || h.Ext() != ".mp4" || h.ContentType() != "video/mp4" || len(h.Sig) != 12 {
		t.Fatalf("default profile: %+v", h)
	}

	live := h.LiveArgs("/lib/a b.mkv", 95.5)
	if ss, in := argIndex(live, "-ss"), argIndex(live, "-i"); ss < 0 || in < 0 || ss > in || argAfter(live, "-ss") != "95.500" || argAfter(live, "-i") != "/lib/a b.mkv" {
		t.Fatalf("live: -ss must come before -i: %v", live)
	}
	if argAfter(live, "-c:v") != "libx264" || argAfter(live, "-preset") != "veryfast" || argAfter(live, "-crf") != "23" ||
		argAfter(live, "-c:a") != "aac" || argAfter(live, "-movflags") != "frag_keyframe+empty_moov+default_base_moof" || live[len(live)-1] != "pipe:1" {
		t.Fatalf("live h264: %v", live)
	}
	if vf := argAfter(live, "-vf"); !strings.Contains(vf, "min(ih,720)") || !strings.HasSuffix(vf, "format=yuv420p") {
		t.Fatalf("scale filter: %s", vf)
	}
	if argIndex(h.LiveArgs("x", 0), "-ss") >= 0 {
		t.Error("no -ss at offset 0")
	}

	cache := h.CacheArgs("in.mkv", "/cache/out.mp4")
	if argAfter(cache, "-movflags") != "+faststart" || cache[len(cache)-1] != "/cache/out.mp4" || argAfter(cache, "-progress") != "pipe:1" || argIndex(cache, "-ss") >= 0 {
		t.Fatalf("cache args: %v", cache)
	}

	orig := def
	orig.MaxHeight = 0
	if vf := argAfter(orig.Build().LiveArgs("x", 0), "-vf"); vf != "format=yuv420p" {
		t.Errorf("original resolution must not scale: %s", vf)
	}

	vp := def
	vp.Profile, vp.Preset = ProfileVP9, "medium"
	v := vp.Build()
	if v.Format != FormatWebM || v.ContentType() != "video/webm" {
		t.Fatalf("vp9 profile: %+v", v)
	}
	if a := v.CacheArgs("i", "o.webm"); argAfter(a, "-c:v") != "libvpx-vp9" || argAfter(a, "-crf") != "32" || argAfter(a, "-deadline") != "good" ||
		argAfter(a, "-cpu-used") != "3" || argAfter(a, "-c:a") != "libopus" || argAfter(a, "-f") != "webm" {
		t.Fatalf("vp9 cache: %v", a)
	}
	if a := v.LiveArgs("i", 0); argAfter(a, "-deadline") != "realtime" || argAfter(a, "-cpu-used") != "7" {
		t.Fatalf("vp9 live must be realtime: %v", a)
	}

	cu := def
	cu.Profile, cu.CustomArgs, cu.CustomFormat = ProfileCustom, `-c:v libx264 -vf "scale=-2:480, format=yuv420p" -c:a aac`, FormatMP4
	c := cu.Build()
	a := c.LiveArgs("i", 3)
	if argAfter(a, "-vf") != "scale=-2:480, format=yuv420p" || argAfter(a, "-c:v") != "libx264" || argAfter(a, "-f") != "mp4" || argIndex(a, "-crf") >= 0 {
		t.Fatalf("custom: %v", a)
	}

	// every setting that changes the output changes the signature; the live limit does not
	sigs := map[string]string{"default": h.Sig}
	for name, mod := range map[string]func(*TranscodeSettings){
		"crf":    func(s *TranscodeSettings) { s.CRF = 20 },
		"preset": func(s *TranscodeSettings) { s.Preset = "fast" },
		"height": func(s *TranscodeSettings) { s.MaxHeight = 480 },
		"vp9":    func(s *TranscodeSettings) { s.Profile = ProfileVP9 },
	} {
		s := def
		mod(&s)
		sig := s.Build().Sig
		for other, o := range sigs {
			if o == sig {
				t.Errorf("signature of %s equals %s", name, other)
			}
		}
		sigs[name] = sig
	}
	same := def
	same.LiveLimit, same.CacheLimitGB = 9, 1
	if same.Build().Sig != h.Sig {
		t.Error("limits must not change the signature")
	}
}

func TestSplitArgs(t *testing.T) {
	cases := map[string][]string{
		``:                      nil,
		`  -a  b `:              {"-a", "b"},
		`-vf "a, b" 'c d' e\ f`: {"-vf", "a, b", "c d", "e f"},
		`"" x`:                  {"", "x"},
		`"say \"hi\""`:          {`say "hi"`},
	}
	for in, want := range cases {
		got, err := SplitArgs(in)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("SplitArgs(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{`"open`, `'open`, `trailing\`} {
		if _, err := SplitArgs(bad); err == nil {
			t.Errorf("SplitArgs(%q) must fail", bad)
		}
	}
	for _, ok := range []string{`-c:v libx264 -crf 20`, `-map_metadata -1 -an -c:v libx264`, `-vf "scale=-2:480" -shortest`} {
		if err := validateCustomArgs(ok); err != nil {
			t.Errorf("validateCustomArgs(%q): %v", ok, err)
		}
	}
	// -i and friends are yotto's; a positional argument would be another output, written to ffmpeg's working dir
	for _, bad := range []string{`-c:v libx264 -i other.mkv`, `-c:v libx264 out.mp4`, `out.mp4 -c:v libx264`, `-an out.mp4`, `-c:v libx264 -crf`, `-c:v libx264 -`} {
		if validateCustomArgs(bad) == nil {
			t.Errorf("validateCustomArgs(%q) must fail", bad)
		}
	}
}

func TestPlanEviction(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	items := []cacheItem{
		{VideoID: "VIDa", Size: 40, Recency: day(5)},
		{VideoID: "VIDb", Size: 30, Recency: day(1)},
		{VideoID: "VIDc", Size: 20, Recency: day(9)},
		{VideoID: "VIDd", Size: 10, Recency: day(3)},
	}
	ids := func(v []cacheItem) string {
		var s []string
		for _, it := range v {
			s = append(s, string(it.VideoID))
		}
		return strings.Join(s, ",")
	}

	if v, ok := planEviction(items, 0, 100, time.Time{}, ""); !ok || len(v) != 0 {
		t.Fatalf("within the limit: %v %v", v, ok)
	}
	// least recently used first: b (day 1), then d (day 3)
	if v, ok := planEviction(items, 0, 65, time.Time{}, ""); !ok || ids(v) != "VIDb,VIDd" {
		t.Fatalf("over the limit: %s %v", ids(v), ok)
	}
	// a new download (day 4) may only push out what was used before it
	if v, ok := planEviction(items, 35, 100, day(4), ""); !ok || ids(v) != "VIDb,VIDd" {
		t.Fatalf("admission of day 4: %s %v", ids(v), ok)
	}
	if _, ok := planEviction(items, 50, 100, day(4), ""); ok {
		t.Fatal("day 4 must not evict a and c, used later")
	}
	if _, ok := planEviction(items, 1, 100, day(1), ""); ok {
		t.Fatal("an older video must not evict anything")
	}
	// the video's own file is never a victim and does not count: its new transcode replaces it
	if v, ok := planEviction(items, 35, 100, day(4), "VIDb"); !ok || ids(v) != "VIDd" {
		t.Fatalf("own file: %s %v", ids(v), ok)
	}
	if v, ok := planEviction(items, 30, 100, time.Time{}, "VIDb"); !ok || len(v) != 0 {
		t.Fatalf("replacing the own file fits without eviction: %s %v", ids(v), ok)
	}
}

func TestUsableTranscode(t *testing.T) {
	mt := time.UnixMilli(1_700_000_000_000)
	p := DefaultTranscodeSettings().Build()
	meta := func(sig string) *string { return new(`{"format":"mp4","sig":"` + sig + `"}`) }
	cur := models.CacheEntry{Kind: models.CacheKindTranscode, Variant: p.Variant, Path: new("transcode/ab/x.mp4"), Meta: meta(p.Sig), SourceSize: 10, SourceMTime: mt}
	legacy := models.CacheEntry{Kind: models.CacheKindTranscode, Variant: models.TranscodeVariantLegacy, Path: new("transcode/ab/x-legacy.webm"), SourceSize: 10, SourceMTime: mt}

	if e := UsableTranscode(10, mt, []models.CacheEntry{legacy, cur}, p); e == nil || e.Variant != p.Variant {
		t.Fatal("the current profile wins")
	}
	if UsableTranscode(11, mt, []models.CacheEntry{cur}, p) != nil || UsableTranscode(10, mt.Add(time.Second), []models.CacheEntry{cur}, p) != nil {
		t.Fatal("a changed file invalidates the transcode")
	}
	old := cur
	old.Meta = meta("000000000000")
	if UsableTranscode(10, mt, []models.CacheEntry{old}, p) != nil {
		t.Fatal("other settings invalidate the transcode")
	}
	if e := UsableTranscode(10, mt, []models.CacheEntry{old, legacy}, p); e == nil || e.Variant != models.TranscodeVariantLegacy {
		t.Fatal("a legacy transcode of the same file stays usable")
	}
	failed := cur
	failed.Path, failed.Error = nil, new("boom")
	if UsableTranscode(10, mt, []models.CacheEntry{failed}, p) != nil || !transcodeFailed(Source{Size: 10, MTime: mt}, []models.CacheEntry{failed}, p) {
		t.Fatal("failure entry")
	}

	if !WebCompatible("a.mp4", &models.VideoProbe{VCodec: new("h264"), ACodec: new("aac")}) ||
		WebCompatible("a.mkv", &models.VideoProbe{VCodec: new("h264"), ACodec: new("aac")}) ||
		WebCompatible("a.mp4", &models.VideoProbe{VCodec: new("hevc"), ACodec: new("aac")}) ||
		WebCompatible("a.mp4", &models.VideoProbe{VCodec: new("h264"), ACodec: new("opus")}) {
		t.Fatal("WebCompatible")
	}
}

func setSetting(t *testing.T, d *db.Database, k models.SettingKey, v string) {
	t.Helper()
	if err := d.SetSetting(context.Background(), k, v); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) runTranscodes(retry bool) models.Job {
	f.t.Helper()
	j, err := f.media.EnqueueTranscodes(f.ctx, f.pl.ID, retry, jobs.Options{})
	if err != nil {
		f.t.Fatal(err)
	}
	return f.wait(j.ID)
}

func TestTranscodeJob(t *testing.T) {
	requireFFmpeg(t)
	f := newFixture(t)
	setSetting(t, f.db, models.SettingTranscodeMaxHeight, "240")
	setSetting(t, f.db, models.SettingTranscodePreset, "ultrafast")

	// a.mkv needs a transcode, b.mp4 (H.264/AAC) plays directly, c.mkv is broken
	f.ffmpeg("-f", "lavfi", "-i", "testsrc=duration=4:size=640x360:rate=10", "-f", "lavfi", "-i", "sine=duration=4",
		"-c:v", "mpeg4", "-c:a", "mp2", "-shortest", "a.mkv")
	f.ffmpeg("-f", "lavfi", "-i", "testsrc=duration=2:size=320x240:rate=10", "-f", "lavfi", "-i", "sine=duration=2",
		"-c:v", "libx264", "-c:a", "aac", "-shortest", "b.mp4")
	if err := os.WriteFile(filepath.Join(f.root, "c.mkv"), []byte("not a video"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.scan()
	libFiles := listDir(t, f.root)

	j := f.runTranscodes(false)
	if j.State != models.JobStateOK || j.Result == nil || *j.Result == "" || !strings.HasPrefix(*j.Result, "1 Transcode (") {
		t.Fatalf("job %s %v %v", j.State, j.Result, j.Error)
	}
	if got := listDir(t, f.root); !slices.Equal(got, libFiles) {
		t.Fatalf("library folder changed: %v", got)
	}

	a := f.video("a.mkv")
	e := f.entry(a, models.CacheKindTranscode, ProfileH264)
	if e.Path == nil || *e.Path != "transcode/"+string(a.ID)[3:5]+"/"+string(a.ID)+"-h264.mp4" || e.Size == 0 {
		t.Fatalf("transcode entry: %+v", e)
	}
	p, err := ffprobeFile(f, filepath.Join(f.cache, *e.Path))
	if err != nil || p.VCodec == nil || *p.VCodec != "h264" || p.ACodec == nil || *p.ACodec != "aac" || *p.Height != 240 || *p.Width != 426 {
		t.Fatalf("transcoded file: %+v %v", p, err)
	}
	if got, _ := f.db.GetCacheEntry(f.ctx, f.video("b.mp4").ID, models.CacheKindTranscode, ProfileH264); got != nil {
		t.Fatal("a web-compatible file must not be transcoded")
	}
	if got, _ := f.db.GetCacheEntry(f.ctx, f.video("c.mkv").ID, models.CacheKindTranscode, ProfileH264); got != nil {
		t.Fatal("a file without probe is not transcoded")
	}
	evs, err := f.db.ListRecentEvents(f.ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	if n := countEvents(evs, models.EventTranscodeCached); n != 1 {
		t.Fatalf("%d transcode events", n)
	}

	if j = f.runTranscodes(false); *j.Result != "nichts zu tun" {
		t.Fatalf("second run: %v", j.Result)
	}

	// changed settings make the file outdated: the next run replaces it
	setSetting(t, f.db, models.SettingTranscodeCRF, "30")
	if got, _ := f.media.CachedTranscode(f.ctx, a.ID, a.Size, a.MTime); got != nil {
		t.Fatal("a transcode with other settings must not be used")
	}
	if j = f.runTranscodes(false); !strings.HasPrefix(*j.Result, "1 Transcode (") {
		t.Fatalf("run after setting change: %v", j.Result)
	}
	if got, _ := f.media.CachedTranscode(f.ctx, a.ID, a.Size, a.MTime); got == nil {
		t.Fatal("regenerated transcode must be usable")
	}

	// a changed file invalidates; switching the profile deletes the outdated file on cleanup
	later := a.MTime.Add(time.Hour)
	if err := os.Chtimes(filepath.Join(f.root, "a.mkv"), later, later); err != nil {
		t.Fatal(err)
	}
	f.scan()
	a2 := f.video("a.mkv")
	if got, _ := f.media.CachedTranscode(f.ctx, a2.ID, a2.Size, a2.MTime); got != nil {
		t.Fatal("transcode of the old file must not be used")
	}
	res, err := f.media.CleanupTranscodes(f.ctx, nil, nil)
	if err != nil || res.Stale != 1 {
		t.Fatalf("cleanup: %+v %v", res, err)
	}
	if files := listDir(t, filepath.Join(f.cache, "transcode")); len(files) != 0 {
		t.Fatalf("stale file left: %v", files)
	}

	// a full cache: a file played after a.mkv was downloaded is not evicted for it, the run stops without work
	setSetting(t, f.db, models.SettingTranscodeCacheLimit, "1")
	bv := f.video("b.mp4")
	big := models.CacheEntry{VideoID: bv.ID, Kind: models.CacheKindTranscode, Variant: models.TranscodeVariantLegacy,
		Path: new("transcode/xx/big.webm"), Size: 1 << 30, SourceSize: bv.Size, SourceMTime: bv.MTime, CreatedAt: time.Now()}
	if err := f.db.UpsertCacheEntry(f.ctx, big); err != nil {
		t.Fatal(err)
	}
	if err := f.db.TouchCacheEntry(f.ctx, big.VideoID, big.Kind, big.Variant, later.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if j = f.runTranscodes(false); j.State != models.JobStateOK || *j.Result != "1 übersprungen (Cache voll)" {
		t.Fatalf("full cache: %s %v", j.State, j.Result)
	}
	if got, _ := f.db.GetCacheEntry(f.ctx, a2.ID, models.CacheKindTranscode, ProfileH264); got != nil {
		t.Fatal("nothing may be transcoded into a full cache")
	}

	// played before a.mkv was downloaded: a.mkv takes its place
	if err := f.db.TouchCacheEntry(f.ctx, big.VideoID, big.Kind, big.Variant, bv.MTime); err != nil {
		t.Fatal(err)
	}
	if j = f.runTranscodes(false); !strings.HasPrefix(*j.Result, "1 Transcode (") {
		t.Fatalf("run with an evictable entry: %v", j.Result)
	}
	if got, _ := f.db.GetCacheEntry(f.ctx, big.VideoID, big.Kind, big.Variant); got != nil {
		t.Fatal("the least recently used transcode must be evicted")
	}
}

func countEvents(evs []models.Event, typ models.EventType) int {
	n := 0
	for _, e := range evs {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func ffprobeFile(f *fixture, file string) (models.VideoProbe, error) {
	res, err := f.media.run(f.ctx, nopLog{}, f.root, probeTimeout, "ffprobe", "-v", "error", "-print_format", "json", "-show_format", "-show_streams", file)
	if err != nil {
		return models.VideoProbe{}, err
	}
	return parseProbe([]byte(res.StdOut))
}

type nopLog struct{}

func (nopLog) Logf(string, ...any)         {}
func (nopLog) Warnf(string, ...any)        {}
func (nopLog) Errorf(string, ...any)       {}
func (nopLog) LogCommand(string, []string) {}
func (nopLog) LogOutput(string)            {}

// Package ytdlpfake is a stand-in for yt-dlp in tests and local trials: it reads a scenario file instead of
// contacting YouTube and imitates yt-dlp's console output, files, partial files and archive.
package ytdlpfake

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// EnvScenario names the environment variable holding the path of the scenario JSON.
const EnvScenario = "YOTTO_FAKE_YTDLP_SCENARIO"

// Version is what --version prints; the suffix shows in the overview if the fake is ever installed by mistake.
const Version = "2026.11.23-fake"

type Video struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	UploadDate string `json:"uploadDate"`
	// Unavailable: "Video unavailable" error, nothing written.
	Unavailable bool `json:"unavailable"`
	// Broken: the download fails half-way (HTTP 403), leaving partial files behind.
	Broken bool `json:"broken"`
	// Size of the media file in bytes (default 2048).
	Size int `json:"size"`
	// Duration in seconds and Channel as a playlist listing reports them.
	Duration float64 `json:"duration"`
	Channel  string  `json:"channel"`
}

type Scenario struct {
	Videos []Video `json:"videos"`
	// Fail ends the run before the first video: "cookies" (expired cookies, then the bot check), "bot", "network",
	// "ratelimit" or "playlist".
	Fail string `json:"fail"`
	// FailListing is like Fail, for playlist listings (--flat-playlist) only.
	FailListing string `json:"failListing"`
	// HangAt stops the download of this video at 50 % until the process is killed.
	HangAt string `json:"hangAt"`
	// HangFile is created once the fake hangs.
	HangFile string `json:"hangFile"`
	// StepDelayMS between progress lines.
	StepDelayMS int `json:"stepDelayMs"`
	// CallsFile gets one line per call with the playlist URL.
	CallsFile string `json:"callsFile"`
}

type opts struct {
	output     string
	archive    string
	moved      []string // template, file
	simulate   bool
	audio      string
	mergeTo    string
	infoJSON   bool
	descr      bool
	thumb      bool
	subs       bool
	url        string
	cookies    string
	restricted bool
	flat       bool
	dumpJSON   bool
}

// Main runs the fake with args (without program name) and returns the exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "--version" {
		_, _ = fmt.Fprintln(stdout, Version)
		return 0
	}
	o, err := parse(args)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "yt-dlp: error: "+err.Error())
		return 2
	}
	sc := Scenario{}
	p := os.Getenv(EnvScenario)
	if p == "" {
		// never pretend a successful, empty run where a real yt-dlp was expected
		_, _ = fmt.Fprintln(stderr, "ERROR: this is yotto's fake yt-dlp ("+EnvScenario+" is not set); install the real yt-dlp")
		return 1
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "ERROR: fake scenario: "+err.Error())
		return 1
	}
	if err := json.Unmarshal(raw, &sc); err != nil {
		_, _ = fmt.Fprintln(stderr, "ERROR: fake scenario: "+err.Error())
		return 1
	}
	if sc.CallsFile != "" {
		appendLine(sc.CallsFile, o.url)
	}
	f := &fake{o: o, sc: sc, out: stdout, errw: stderr}
	return f.run()
}

func parse(args []string) (opts, error) {
	var o opts
	next := func(i *int) (string, error) {
		if *i+1 >= len(args) {
			return "", fmt.Errorf("option %s requires an argument", args[*i])
		}
		*i++
		return args[*i], nil
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		var err error
		switch a {
		case "-o", "--output":
			o.output, err = next(&i)
		case "--download-archive":
			o.archive, err = next(&i)
		case "--print-to-file":
			var tpl, file string
			if tpl, err = next(&i); err == nil {
				file, err = next(&i)
			}
			o.moved = []string{tpl, file}
		case "--simulate", "-s":
			o.simulate = true
		case "-x", "--extract-audio":
			if o.audio == "" {
				o.audio = "opus"
			}
		case "--audio-format":
			o.audio, err = next(&i)
		case "--merge-output-format", "--recode-video", "--remux-video":
			o.mergeTo, err = next(&i)
		case "--write-info-json":
			o.infoJSON = true
		case "--write-description":
			o.descr = true
		case "--write-thumbnail":
			o.thumb = true
		case "--all-subs", "--write-subs", "--write-auto-subs":
			o.subs = true
		case "--cookies":
			o.cookies, err = next(&i)
		case "--restrict-filenames":
			o.restricted = true
		case "--flat-playlist":
			o.flat = true
		case "-J", "--dump-single-json":
			o.dumpJSON = true
		case "-f", "--format", "--limit-rate", "-r", "--proxy", "--sleep-requests", "--sleep-interval", "--max-sleep-interval",
			"--sub-langs", "--convert-thumbnails", "--audio-quality":
			_, err = next(&i)
		default:
			if !strings.HasPrefix(a, "-") {
				o.url = a
			}
		}
		if err != nil {
			return o, err
		}
	}
	if o.url == "" {
		return o, fmt.Errorf("you must provide at least one URL")
	}
	if o.output == "" {
		o.output = "%(title)s [%(id)s].%(ext)s"
	}
	return o, nil
}

type fake struct {
	o    opts
	sc   Scenario
	out  io.Writer
	errw io.Writer
	errs int
	// json receives the -J document; out then goes to stderr like yt-dlp's messages do
	json io.Writer
}

func (f *fake) say(format string, args ...any) {
	_, _ = fmt.Fprintf(f.out, format+"\n", args...)
}

func (f *fake) fail(format string, args ...any) {
	f.errs++
	_, _ = fmt.Fprintf(f.errw, "ERROR: "+format+"\n", args...)
}

func (f *fake) sleep() {
	if f.sc.StepDelayMS > 0 {
		time.Sleep(time.Duration(f.sc.StepDelayMS) * time.Millisecond)
	}
}

func (f *fake) run() int {
	list := playlistID(f.o.url)
	if f.o.dumpJSON {
		f.json, f.out = f.out, f.errw
	}
	f.say("[youtube:tab] Extracting URL: %s", f.o.url)
	f.say("[youtube:tab] %s: Downloading webpage", list)
	fail := f.sc.Fail
	if f.o.flat && f.sc.FailListing != "" {
		fail = f.sc.FailListing
	}
	switch fail {
	case "cookies":
		_, _ = fmt.Fprintln(f.errw, "WARNING: [youtube] The provided YouTube account cookies are no longer valid. They have likely been rotated in the browser as a security measure. For tips on how to effectively export YouTube cookies, refer to  https://github.com/yt-dlp/yt-dlp/wiki/Extractors#exporting-youtube-cookies .")
		f.fail("[youtube:tab] %s: Sign in to confirm you’re not a bot. Use --cookies-from-browser or --cookies for the authentication. See  https://github.com/yt-dlp/yt-dlp/wiki/FAQ#how-do-i-pass-cookies-to-yt-dlp  for how to manually pass cookies. Also see  https://github.com/yt-dlp/yt-dlp/wiki/Extractors#exporting-youtube-cookies  for tips on effectively exporting YouTube cookies", list)
		return 1
	case "bot":
		f.fail("[youtube:tab] %s: Sign in to confirm you’re not a bot. Use --cookies-from-browser or --cookies for the authentication.", list)
		return 1
	case "network":
		f.fail("[youtube:tab] %s: Unable to download API page: <urlopen error [Errno 111] Connection refused> (caused by TransportError('<urlopen error [Errno 111] Connection refused>'))", list)
		return 1
	case "ratelimit":
		f.fail("[youtube:tab] %s: Unable to download webpage: HTTP Error 429: Too Many Requests (caused by <HTTPError 429: Too Many Requests>)", list)
		return 1
	case "playlist":
		f.fail("[youtube:tab] %s: The playlist does not exist.", list)
		return 1
	}

	if f.o.flat && f.o.dumpJSON {
		return f.listing(list)
	}

	archived := map[string]bool{}
	if f.o.archive != "" {
		if raw, err := os.ReadFile(f.o.archive); err == nil {
			for l := range strings.SplitSeq(string(raw), "\n") {
				if l = strings.TrimSpace(l); l != "" {
					archived[l] = true
				}
			}
		}
	}
	n := len(f.sc.Videos)
	f.say("[download] Downloading playlist: Fake %s", list)
	f.say("[youtube:tab] Playlist Fake %s: Downloading %d items of %d", list, n, n)
	for i, v := range f.sc.Videos {
		f.say("[download] Downloading item %d of %d", i+1, n)
		if archived["youtube "+v.ID] {
			f.say("[download] %s: has already been recorded in the archive", v.ID)
			continue
		}
		f.say("[youtube] Extracting URL: https://www.youtube.com/watch?v=%s", v.ID)
		f.say("[youtube] %s: Downloading webpage", v.ID)
		f.say("[youtube] %s: Downloading tv client config", v.ID)
		if v.Unavailable {
			f.fail("[youtube] %s: Video unavailable. This video has been removed by the uploader", v.ID)
			continue
		}
		if f.o.simulate {
			f.say("[info] %s: Downloading 1 format(s): 137+140", v.ID)
			continue
		}
		if code, done := f.download(v, i+1); done {
			return code
		}
	}
	if f.errs > 0 {
		return 1
	}
	return 0
}

// listing prints the playlist like --flat-playlist -J: one JSON object on stdout, unavailable videos included.
func (f *fake) listing(list string) int {
	type entry struct {
		Type     string   `json:"_type"`
		IEKey    string   `json:"ie_key"`
		ID       string   `json:"id"`
		URL      string   `json:"url"`
		Title    string   `json:"title"`
		Duration *float64 `json:"duration"`
		Channel  *string  `json:"channel"`
	}
	entries := make([]entry, 0, len(f.sc.Videos))
	for _, v := range f.sc.Videos {
		e := entry{Type: "url", IEKey: "Youtube", ID: v.ID, URL: "https://www.youtube.com/watch?v=" + v.ID, Title: v.Title}
		if v.Unavailable {
			e.Title = "[Private video]"
		} else {
			if v.Duration > 0 {
				e.Duration = &v.Duration
			}
			if v.Channel != "" {
				e.Channel = &v.Channel
			}
		}
		entries = append(entries, e)
	}
	raw, _ := json.Marshal(map[string]any{"_type": "playlist", "id": list, "title": "Fake " + list, "entries": entries})
	_, _ = f.json.Write(append(raw, '\n'))
	return 0
}

func (f *fake) download(v Video, index int) (int, bool) {
	ext := "mkv"
	if f.o.mergeTo != "" {
		ext = f.o.mergeTo
	}
	if f.o.audio != "" {
		ext = f.o.audio
	}
	final := f.filename(v, index, ext)
	base := strings.TrimSuffix(final, "."+ext)
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		f.fail("unable to create directory %s", err)
		return 1, true
	}
	if f.o.audio != "" {
		f.say("[info] %s: Downloading 1 format(s): 251", v.ID)
	} else {
		f.say("[info] %s: Downloading 1 format(s): 137+140", v.ID)
	}
	if f.o.infoJSON {
		f.say("[info] Writing video metadata as JSON to: %s.info.json", base)
		writeFile(base+".info.json", fmt.Sprintf(`{"id": %q, "title": %q, "upload_date": %q, "extractor_key": "Youtube"}`, v.ID, v.Title, v.UploadDate))
	}
	if f.o.descr {
		f.say("[info] Writing video description to: %s.description", base)
		writeFile(base+".description", "Description of "+v.Title)
	}
	if f.o.thumb {
		f.say("[info] Downloading video thumbnail 41 ...")
		f.say("[info] Writing video thumbnail 41 to: %s.webp", base)
		writeFile(base+".webp", "RIFF0000WEBP")
	}
	if f.o.subs {
		f.say("[info] Writing video subtitles to: %s.en.vtt", base)
		writeFile(base+".en.vtt", "WEBVTT\n")
	}
	size := v.Size
	if size <= 0 {
		size = 2048
	}
	parts := []string{base + ".f137.mp4", base + ".f140.m4a"}
	if f.o.audio != "" {
		parts = []string{base + ".f251.webm"}
	}
	for pi, p := range parts {
		f.say("[download] Destination: %s", p)
		for _, pct := range []float64{0, 25, 50, 75, 100} {
			if pct == 50 && pi == 0 && v.ID == f.sc.HangAt {
				writeFile(p+".part", strings.Repeat("x", size/2))
				f.say("[download]  50.0%% of    %d.00KiB at  512.00KiB/s ETA 00:01", size/1024)
				if f.sc.HangFile != "" {
					writeFile(f.sc.HangFile, "hanging")
				}
				for {
					time.Sleep(time.Hour)
				}
			}
			if pct == 50 && v.Broken {
				writeFile(p+".part", strings.Repeat("x", size/2))
				f.fail("[download] %s: unable to download video data: HTTP Error 403: Forbidden", v.ID)
				return 0, false
			}
			if pct == 100 {
				f.say("[download] 100%% of    %d.00KiB in 00:00:01 at 1.00MiB/s", size/1024)
			} else {
				f.say("[download] %5.1f%% of    %d.00KiB at  512.00KiB/s ETA 00:01", pct, size/1024)
			}
			f.sleep()
		}
		writeFile(p, strings.Repeat("x", size/len(parts)))
	}
	if f.o.audio != "" {
		f.say("[ExtractAudio] Destination: %s", final)
	} else {
		f.say("[Merger] Merging formats into \"%s\"", final)
	}
	writeFile(final+".temp", strings.Repeat("m", size))
	if err := os.Rename(final+".temp", final); err != nil {
		f.fail("[Merger] %s", err)
		return 1, true
	}
	for _, p := range parts {
		f.say("Deleting original file %s (pass -k to keep)", p)
		_ = os.Remove(p)
	}
	if len(f.o.moved) == 2 {
		line := strings.NewReplacer("%(id)s", v.ID, "%(filepath)s", final).Replace(f.o.moved[0])
		line = strings.TrimPrefix(line, "after_move:")
		appendLine(f.o.moved[1], line)
	}
	if f.o.archive != "" {
		appendLine(f.o.archive, "youtube "+v.ID)
	}
	return 0, false
}

var rexUnsafe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func (f *fake) filename(v Video, index int, ext string) string {
	title := v.Title
	if f.o.restricted {
		title = strings.Trim(rexUnsafe.ReplaceAllString(title, "_"), "_")
	}
	name := strings.NewReplacer(
		"%(id)s", v.ID,
		"%(title)s", title,
		"%(upload_date)s", v.UploadDate,
		"%(playlist_index)s", fmt.Sprintf("%02d", index),
		"%(ext)s", ext,
	).Replace(f.o.output)
	if f.o.restricted {
		dir, file := filepath.Split(name)
		name = dir + strings.ReplaceAll(file, " ", "_")
	}
	return name
}

func playlistID(url string) string {
	if _, after, ok := strings.Cut(url, "list="); ok {
		return after
	}
	return url
}

func writeFile(p string, content string) {
	_ = os.WriteFile(p, []byte(content), 0o644)
}

func appendLine(p string, line string) {
	fh, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	w := bufio.NewWriter(fh)
	_, _ = w.WriteString(line + "\n")
	_ = w.Flush()
	_ = fh.Close()
}

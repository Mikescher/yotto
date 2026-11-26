package download

import (
	"strings"
	"testing"

	"yotto/models"
	"yotto/services/ytdlp"
)

func TestFailureClassification(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		exit  int
		kind  ErrorKind
		msg   string
	}{
		{"ok", []string{"[download] 100% of 1MiB"}, 0, "", ""},
		{"unavailable only", []string{"ERROR: [youtube] abcdefghijk: Video unavailable. This video is private"}, 1, "", ""},
		{"age gate", []string{"ERROR: [youtube] abcdefghijk: Sign in to confirm your age. This video may be inappropriate"}, 1, "", ""},
		{"bot", []string{"ERROR: [youtube] abcdefghijk: Sign in to confirm you’re not a bot. Use --cookies"}, 1, KindBotCheck, "not a bot"},
		{"rotated cookies", []string{
			"WARNING: [youtube] The provided YouTube account cookies are no longer valid. They have likely been rotated",
			"ERROR: [youtube] abcdefghijk: Sign in to confirm you're not a bot.",
		}, 1, KindCookies, "Cookies"},
		{"cookie file format", []string{"ERROR: 'c.txt' does not look like a Netscape format cookies file"}, 1, KindCookies, "Cookies"},
		{"429", []string{"ERROR: [youtube:tab] PL: Unable to download webpage: HTTP Error 429: Too Many Requests"}, 1, KindRateLimit, "HTTP 429"},
		{"proxy", []string{"ERROR: [youtube:tab] PL: Unable to download API page: <urlopen error [Errno 111] Connection refused>"}, 1, KindNetwork, "Connection refused"},
		{"playlist", []string{"ERROR: [youtube:tab] PL: The playlist does not exist."}, 1, KindPlaylist, "nicht gefunden"},
		{"other wins over unavailable", []string{
			"ERROR: [youtube] abcdefghijk: Private video",
			"ERROR: [download] bcdefghijkl: unable to download video data: HTTP Error 403: Forbidden",
		}, 1, KindOther, "HTTP Error 403"},
		{"exit code only", nil, 2, KindOther, "Exit-Code 2"},
		{"warning only", []string{"WARNING: [youtube] abcdefghijk: nsig extraction failed"}, 0, "", ""},
	}
	for _, c := range cases {
		var problems []Problem
		p := newOutputParser(nil, nil, nil)
		for _, l := range c.lines {
			p.line(l)
		}
		problems, _ = p.result()
		kind, msg := failure(problems, c.exit)
		if kind != c.kind || !strings.Contains(msg, c.msg) {
			t.Errorf("%s: %q %q, want %q containing %q", c.name, kind, msg, c.kind, c.msg)
		}
	}
}

func TestOutputParserProgress(t *testing.T) {
	var got []string
	p := newOutputParser(nil, func(l string) { got = append(got, l) }, nil)
	var last [3]float64
	p.onProgress = func(item, items int, pct float64) { last = [3]float64{float64(item), float64(items), pct} }
	for _, l := range []string{
		"[download] Downloading item 3 of 10",
		"[download]  42.5% of   10.00MiB at  1.00MiB/s ETA 00:05",
		"[download] 100% of   10.00MiB in 00:00:10 at 1.00MiB/s",
		"[info] abcdefghijk: Downloading 1 format(s): 137+140",
	} {
		p.line(l)
	}
	if last != [3]float64{3, 10, 100} {
		t.Fatalf("progress %v", last)
	}
	if len(got) != 3 || strings.Contains(strings.Join(got, "\n"), "42.5%") {
		t.Fatalf("logged %q", got)
	}
	if _, n := p.result(); n != 1 {
		t.Fatalf("simulated %d", n)
	}
}

func TestIsPartial(t *testing.T) {
	for _, n := range []string{"a.f616.mp4", "a.f251-drc.webm", "a.mkv.part", "a.temp.mkv", "a.part.mp4", "a.mkv.ytdl", "a.f137.mp4.part-Frag12", ".a.mkv.yotto-part"} {
		if !IsPartial(n) {
			t.Errorf("%s not partial", n)
		}
	}
	for _, n := range []string{"a.mkv", "a.info.json", "a.en.vtt", "a.webp", "a.description", "part.mkv", "f616.mp4"} {
		if IsPartial(n) {
			t.Errorf("%s partial", n)
		}
	}
}

func TestArchive(t *testing.T) {
	a := ParseArchive([]byte("youtube a\r\nyoutube b"))
	if !a.Has("youtube a") || !a.Has("youtube b") || a.Has("youtube c") {
		t.Fatal("has")
	}
	if a.Add("youtube a") || !a.Add("youtube c") {
		t.Fatal("add")
	}
	if got := string(a.Bytes()); got != "youtube a\r\nyoutube b\r\nyoutube c\r\n" {
		t.Fatalf("bytes %q", got)
	}
	if b := ParseArchive([]byte("\uFEFFyoutube a\n")); !b.Has("youtube a") || b.Add("youtube a") {
		t.Fatal("byte order mark")
	}
	if got := a.newEntries([]byte("youtube a\nyoutube d\nyoutube c\nyoutube d\n")); len(got) != 1 || got[0] != "youtube d" {
		t.Fatalf("new %q", got)
	}
	if string(ParseArchive(nil).Bytes()) != "" {
		t.Fatal("empty")
	}
}

func TestArchiveRemove(t *testing.T) {
	a := ParseArchive([]byte("youtube a\r\nyoutube b\r\nyoutube a\r\nyoutube c"))
	if a.Remove("youtube x") || !a.Remove("youtube a") || a.Has("youtube a") || !a.Changed() {
		t.Fatal("remove")
	}
	a.Add("youtube d")
	if got := string(a.Bytes()); got != "youtube b\r\nyoutube c\r\nyoutube d\r\n" {
		t.Fatalf("bytes %q", got)
	}
	// re-adding a removed line restores the original content
	if !a.Add("youtube a") || !a.Remove("youtube d") || a.Changed() {
		t.Fatalf("undo: added %q removed %q", a.Added(), a.Removed())
	}
	if got := string(a.Bytes()); got != "youtube a\r\nyoutube b\r\nyoutube a\r\nyoutube c" {
		t.Fatalf("bytes after undo %q", got)
	}
	c := a.Clone()
	c.Remove("youtube b")
	if !a.Has("youtube b") || c.Has("youtube b") || len(c.Removed()) != 1 {
		t.Fatal("clone shares removals")
	}
}

func TestTargetHits(t *testing.T) {
	conn := models.ConnectionID("CON1")
	dav := models.DownloadTask{TargetConnectionID: &conn, TargetPath: "Videos/Youtube/Musik"}
	local := models.DownloadTask{TargetPath: "/data/raw"}
	cases := []struct {
		t    models.DownloadTask
		lib  string
		want bool
	}{
		{dav, "/nextcloud/mike/files/Videos/Youtube/Musik", true},
		{dav, "/nextcloud/mike/files/Videos/Youtube/Musik/", true},
		{dav, "/nextcloud/Youtube/Musik", false},
		{dav, "/x/Videos/Youtube/Musik [Raw]", false},
		{local, "/data/raw", true},
		{local, "/data/raw/sub", true},
		{local, "/data/rawer", false},
	}
	for _, c := range cases {
		if got := TargetHits(c.t, c.lib); got != c.want {
			t.Errorf("%s in %s: %v", c.t.TargetPath, c.lib, got)
		}
	}
}

func TestOutputParserRedactsSecrets(t *testing.T) {
	args := []string{"--proxy", "socks5://mike:s3cr%40t@proxy.example:1080", "--cookies", "/app/ytdlp/cookies.txt", "URL"}
	var logged []string
	p := newOutputParser(ytdlp.Secrets(args), func(l string) { logged = append(logged, l) }, nil)
	for _, l := range []string{
		"ERROR: [youtube] abc: Unable to download webpage: ('Unable to connect to proxy', OSError('socks5://mike:s3cr%40t@proxy.example:1080 refused'))",
		"ERROR: Cannot connect to proxy mike:s3cr@t@proxy.example:1080",
		"ERROR: '/app/ytdlp/cookies.txt' does not look like a Netscape format cookies file",
	} {
		p.line(l)
	}
	problems, _ := p.result()
	_, msg := failure(problems, 1)
	all := strings.Join(logged, "\n") + "\n" + msg
	for _, pr := range problems {
		all += "\n" + pr.Line
	}
	for _, secret := range []string{"s3cr", "mike:", "cookies.txt"} {
		if strings.Contains(all, secret) {
			t.Fatalf("%q leaked:\n%s", secret, all)
		}
	}
	if len(logged) != 3 || !strings.Contains(logged[0], "<redacted>") {
		t.Fatalf("logged %q", logged)
	}
}

func TestMergeParams(t *testing.T) {
	pl := models.PlaylistID("PLY1")
	a, b := models.DownloadTaskID("A"), models.DownloadTaskID("B")
	full := PlaylistParams{PlaylistID: pl}
	only := func(id models.DownloadTaskID) PlaylistParams { return PlaylistParams{PlaylistID: pl, TaskID: &id} }
	tasks := []models.DownloadTask{{ID: a, Enabled: false}, {ID: b, Enabled: true}, {ID: "C", Enabled: true}}
	ids := func(p PlaylistParams) string {
		var res []string
		for _, t := range runOrder(tasks, p) {
			res = append(res, string(t.ID))
		}
		return strings.Join(res, ",")
	}

	if _, changed := mergeParams(full, full); changed {
		t.Fatal("full + full changed")
	}
	if _, changed := mergeParams(only(a), only(a)); changed {
		t.Fatal("same task changed")
	}
	// a paused task's run waiting, then the schedule fires: the enabled tasks join
	m, changed := mergeParams(only(a), full)
	if !changed || ids(m) != "A,B,C" {
		t.Fatalf("task + schedule: %v %s", changed, ids(m))
	}
	// a playlist run waiting, then "run now" of a paused task: the task joins
	m, changed = mergeParams(full, only(a))
	if !changed || ids(m) != "A,B,C" {
		t.Fatalf("schedule + task: %v %s", changed, ids(m))
	}
	if m2, _ := mergeParams(m, only(b)); ids(m2) != "A,B,C" {
		t.Fatalf("enabled task joins: %s", ids(m2))
	}
	m, changed = mergeParams(only(a), only(b))
	if !changed || ids(m) != "A,B" || m.all() {
		t.Fatalf("two tasks: %v %s", changed, ids(m))
	}
	if ids(only(b)) != "B" || ids(full) != "B,C" {
		t.Fatal("plain params")
	}
}

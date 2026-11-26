package ytdlp

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

func TestSplitArgs(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"--format \"bestvideo+bestaudio/best\"\n--write-description", []string{"--format", "bestvideo+bestaudio/best", "--write-description"}},
		{"-f 'a b' --x=\"c\\\"d\"", []string{"-f", "a b", "--x=c\"d"}},
		{"# comment\n--a # trailing\n  --b\t--c", []string{"--a", "--b", "--c"}},
		{"--a=x#y z\nw", []string{"--a=x", "w"}},
		{`--o a\ b "" ''`, []string{"--o", "a b", "", ""}},
		{`"x\y"`, []string{`x\y`}},
		{"", nil},
	}
	for _, c := range cases {
		got, err := SplitArgs(c.in)
		if err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
	for _, bad := range []string{`"open`, `'open`, `end\`} {
		if _, err := SplitArgs(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestValidateUserArgsRejectsManagedOptions(t *testing.T) {
	for _, bad := range []string{"--cookies x", "-o out", "-oout", "--output=x", "--proxy socks5://h", "--limit-rate 1M", "-r 1M",
		"--download-archive a", "--config-location c", "--exec 'rm -rf'", "-U", "--sleep-interval 3", "--simulate", "--batch-file b"} {
		if _, err := ValidateUserArgs(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
	for _, ok := range []string{"--format best -x --audio-format mp3", "--embed-subs --sub-langs all", "-f 'bv+ba' --write-thumbnail"} {
		if _, err := ValidateUserArgs(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
}

// legacyCommand expands a yt-backup call: the --config-location file is inlined at its position.
func legacyCommand(t *testing.T, cmdline string, cfg string) []string {
	t.Helper()
	args, err := SplitArgs(cmdline)
	if err != nil {
		t.Fatal(err)
	}
	cfgArgs, err := SplitArgs(cfg)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(args, "--config-location")
	return slices.Concat(args[:i], cfgArgs, args[i+2:])
}

// options pairs every option with its value (the next token unless that is another option) for an order-free compare.
func options(args []string) []string {
	var res []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && !strings.HasPrefix(args[i+1], "https://") {
			a += " " + args[i+1]
			i++
		}
		res = append(res, a)
	}
	sort.Strings(res)
	return res
}

// The yt-backup command lines (testdata, secrets replaced by placeholders) and the arguments yotto builds for the
// same task carry the same options; yotto adds --ignore-config and --newline and passes the cookie file globally.
func TestBuildArgsMatchesYtBackup(t *testing.T) {
	legacy, err := os.ReadFile(filepath.Join("testdata", "yt-backup-call.txt"))
	if err != nil {
		t.Fatal(err)
	}
	const archive = "/tmp/yt-backup/PLAYLIST_Task.archive"
	const outDir = "/tmp/yt-backup/PLAYLIST_Task"
	settings := Settings{RateLimit: "500K", Proxy: "socks5://PROXY", SleepRequests: "2", SleepInterval: "5"}

	for _, p := range DefaultPresets {
		cfg, err := os.ReadFile(filepath.Join("testdata", "yt-backup-"+p.Name+".cfg"))
		if err != nil {
			t.Fatal(err)
		}
		for _, tpl := range []string{"%(upload_date)s - %(title)s.%(ext)s", "%(playlist_index)s - %(title)s.%(ext)s", "%(title)s.%(ext)s"} {
			cmd := strings.NewReplacer("$CFG", "cfg", "$OUTFMT", "'"+tpl+"'", "$ARCHIVE", archive, "$DLDIR", outDir).Replace(string(legacy))
			want := legacyCommand(t, cmd, string(cfg))[1:]

			got, err := BuildArgs(BuildInput{
				PresetArgs: p.Args, Settings: settings, CookiesFile: "COOKIES",
				ArchiveFile: archive, OutputDir: outDir, OutputTemplate: tpl, PlaylistID: "PLAYLIST",
			})
			if err != nil {
				t.Fatal(err)
			}
			if got[len(got)-1] != want[len(want)-1] {
				t.Errorf("%s: url %q, want %q", p.Name, got[len(got)-1], want[len(want)-1])
			}
			gotOpts := slices.DeleteFunc(options(got), func(s string) bool { return s == "--ignore-config" || s == "--newline" })
			if wantOpts := options(want); !slices.Equal(gotOpts, wantOpts) {
				t.Errorf("%s %s:\n got  %q\n want %q", p.Name, tpl, gotOpts, wantOpts)
			}
		}
	}
}

func TestBuildArgsGolden(t *testing.T) {
	got, err := BuildArgs(BuildInput{
		PresetArgs:     DefaultPresets[0].Args,
		Settings:       Settings{GlobalArgs: "--embed-metadata", RateLimit: "500K", Proxy: "socks5://user:pw@host:1080", SleepRequests: "2", SleepInterval: "5", MaxSleepInterval: "8"},
		CookiesFile:    "/app/ytdlp/cookies.txt",
		ArchiveFile:    "/app/tmp/JOB1/archive.txt",
		OutputDir:      "/app/tmp/JOB1/out",
		OutputTemplate: "%(upload_date)s - %(title)s.%(ext)s",
		PlaylistID:     "PLxyz",
		Simulate:       true,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"--ignore-config",
		"--format", "bestvideo+bestaudio/best", "--write-description", "--write-info-json", "--write-thumbnail", "--all-subs", "--recode-video", "mkv",
		"--embed-metadata",
		"--no-write-playlist-metafiles", "--no-overwrites", "--restrict-filenames", "--ignore-errors",
		"--newline",
		"--download-archive", "/app/tmp/JOB1/archive.txt",
		"--output", "/app/tmp/JOB1/out/%(upload_date)s - %(title)s.%(ext)s",
		"--limit-rate", "500K",
		"--proxy", "socks5://user:pw@host:1080",
		"--sleep-requests", "2",
		"--sleep-interval", "5",
		"--max-sleep-interval", "8",
		"--cookies", "/app/ytdlp/cookies.txt",
		"--simulate",
		"https://www.youtube.com/playlist?list=PLxyz",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
	if r := Redact(got); slices.Contains(r, "socks5://user:pw@host:1080") || !slices.Contains(r, "<proxy>") {
		t.Fatalf("redact: %q", r)
	}
}

func TestBuildArgsMinimal(t *testing.T) {
	got, err := BuildArgs(BuildInput{PresetArgs: "-x", ArchiveFile: "/a", OutputDir: "/o", OutputTemplate: "%(id)s.%(ext)s", PlaylistID: "PL1",
		Settings: Settings{MaxSleepInterval: "9"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--ignore-config", "-x", "--no-write-playlist-metafiles", "--no-overwrites", "--restrict-filenames", "--ignore-errors",
		"--newline", "--download-archive", "/a", "--output", "/o/%(id)s.%(ext)s", "https://www.youtube.com/playlist?list=PL1"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
	if _, err := BuildArgs(BuildInput{PresetArgs: "--cookies x", ArchiveFile: "/a", OutputDir: "/o", OutputTemplate: "t", PlaylistID: "PL1"}); err == nil {
		t.Fatal("managed option in preset accepted")
	}
}

func TestNormalizeSettings(t *testing.T) {
	s, err := NormalizeSettings(SettingsInput{RateLimit: " 500K ", SleepInterval: "5", MaxSleepInterval: "10"}, "socks5://old")
	if err != nil || s.Proxy != "socks5://old" || s.RateLimit != "500K" {
		t.Fatalf("%+v %v", s, err)
	}
	if s, _ := NormalizeSettings(SettingsInput{ProxyClear: true}, "socks5://old"); s.Proxy != "" {
		t.Fatal("proxy not cleared")
	}
	if s, _ := NormalizeSettings(SettingsInput{Proxy: "socks5h://u:p@h:1"}, ""); s.Proxy != "socks5h://u:p@h:1" {
		t.Fatal("proxy not set")
	}
	for _, bad := range []SettingsInput{
		{RateLimit: "fast"}, {SleepRequests: "-1"}, {MaxSleepInterval: "3"}, {SleepInterval: "5", MaxSleepInterval: "3"},
		{Proxy: "ftp://h"}, {Proxy: "nohost"}, {GlobalArgs: "--proxy x"},
	} {
		if _, err := NormalizeSettings(bad, ""); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func TestBuildArgsMovedFile(t *testing.T) {
	got, err := BuildArgs(BuildInput{ArchiveFile: "/a", OutputDir: "/o", OutputTemplate: "%(id)s.%(ext)s", PlaylistID: "PL1", MovedFile: "/j/moved.txt", Simulate: true})
	if err != nil {
		t.Fatal(err)
	}
	tail := got[len(got)-5:]
	want := []string{"--print-to-file", "after_move:%(id)s %(filepath)s", "/j/moved.txt", "--simulate", "https://www.youtube.com/playlist?list=PL1"}
	if !slices.Equal(tail, want) {
		t.Fatalf("got %q", tail)
	}
}

func TestBuildFlatArgs(t *testing.T) {
	args, err := BuildFlatArgs(FlatInput{
		Settings:    Settings{GlobalArgs: "--extractor-args youtube:player_client=web", RateLimit: "500K", Proxy: "socks5://u:p@h:1", SleepRequests: "2"},
		CookiesFile: "/data/ytdlp/cookies.txt",
		PlaylistID:  "PLx",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "--ignore-config --extractor-args youtube:player_client=web --flat-playlist --dump-single-json --proxy socks5://u:p@h:1 --sleep-requests 2 --cookies /data/ytdlp/cookies.txt https://www.youtube.com/playlist?list=PLx"
	if got := strings.Join(args, " "); got != want {
		t.Fatalf("args\n%s\nwant\n%s", got, want)
	}
	if _, err := BuildFlatArgs(FlatInput{Settings: Settings{GlobalArgs: "--exec rm"}, PlaylistID: "PLx"}); err == nil {
		t.Fatal("forbidden global argument accepted")
	}
}

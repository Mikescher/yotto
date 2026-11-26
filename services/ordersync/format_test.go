package ordersync

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yotto/models"
)

func legacyFiles(t *testing.T) map[string]string {
	t.Helper()
	paths, err := filepath.Glob("testdata/legacy/*.txt")
	if err != nil || len(paths) != 4 {
		t.Fatalf("testdata: %v %v", paths, err)
	}
	res := map[string]string{}
	for _, p := range paths {
		bin, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		res[filepath.Base(p)] = string(bin)
	}
	return res
}

func TestRoundTripLegacyFiles(t *testing.T) {
	for name, text := range legacyFiles(t) {
		lines := Parse(text)
		if got := Render(lines, DetectFormat(text)); got != text {
			t.Errorf("%s: unchanged render differs", name)
		}
		for i, l := range lines {
			if l.Kind == models.OrderLineError {
				t.Errorf("%s:%d unexpected parse error: %q", name, i+1, *l.Raw)
			}
		}
	}
}

// The old viewer wrote these files with its column padding; re-padding every entry must reproduce them.
func TestRewriteMatchesLegacyWriter(t *testing.T) {
	for name, text := range legacyFiles(t) {
		lines := Parse(text)
		for i := range lines {
			if lines[i].Kind == models.OrderLineEntry {
				lines[i].Raw = nil
			}
		}
		if got := Render(lines, Format{}); got != text {
			gl, wl := strings.Split(got, "\n"), strings.Split(text, "\n")
			for i := 0; i < min(len(gl), len(wl)); i++ {
				if gl[i] != wl[i] {
					t.Errorf("%s:%d\n got  %q\n want %q", name, i+1, gl[i], wl[i])
					break
				}
			}
		}
	}
}

func TestParseLine(t *testing.T) {
	cases := []struct {
		in   string
		want Line
	}{
		{"youtube  abc", Line{Kind: models.OrderLineEntry, Extractor: "youtube", ID: "abc"}},
		{"youtube abc   ", Line{Kind: models.OrderLineEntry, Extractor: "youtube", ID: "abc"}},
		{"Youtube abc [2020-01-02 03:04]", Line{Kind: models.OrderLineEntry, Extractor: "Youtube", ID: "abc", Date: "2020-01-02 03:04"}},
		{"Youtube abc // note  ", Line{Kind: models.OrderLineEntry, Extractor: "Youtube", ID: "abc", Comment: "note"}},
		{"filename 2021 - a b.webm   [2021-05-06 14:10]    // (auto-add) x (y)", Line{Kind: models.OrderLineEntry, Extractor: "filename", ID: "2021 - a b.webm", Date: "2021-05-06 14:10", Comment: "(auto-add) x (y)"}},
		{"filename a [b].mkv", Line{Kind: models.OrderLineEntry, Extractor: "filename", ID: "a [b].mkv"}},
		{"  # comment", Line{Kind: models.OrderLineComment}},
		{"// comment", Line{Kind: models.OrderLineComment}},
		{"   ", Line{Kind: models.OrderLineComment}},
		{"", Line{Kind: models.OrderLineComment}},
		{"onlyone", Line{Kind: models.OrderLineError}},
		{"bad-extractor id", Line{Kind: models.OrderLineError}},
	}
	for _, c := range cases {
		got := ParseLine(c.in)
		got.Raw = nil
		if got != c.want {
			t.Errorf("%q: got %+v, want %+v", c.in, got, c.want)
		}
	}
}

func TestRenderRewrite(t *testing.T) {
	lines := Parse("# head\nyoutube abc\nbroken\n\nfilename äöü.webm [2020-01-01 00:00] // c\n")
	lines = append(lines, Line{Kind: models.OrderLineEntry, Extractor: "Youtube", ID: "abcdefghijk", Date: "2026-11-26 10:00", Comment: "(auto-add) T\n (f.mkv)"})
	want := "# head\n" +
		"youtube  abc        \n" +
		"#(ERR) broken\n" +
		"\n" +
		"filename äöü.webm    [2020-01-01 00:00]    // c\n" +
		"Youtube  abcdefghijk [2026-11-26 10:00]    // (auto-add) T (f.mkv)\n"
	if got := Render(lines, Format{}); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestSplitLines(t *testing.T) {
	cases := map[string][]string{
		"":             nil,
		"a":            {"a"},
		"a\n":          {"a"},
		"a\n\n":        {"a", ""},
		"\ufeffa\r\nb": {"a", "b"},
		"a\rb\r":       {"a", "b"},
	}
	for in, want := range cases {
		got := SplitLines(in)
		if strings.Join(got, "|") != strings.Join(want, "|") || len(got) != len(want) {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// Unchanged files keep BOM, line terminators and a missing final terminator; File.ReadLines semantics for the lines.
func TestRenderKeepsSourceFormat(t *testing.T) {
	for _, text := range []string{
		"",
		"\n",
		"youtube abc\nyoutube def",
		"\ufeffyoutube abc\r\n# c\r\n\r\nyoutube def\r\n",
		"youtube abc\ryoutube def\r",
		"\ufeff# only a comment",
		"youtube\tabc\t[2020-01-01 00:00]\t// tabs \t\n",
	} {
		if got := Render(Parse(text), DetectFormat(text)); got != text {
			t.Errorf("%q: got %q", text, got)
		}
	}
}

// After appending, the file is rewritten like File.WriteAllLines: no BOM, "\n" everywhere.
func TestRenderRewriteDropsSourceFormat(t *testing.T) {
	text := "\ufeffyoutube abc\r\nyoutube def"
	lines := append(Parse(text), Line{Kind: models.OrderLineEntry, Extractor: "youtube", ID: "x", Date: "2026-11-26 10:00", Comment: "(auto-add) t (x.mkv)"})
	want := "youtube abc\nyoutube def\nyoutube x   [2026-11-26 10:00]    // (auto-add) t (x.mkv)\n"
	if got := Render(lines, DetectFormat(text)); got != want {
		t.Errorf("got %q", got)
	}
}

// .NET PadRight counts UTF-16 code units: an astral character takes two columns' worth of padding.
func TestRenderPadsUTF16Units(t *testing.T) {
	lines := []Line{
		{Kind: models.OrderLineEntry, Extractor: "filename", ID: "\U0001F600.mkv"},
		{Kind: models.OrderLineEntry, Extractor: "filename", ID: "abcdefg"},
		{Kind: models.OrderLineEntry, Extractor: "filename", ID: "äb"},
	}
	want := "filename \U0001F600.mkv \nfilename abcdefg\nfilename äb     \n"
	if got := Render(lines, Format{}); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestDetectFormat(t *testing.T) {
	cases := map[string]Format{
		"":               {},
		"a\n":            {},
		"a":              {NoFinalEOL: true},
		"\ufeffa\r\nb\n": {BOM: true, EOL: "\r\n"},
		"a\rb":           {EOL: "\r", NoFinalEOL: true},
		"a\nb\r\n":       {},
		"\ufeff":         {BOM: true},
	}
	for in, want := range cases {
		if got := DetectFormat(in); got != want {
			t.Errorf("%q: got %+v, want %+v", in, got, want)
		}
	}
}

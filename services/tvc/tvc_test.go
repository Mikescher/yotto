package tvc

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func roundTrip(raw []byte) ([]byte, error) {
	videos, err := Parse(raw)
	if err != nil {
		return nil, err
	}
	return Render(videos)
}

func TestGoldenFiles(t *testing.T) {
	files, err := filepath.Glob("testdata/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no testdata: %v", err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		videos, err := Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out, err := Render(videos)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		crlf := bytes.Contains(raw, []byte("\r\n"))
		hasTime := bytes.Contains(raw, []byte(`"time":`))
		switch {
		case hasTime:
			if !bytes.HasPrefix(stripCR(raw), []byte("{\n   \"time\": ")) || !bytes.HasSuffix(stripCR(raw), out[len("{\n   \"videos\": [\n"):]) {
				t.Errorf("%s: videos differ", f)
			}
		case crlf:
			if !Same(out, raw) || bytes.Equal(out, raw) {
				t.Errorf("%s: not identical after CR stripping", f)
			}
		default:
			if !bytes.Equal(out, raw) {
				t.Errorf("%s: not byte-identical", f)
			}
		}
	}
}

// TestGoldenCorpus round-trips every snapshot below $YOTTO_TVC_DIR (read-only), e.g. the Nextcloud backup folder.
func TestGoldenCorpus(t *testing.T) {
	root := os.Getenv("YOTTO_TVC_DIR")
	if root == "" {
		t.Skip("YOTTO_TVC_DIR not set")
	}
	var exact, crlf, other int
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !IsFileName(d.Name()) {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out, err := roundTrip(raw)
		switch {
		case err != nil:
			t.Errorf("%s: %v", p, err)
		case bytes.Equal(out, raw):
			exact++
		case Same(out, raw):
			crlf++
		default:
			other++
			t.Logf("%s: differs", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("byte-identical: %d, identical after CR stripping: %d, different: %d", exact, crlf, other)
}

func TestRenderEscapes(t *testing.T) {
	out, err := Render([]Video{
		{ID: "a-_1", Title: `Back\slash "quoted" Ünï 😀 <&> C:\tmp`},
		{ID: "b", Title: ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n   \"videos\": [\n" +
		`      {"id": "a-_1",   "title": "Back\\slash \"quoted\" Ünï 😀 <&> C:\\tmp"},` + "\n" +
		`      {"id": "b",   "title": ""}` + "\n" +
		"   ]\n}\n"
	if string(out) != want {
		t.Fatalf("got\n%s\nwant\n%s", out, want)
	}
	back, err := Parse(out)
	if err != nil || back[0].Title != `Back\slash "quoted" Ünï 😀 <&> C:\tmp` {
		t.Fatalf("parse: %v %q", err, back)
	}
	if _, err := Render(nil); err == nil {
		t.Fatal("empty list must fail")
	}
}

func TestLatestAndNames(t *testing.T) {
	names := []string{"2015_04_05_19_24.json", "notes.txt", "2026_11_25_23_30.json", "2026_01_02_03_04.json", "2027_bad.json"}
	if got := Latest(names); got != "2026_11_25_23_30.json" {
		t.Fatalf("latest = %q", got)
	}
	if Latest([]string{"x.json"}) != "" {
		t.Fatal("no snapshot expected")
	}
	loc := time.FixedZone("CET", 3600)
	tm := time.Date(2026, 11, 26, 23, 30, 59, 0, loc)
	if FileName(tm) != "2026_11_26_23_30.json" {
		t.Fatal(FileName(tm))
	}
	back, ok := FileTime("2026_11_26_23_30.json", loc)
	if !ok || !back.Equal(tm.Truncate(time.Minute)) {
		t.Fatal(back)
	}
}

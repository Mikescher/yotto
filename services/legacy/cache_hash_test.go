package legacy

import (
	"bytes"
	"testing"
)

// Expected values computed outside Go: printf '<bytes>' | sha256sum | tr a-f A-F.
func TestLegacyHash(t *testing.T) {
	cases := []struct {
		name       string
		configured string
		rel        string
		path       string
		hash       string
	}{
		{"reference example", "/data/Youtube/Favorites", "20060302 - The_Firm_-_Star_Trekkin.mkv",
			"/data/Youtube/Favorites/20060302 - The_Firm_-_Star_Trekkin.mkv", "06BAE31FA7588B3E9AFEAC644428D6ED0ADAE78A74E72C8F0B4815863404960C"},
		{"configured path with trailing slash", "/data/Youtube/Favorites/", "a.mkv",
			"/data/Youtube/Favorites/a.mkv", "16E842BEF389D5FD4D3987C901B8002260C20E8C916BE75A982BB92D89A58402"},
		{"subdirectory", "/data/Youtube/Anime", "Staffel 1/E01.mkv",
			"/data/Youtube/Anime/Staffel 1/E01.mkv", "99E05DAEF5BDE459AD59618312C805A798FD30A836F14EB77E95B948E9584405"},
		{"umlaut NFC", "/data/Youtube/Musik", "M\xc3\xa4dchen.mkv",
			"/data/Youtube/Musik/M\xc3\xa4dchen.mkv", "52F70E1CF42140CDEA9D038CF4963835C860041A30FB17E549968BF5A160514C"},
		{"umlaut NFD stays decomposed", "/data/Youtube/Musik", "Ma\xcc\x88dchen.mkv",
			"/data/Youtube/Musik/Ma\xcc\x88dchen.mkv", "15EE2F2B675691DD5DC01A817CA4662D0BBE9FDABDA970560366FD0D5D0C708D"},
		{"Latin-1 byte becomes U+FFFD", "/data/x", "M\xe4dchen.mkv",
			"/data/x/M\xe4dchen.mkv", "19DB27D3F37CD549331BF0B75DE7589A801F768EAC8C999C0565B24BFBAD5724"},
	}
	for _, c := range cases {
		p := LegacyVideoPath(c.configured, c.rel)
		if p != c.path {
			t.Errorf("%s: path %q, want %q", c.name, p, c.path)
		}
		if h := LegacyHash(p); h != c.hash {
			t.Errorf("%s: hash %s, want %s", c.name, h, c.hash)
		}
	}

	pv, th, st := LegacyCacheNames("AB")
	if pv != "prev_AB.dat" || th != "thumb_AB.dat" || st != "stream_AB.webm" {
		t.Errorf("names %s %s %s", pv, th, st)
	}
}

// Ill-formed UTF-8 is replaced per maximal subpart like .NET's UTF8Encoding (Unicode best practice).
func TestDotnetUTF8(t *testing.T) {
	const r = "\xef\xbf\xbd"
	cases := []struct {
		name string
		in   string
		out  string
		hash string
	}{
		{"truncated 3-byte sequence is one subpart", "a\xe2\x82b", "a" + r + "b", "05087813392EFC16FE8FF448920C6328E53AF865DF39419436659D9FFDA90F7B"},
		{"surrogate encoding: three replacements", "\xed\xa0\x80", r + r + r, "A73F4CB996CEB6EE097888D897AE1004C9B1FAAB6C97629214139B9639AAF1AF"},
		{"overlong NUL: two replacements", "\xc0\x80", r + r, "52793F8DC1D85E409F8C88BE99D8B31D58F676246340150F406289E04A11151E"},
		{"truncated 4-byte sequence at the end", "x\xf0\x9f\x98", "x" + r, "5F350B94B4920D9B754A97C80041225F8D86F46F57886EC93BA109E432454D6A"},
		{"stray continuation bytes", "\x80\xbf", r + r, ""},
		{"F5 and above never start a sequence", "\xf5\x80", r + r, ""},
		{"F4 above U+10FFFF", "\xf4\x90\x80\x80", r + r + r + r, ""},
		{"valid 4-byte stays", "\xf0\x9f\x98\x80", "\xf0\x9f\x98\x80", ""},
		{"U+FFFD itself stays", r, r, ""},
	}
	for _, c := range cases {
		if got := dotnetUTF8(c.in); !bytes.Equal(got, []byte(c.out)) {
			t.Errorf("%s: % X, want % X", c.name, got, []byte(c.out))
		}
		if c.hash != "" {
			if h := LegacyHash(c.in); h != c.hash {
				t.Errorf("%s: hash %s, want %s", c.name, h, c.hash)
			}
		}
	}
	// sha256 of the raw bytes a E2 82 b
	if LegacyHash("a\xe2\x82b") == "C15A32F290D01CDD19E08743A7757B810069BCDDEBCB13AA53CA99443244FA84" {
		t.Error("raw bytes must not be hashed for ill-formed names")
	}
}

func TestParseLegacyName(t *testing.T) {
	h := "06BAE31FA7588B3E9AFEAC644428D6ED0ADAE78A74E72C8F0B4815863404960C"
	for name, want := range map[string]LegacyKind{"prev_" + h + ".dat": LegacyPreview, "thumb_" + h + ".dat": LegacyThumb, "stream_" + h + ".webm": LegacyStream} {
		if k, ok := parseLegacyName(name); !ok || k != want {
			t.Errorf("%s: %v %v", name, k, ok)
		}
	}
	for _, name := range []string{"prev_" + h + ".webm", "stream_" + h + ".dat", "prev_abc.dat", "thumb_" + h[:63] + "g.dat", "foo.txt", "prev_" + h[:10] + ".dat"} {
		if _, ok := parseLegacyName(name); ok {
			t.Errorf("%s accepted", name)
		}
	}
}

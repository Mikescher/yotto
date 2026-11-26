package dedup

import (
	"slices"
	"testing"
)

func TestNewTitle(t *testing.T) {
	cases := []struct {
		in    string
		text  string
		marks map[string][]int
		nums  []int
	}{
		{"Paranoia Agent - OP1 - Yume no Shima Shinen Kouen", "paranoia agent op yume no shima shinen kouen", map[string][]int{"op": {1}}, nil},
		{"PARANOIA AGENT Opening 1 (Creditless) [1080p] 4K", "paranoia agent op", map[string][]int{"op": {1}}, nil},
		{"Pokémon S01E12 – Folge 12", "pokemon season ep ep", map[string][]int{"s": {1}, "e": {12}}, nil},
		{"Ｆｕｌｌ－ｗｉｄｔｈ Title (Official Music Video) #shorts #21", "width title", nil, []int{21}},
		{"(Official Video)", "", nil, nil},
		{"Konzert 2019 Teil 2", "konzert part", map[string][]int{"e": {2}}, []int{2019}},
	}
	for _, c := range cases {
		got := newTitle(c.in)
		if got.text != c.text {
			t.Errorf("%q: text %q, want %q", c.in, got.text, c.text)
		}
		if len(got.marks) != len(c.marks) {
			t.Errorf("%q: marks %v, want %v", c.in, got.marks, c.marks)
		}
		for k, v := range c.marks {
			if !slices.Equal(got.marks[k], v) {
				t.Errorf("%q: marks %v, want %v", c.in, got.marks, c.marks)
			}
		}
		if !slices.Equal(got.nums, c.nums) {
			t.Errorf("%q: nums %v, want %v", c.in, got.nums, c.nums)
		}
	}
}

func TestConflict(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"Death Note OP1 - The World", "Death Note Opening 1 The World [HD]", false},
		{"Death Note OP1 - The World", "Death Note OP2 - What's up, people", true},
		{"Psycho Pass - OP1 - abnormalize", "Psycho Pass - ED1 - Namae no nai Kaibutsu", true},
		{"Folge 3: Der Anfang", "Folge 4: Der Anfang", true},
		{"Llamas with Hats", "Llamas with Hats 2", true},
		{"Song (2019 Remaster)", "Song", false},
		{"Talk 2015", "Talk (2016)", true},
		{"Japanoschlampen #21 - Ein abgekartetes Spiel", "Japanoschlampen 21 Ein abgekartetes Spiel (Reupload)", false},
	}
	for _, c := range cases {
		if got := conflict(newTitle(c.a), newTitle(c.b)); got != c.want {
			t.Errorf("conflict(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestPrefilter(t *testing.T) {
	refs := []*Ref{
		NewRef(Ref{VideoID: "VID1", YoutubeID: "own1", Title: "Paranoia Agent - OP1 - Yume no Shima Shinen Kouen", Uploader: "unseendemise", Duration: 95}),
		NewRef(Ref{VideoID: "VID2", YoutubeID: "own2", Title: "Paranoia Agent - ED1 - White Lovers", Uploader: "unseendemise", Duration: 94}),
		NewRef(Ref{VideoID: "VID3", YoutubeID: "same", Title: "Some Talk", Duration: 3600}),
	}
	got := Prefilter(Entry{ID: "x", Title: "Paranoia Agent Opening 1 Full [HD]", Uploader: "Someone", Duration: 97}, refs)
	if len(got) != 1 || got[0].Ref.VideoID != "VID1" || got[0].Score <= 0 || got[0].DurationDelta != 2 {
		t.Fatalf("candidates %+v", got)
	}
	if got := Prefilter(Entry{ID: "x", Title: "Paranoia Agent - OP1 - Yume no Shima Shinen Kouen", Duration: 120}, refs); len(got) != 0 {
		t.Fatalf("duration ignored: %+v", got)
	}
	if got := Prefilter(Entry{ID: "same", Title: "Some Talk", Duration: 3600}, refs); len(got) != 0 {
		t.Fatalf("same id compared: %+v", got)
	}
	if got := Prefilter(Entry{ID: "y", Title: "[Deleted video]"}, refs); len(got) != 0 {
		t.Fatalf("deleted video compared: %+v", got)
	}
	// unknown duration needs a very similar title
	if got := Prefilter(Entry{ID: "z", Title: "Paranoia Agent OP1 Yume no Shima Shinen Kouen"}, refs); len(got) != 1 {
		t.Fatalf("no candidate without duration: %+v", got)
	}
	if got := Prefilter(Entry{ID: "z", Title: "Paranoia Agent Opening"}, refs); len(got) != 0 {
		t.Fatalf("weak candidate without duration: %+v", got)
	}
}

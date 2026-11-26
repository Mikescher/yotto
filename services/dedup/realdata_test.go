package dedup

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"yotto/db"
	"yotto/models"
)

// localDB is the database of `make run`; the test only reads a copy of it.
const localDB = "../../_run-data/app/yotto.db"

func refsOf(vs []db.DedupRefVideo, names map[models.PlaylistID]string) []*Ref {
	res := make([]*Ref, 0, len(vs))
	for _, v := range vs {
		r := Ref{VideoID: v.ID, Title: v.Title, Origin: names[v.PlaylistID]}
		if v.YoutubeID != nil {
			r.YoutubeID = *v.YoutubeID
		}
		if v.Uploader != nil {
			r.Uploader = *v.Uploader
		}
		if v.Duration != nil {
			r.Duration = *v.Duration
		}
		res = append(res, NewRef(r))
	}
	return res
}

var (
	rexOP    = regexp.MustCompile(`\b(OP|ED) ?(\d+)\b`)
	rexDash  = regexp.MustCompile(`\s+-\s+`)
	rexWords = regexp.MustCompile(`\s+\S+$`)
)

// reuploads are typical re-upload titles of a library video: other uploader, decorations, spelled-out OP/ED, a
// dropped word, other case; durations within a second or two.
func reuploads(r *Ref) []Entry {
	t := r.Title
	spelled := rexOP.ReplaceAllStringFunc(t, func(m string) string {
		p := rexOP.FindStringSubmatch(m)
		w := "Opening"
		if p[1] == "ED" {
			w = "Ending"
		}
		return w + " " + p[2]
	})
	return []Entry{
		{ID: "re1", Title: t + " [HD]", Uploader: "ReUploader", Duration: r.Duration + 1},
		{ID: "re2", Title: strings.ToUpper(t) + " (Official Video)", Uploader: r.Uploader, Duration: r.Duration},
		{ID: "re3", Title: rexDash.ReplaceAllString(spelled, " ") + " (Creditless) 1080p", Uploader: "AnimeArchive", Duration: r.Duration - 2},
		{ID: "re4", Title: rexWords.ReplaceAllString(t, "") + " Full HD", Uploader: "", Duration: r.Duration + 2},
	}
}

// TestPrefilterRealData runs the prefilter against the real libraries of the local database (skipped without it):
// synthetic re-uploads of every Anime video must find their original; how often a wrong video shows up is reported.
func TestPrefilterRealData(t *testing.T) {
	if _, err := os.Stat(localDB); err != nil {
		t.Skip("no local database")
	}
	ctx := context.Background()
	cp := filepath.Join(t.TempDir(), "copy.db")
	copyFile(t, localDB, cp)
	if _, err := os.Stat(localDB + "-wal"); err == nil {
		copyFile(t, localDB+"-wal", cp+"-wal")
	}
	d, err := db.Open(ctx, cp)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()

	pls, err := d.ListPlaylists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	names := map[models.PlaylistID]string{}
	var anime *models.PlaylistID
	for _, p := range pls {
		names[p.ID] = p.FullName()
		if p.Name == "Anime" {
			anime = &p.ID
		}
	}
	if anime == nil {
		t.Skip("no Anime playlist")
	}
	animeVids, err := d.ListDedupRefVideos(ctx, []models.PlaylistID{*anime})
	if err != nil {
		t.Fatal(err)
	}
	allVids, err := d.ListDedupRefVideos(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	animeRefs, allRefs := refsOf(animeVids, names), refsOf(allVids, names)

	for _, sc := range []struct {
		name string
		refs []*Ref
	}{{"Anime library", animeRefs}, {"all libraries", allRefs}} {
		variants, found, withWrong, wrong := 0, 0, 0, 0
		var misses []string
		for _, orig := range animeRefs {
			if orig.Duration <= 0 {
				continue
			}
			for _, e := range reuploads(orig) {
				variants++
				hit, bad := false, 0
				for _, c := range Prefilter(e, sc.refs) {
					switch {
					case c.Ref.VideoID == orig.VideoID:
						hit = true
					case c.Ref.title.text == orig.title.text && c.Ref.Duration == orig.Duration:
						// the library holds the same video twice
					default:
						bad++
						if os.Getenv("DEDUP_DEBUG") != "" {
							t.Logf("    wrong: %q ~ %q (%.2f, sim %.2f)", e.Title, c.Ref.Title, c.Score, c.Similarity)
						}
					}
				}
				if hit {
					found++
				} else if len(misses) < 8 {
					misses = append(misses, fmt.Sprintf("%q ← %q", e.Title, orig.Title))
				}
				if bad > 0 {
					withWrong++
					wrong += bad
				}
			}
		}
		t.Logf("%s (%d refs): %d synthetic re-uploads, original found %d (%.1f %%), with a wrong candidate %d (%.1f %%), %d wrong candidates",
			sc.name, len(sc.refs), variants, found, pct(found, variants), withWrong, pct(withWrong, variants), wrong)
		for _, m := range misses {
			t.Logf("  missed: %s", m)
		}
		if pct(found, variants) < 90 {
			t.Errorf("%s: recall %.1f %% below 90 %%", sc.name, pct(found, variants))
		}
	}

	// videos of other playlists as new entries of Anime: every candidate means a needless LLM request
	asked, entries := 0, 0
	var examples []string
	for _, r := range allRefs {
		if r.Origin == names[*anime] {
			continue
		}
		entries++
		cs := Prefilter(Entry{ID: r.YoutubeID + "x", Title: r.Title, Uploader: r.Uploader, Duration: r.Duration}, animeRefs)
		if len(cs) > 0 {
			asked++
			if len(examples) < 10 {
				examples = append(examples, fmt.Sprintf("%q ~ %q (%.2f)", r.Title, cs[0].Ref.Title, cs[0].Score))
			}
		}
	}
	t.Logf("other playlists against Anime: %d entries, %d (%.2f %%) would ask the LLM", entries, asked, pct(asked, entries))
	for _, e := range examples {
		t.Logf("  %s", e)
	}
	if pct(asked, entries) > 2 {
		t.Errorf("false positive rate %.2f %% above 2 %%", pct(asked, entries))
	}

	// every video against all other library videos (scope "all"): hits are true duplicates across playlists or
	// false positives; reported only
	asked = 0
	sameTitle := 0
	examples = examples[:0]
	for i, r := range allRefs {
		others := append(append([]*Ref(nil), allRefs[:i]...), allRefs[i+1:]...)
		cs := Prefilter(Entry{ID: "new", Title: r.Title, Uploader: r.Uploader, Duration: r.Duration}, others)
		if len(cs) > 0 {
			asked++
			if cs[0].Ref.title.text == r.title.text {
				sameTitle++
				continue
			}
			if len(examples) < 15 {
				examples = append(examples, fmt.Sprintf("%q [%s] ~ %q [%s] (%.2f)", r.Title, r.Origin, cs[0].Ref.Title, cs[0].Ref.Origin, cs[0].Score))
			}
		}
	}
	t.Logf("each video against all other library videos: %d of %d (%.2f %%) have candidates, %d of them with the same normalised title (likely the same video in two playlists); others:",
		asked, len(allRefs), pct(asked, len(allRefs)), sameTitle)
	for _, e := range examples {
		t.Logf("  %s", e)
	}
}

func pct(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return 100 * float64(a) / float64(b)
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

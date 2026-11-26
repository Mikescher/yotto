package dedup

import (
	"math"
	"slices"

	"yotto/models"
)

const (
	// DurationTolerance is the largest duration difference (seconds) of a candidate.
	DurationTolerance = 3.0
	// MaxCandidates per new entry go to the LLM.
	MaxCandidates = 3

	minSimilarity         = 0.50
	minSimilaritySameUp   = 0.40
	minSimilarityNoLength = 0.80
)

// Ref is an existing video a new entry is compared with: a library video or a video already in the task's archive.
type Ref struct {
	// VideoID is set for a library video.
	VideoID   models.VideoID
	YoutubeID string
	Title     string
	Uploader  string
	// Duration in seconds, 0 = unknown
	Duration   float64
	UploadDate string
	DescHead   string
	// Origin names where the video is: the library's playlist, or "Archive <task>".
	Origin string

	title    title
	uploader string
}

func NewRef(r Ref) *Ref {
	r.title = newTitle(r.Title)
	r.uploader = normUploader(r.Uploader)
	return &r
}

// Entry is a new entry of the YouTube playlist.
type Entry struct {
	ID       string
	Title    string
	Uploader string
	// Duration in seconds, 0 = unknown
	Duration   float64
	UploadDate string
	Source     string
}

// Candidate is a reference the prefilter considers a possible duplicate of an entry.
type Candidate struct {
	Ref        *Ref
	Score      float64
	Similarity float64
	// DurationDelta in seconds, -1 = a duration is unknown
	DurationDelta float64
	SameUploader  bool
}

// unavailableTitles are the placeholders YouTube and yt-dlp list for videos that cannot be seen.
var unavailableTitles = map[string]bool{
	"deleted video": true, "private video": true, "[deleted video]": true, "[private video]": true, "": true,
}

// Prefilter returns the best references (at most MaxCandidates, best first) that could be the same video as e:
// duration within DurationTolerance (a much more similar title when a duration is unknown), similar normalised title
// (less similar is enough for the same uploader), no conflicting episode or part numbers. References with the same
// YouTube id are skipped: the archive covers those.
func Prefilter(e Entry, refs []*Ref) []Candidate {
	if unavailableTitles[foldText(e.Title)] {
		return nil
	}
	et := newTitle(e.Title)
	eu := normUploader(e.Uploader)
	var res []Candidate
	for _, r := range refs {
		if r.YoutubeID != "" && r.YoutubeID == e.ID {
			continue
		}
		delta := -1.0
		if e.Duration > 0 && r.Duration > 0 {
			delta = math.Abs(e.Duration - r.Duration)
			if delta > DurationTolerance {
				continue
			}
		}
		if conflict(et, r.title) {
			continue
		}
		sim := similarity(et, r.title)
		same := eu != "" && eu == r.uploader
		switch {
		case delta < 0 && sim < minSimilarityNoLength:
			continue
		case same && sim < minSimilaritySameUp:
			continue
		case !same && sim < minSimilarity:
			continue
		}
		res = append(res, Candidate{Ref: r, Similarity: sim, DurationDelta: delta, SameUploader: same, Score: score(sim, delta, same)})
	}
	slices.SortStableFunc(res, func(a, b Candidate) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		}
		return 0
	})
	if len(res) > MaxCandidates {
		res = res[:MaxCandidates]
	}
	return res
}

// score weighs title similarity, duration closeness and uploader (0..1).
func score(sim float64, delta float64, same bool) float64 {
	dur := 0.5
	if delta >= 0 {
		dur = 1 - delta/(DurationTolerance+1)
	}
	up := 0.0
	if same {
		up = 1
	}
	return math.Round((0.65*sim+0.25*dur+0.10*up)*1000) / 1000
}

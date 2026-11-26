package views

import (
	"encoding/json"
	"fmt"
	"net/url"

	"yotto/db"
	"yotto/models"
)

type AdminDedupData struct {
	Playlist models.Playlist
	Config   *models.PlaylistDownload
	Counts   db.DedupCounts
	Rows     []DedupRow
	// Limit is the number of decisions shown at most.
	Limit int
	Flash string
	Error string
}

type DedupRow struct {
	models.DedupDecision
	TaskName string
	// Others are the further prefilter candidates besides the match.
	Others []models.DedupCandidateInfo
}

func NewDedupRow(d models.DedupDecision, taskName string) DedupRow {
	r := DedupRow{DedupDecision: d, TaskName: taskName}
	var cands []models.DedupCandidateInfo
	_ = json.Unmarshal([]byte(d.Candidates), &cands)
	for _, c := range cands {
		if c.Title == d.MatchTitle && (d.MatchVideoID == nil || c.VideoID == string(*d.MatchVideoID)) {
			continue
		}
		r.Others = append(r.Others, c)
	}
	return r
}

func youtubeWatch(id string) string {
	return "https://www.youtube.com/watch?v=" + url.QueryEscape(id)
}

// status is the chip of a decision: label, class, tooltip.
func (r DedupRow) status() (string, string, string) {
	switch {
	case r.Decision == models.DedupError:
		return "LLM-Fehler · geladen", "chip warn", "Das Sprachmodell hat nicht geantwortet; das Video wurde normal geladen."
	case r.Decision == models.DedupKeep:
		return "kein Duplikat", "chip ok", "Unter der Schwelle oder kein Duplikat laut Sprachmodell; das Video wurde normal geladen."
	case r.Overridden && r.RestoredAt == nil:
		return "freigegeben · wird geladen", "chip acc", "Der nächste Download-Lauf nimmt das Video aus dem Archive und lädt es."
	case r.Overridden:
		return "freigegeben", "chip", "Trotzdem heruntergeladen; Auto-Dedup überspringt dieses Video nie wieder."
	case r.DryRun:
		return "Dry-Run: wäre übersprungen", "chip warn", "Nur bewertet; das Archive wurde nicht geändert."
	case r.ArchivedAt != nil:
		return "übersprungen", "chip bad", "Ins Archive eingetragen; yt-dlp lädt das Video nicht."
	default:
		return "wird übersprungen", "chip bad", "Wird beim nächsten erfolgreichen Archive-Schreiben eingetragen."
	}
}

func (r DedupRow) canOverride() bool {
	return r.Decision == models.DedupDuplicate && !r.Overridden
}

func (r DedupRow) confidence() string {
	if r.LLMConfidence == nil {
		return ""
	}
	return fmt.Sprintf("%.0f %%", *r.LLMConfidence*100)
}

func (r DedupRow) duplicateLabel() string {
	switch {
	case r.LLMDuplicate == nil:
		return ""
	case *r.LLMDuplicate:
		return "Duplikat"
	default:
		return "kein Duplikat"
	}
}

func optDuration(d *float64) string {
	if d == nil || *d <= 0 {
		return ""
	}
	return FormatVideoDuration(*d)
}

func optDate(d *string) string {
	if d == nil {
		return ""
	}
	return FormatUploadDate(*d)
}

func dedupSourceLabel(s string) string {
	if s == models.DedupSourceAPI {
		return "API-Sync"
	}
	return "yt-dlp"
}

func dedupOverridePath(pid models.PlaylistID, id models.DedupDecisionID) string {
	return dedupPath(pid) + "/" + string(id) + "/override"
}

// metaLine joins the non-empty parts with " · ".
func metaLine(parts ...string) string {
	res := ""
	for _, p := range parts {
		if p == "" {
			continue
		}
		if res != "" {
			res += " · "
		}
		res += p
	}
	return res
}

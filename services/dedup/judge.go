package dedup

import (
	"context"
	"fmt"
	"strings"

	"yotto"
	"yotto/services/httpx"
	"yotto/services/llm"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// Verdict is the LLM's answer on one new entry.
type Verdict struct {
	Duplicate bool `json:"duplicate"`
	// Match is the 1-based number of the existing video it duplicates, 0 = none.
	Match      int     `json:"match"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
}

var verdictSchema = &llm.Schema{Name: "dedup_verdict", Schema: map[string]any{
	"type": "object",
	"properties": map[string]any{
		"duplicate":  map[string]any{"type": "boolean", "description": "true if the new video has the same content as one of the existing videos"},
		"match":      map[string]any{"type": "integer", "description": "number of the existing video it duplicates, 0 if none"},
		"confidence": map[string]any{"type": "number", "description": "0 to 1: how sure you are that your answer to duplicate is right"},
		"reason":     map[string]any{"type": "string", "description": "one or two sentences in German"},
	},
	"required":             []string{"duplicate", "match", "confidence", "reason"},
	"additionalProperties": false,
}}

const systemPrompt = `You check whether a new YouTube video is a re-upload of a video the user already has.
Same content means the same recording: the same episode, song version, clip or talk, possibly re-encoded, slightly cut,
in another resolution, with another title or by another uploader.
Different content: another episode or part, another song, another version (live vs. studio, TV size vs. full length,
remix, cover, dub vs. sub, extended cut), a reaction, compilation, parody, trailer or review.
Durations within a few seconds, matching episode numbers and the same subject are strong hints; similar series names alone are not.
When the facts do not decide it, answer duplicate=false with a low confidence.
Answer only with the requested JSON; write the reason in German.`

// maxDesc is how much of a description goes into the prompt.
const maxDesc = 300

// Prompt is the user message for entry e and its candidates.
func Prompt(e Entry, cands []Candidate) string {
	var b strings.Builder
	b.WriteString("New video:\n")
	writeVideo(&b, "", e.Title, e.Uploader, e.Duration, e.UploadDate, "")
	b.WriteString("\nExisting videos:\n")
	for i, c := range cands {
		fmt.Fprintf(&b, "%d.\n", i+1)
		writeVideo(&b, "   ", c.Ref.Title, c.Ref.Uploader, c.Ref.Duration, c.Ref.UploadDate, c.Ref.DescHead)
	}
	return b.String()
}

func writeVideo(b *strings.Builder, indent string, title, uploader string, dur float64, date string, desc string) {
	line := func(k, v string) {
		if v == "" {
			v = "(unknown)"
		}
		b.WriteString(indent + "- " + k + ": " + v + "\n")
	}
	line("title", title)
	line("uploader", uploader)
	d := ""
	if dur > 0 {
		d = fmt.Sprintf("%s (%.0f s)", clock(dur), dur)
	}
	line("duration", d)
	if len(date) == 8 {
		date = date[:4] + "-" + date[4:6] + "-" + date[6:]
	}
	line("upload date", date)
	desc = strings.Join(strings.Fields(desc), " ")
	if r := []rune(desc); len(r) > maxDesc {
		desc = string(r[:maxDesc]) + "…"
	}
	line("description start", desc)
}

func clock(sec float64) string {
	s := int(sec + 0.5)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// judge asks the LLM about entry e; prompt and answer go into the job log.
func (ev *evaluator) judge(ctx context.Context, e Entry, cands []Candidate) (Verdict, string, error) {
	if ev.client == nil && ev.err == nil {
		if ev.cfg.DedupConnectionID == nil {
			ev.err = exerr.New(yotto.ErrConfig, "Keine LLM-Verbindung gewählt.").Build()
		} else {
			ev.client, ev.err = ev.s.conns.LLM(ctx, *ev.cfg.DedupConnectionID)
		}
	}
	if ev.err != nil {
		return Verdict{}, "", ev.err
	}
	prompt := Prompt(e, cands)
	ev.r.Logf("LLM-Anfrage zu %s:\n%s", entryLabel(e), strings.TrimRight(prompt, "\n"))
	v, res, err := llm.CompleteJSON[Verdict](ctx, ev.client, llm.Request{System: systemPrompt, User: prompt, Schema: verdictSchema, MaxTokens: 2048})
	if err != nil {
		return Verdict{}, "", err
	}
	ev.r.Logf("LLM-Antwort (%s, %d+%d Tokens): %s", res.Model, res.PromptTokens, res.CompletionTokens, httpx.Shorten(res.Content, 2000))
	return v, res.Model, nil
}

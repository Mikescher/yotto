package download

import (
	"bytes"
	"slices"
	"strings"
)

// Archive is a yt-dlp download archive: one "<extractor> <video id>" line per video that is never downloaded again.
// The original content is kept byte for byte apart from removed lines; additions are appended.
type Archive struct {
	raw     []byte
	entries map[string]bool
	added   []string
	removed map[string]bool
}

// YouTubeEntry is the archive line of a YouTube video.
func YouTubeEntry(videoID string) string {
	return "youtube " + videoID
}

func ParseArchive(raw []byte) *Archive {
	a := &Archive{raw: bytes.Clone(raw), entries: map[string]bool{}, removed: map[string]bool{}}
	for _, l := range archiveLines(raw) {
		a.entries[l] = true
	}
	return a
}

func archiveLines(raw []byte) []string {
	var res []string
	for l := range strings.SplitSeq(string(raw), "\n") {
		if l = strings.TrimSpace(strings.TrimPrefix(l, "\uFEFF")); l != "" {
			res = append(res, l)
		}
	}
	return res
}

// Has reports whether entry ("youtube <id>") is in the archive.
func (a *Archive) Has(entry string) bool {
	return a.entries[entry]
}

// Add appends entry unless it is present; false if it was. Adding a removed original line undoes the removal.
func (a *Archive) Add(entry string) bool {
	entry = strings.TrimSpace(entry)
	if entry == "" || a.entries[entry] {
		return false
	}
	a.entries[entry] = true
	if a.removed[entry] {
		delete(a.removed, entry)
		return true
	}
	a.added = append(a.added, entry)
	return true
}

// Remove drops entry (every line of it); false if it is not present.
func (a *Archive) Remove(entry string) bool {
	entry = strings.TrimSpace(entry)
	if !a.entries[entry] {
		return false
	}
	delete(a.entries, entry)
	if i := slices.Index(a.added, entry); i >= 0 {
		a.added = slices.Delete(a.added, i, i+1)
		return true
	}
	a.removed[entry] = true
	return true
}

// Added are the entries appended since parsing.
func (a *Archive) Added() []string {
	return append([]string(nil), a.added...)
}

// Removed are the original entries removed since parsing.
func (a *Archive) Removed() []string {
	res := make([]string, 0, len(a.removed))
	for e := range a.removed {
		res = append(res, e)
	}
	slices.Sort(res)
	return res
}

// Changed reports whether Bytes differs from the parsed content.
func (a *Archive) Changed() bool {
	return len(a.added) > 0 || len(a.removed) > 0
}

func (a *Archive) Len() int {
	return len(a.entries)
}

// Bytes is the original content without removed lines, followed by the added entries, in the line ending of the
// original.
func (a *Archive) Bytes() []byte {
	nl := "\n"
	if bytes.Contains(a.raw, []byte("\r\n")) {
		nl = "\r\n"
	}
	raw := a.raw
	if len(a.removed) > 0 {
		var kept bytes.Buffer
		for l := range bytes.SplitAfterSeq(a.raw, []byte("\n")) {
			if !a.removed[strings.TrimSpace(strings.TrimPrefix(string(l), "\uFEFF"))] {
				kept.Write(l)
			}
		}
		raw = kept.Bytes()
	}
	var b bytes.Buffer
	b.Write(raw)
	if len(a.added) > 0 && len(raw) > 0 && raw[len(raw)-1] != '\n' {
		b.WriteString(nl)
	}
	for _, e := range a.added {
		b.WriteString(e)
		b.WriteString(nl)
	}
	return b.Bytes()
}

// Clone copies the archive with its additions.
func (a *Archive) Clone() *Archive {
	c := &Archive{raw: bytes.Clone(a.raw), entries: make(map[string]bool, len(a.entries)), added: append([]string(nil), a.added...), removed: map[string]bool{}}
	for k := range a.entries {
		c.entries[k] = true
	}
	for k := range a.removed {
		c.removed[k] = true
	}
	return c
}

// newEntries returns the lines of raw (yt-dlp's working copy after a run) that a does not contain, in file order.
func (a *Archive) newEntries(raw []byte) []string {
	var res []string
	seen := map[string]bool{}
	for _, l := range archiveLines(raw) {
		if !a.entries[l] && !seen[l] {
			seen[l] = true
			res = append(res, l)
		}
	}
	return res
}

// entryVideoID is the video id of an archive line ("youtube abc" → "abc").
func entryVideoID(entry string) string {
	_, id, ok := strings.Cut(entry, " ")
	if !ok {
		return entry
	}
	return strings.TrimSpace(id)
}

// YouTubeIDs are the video ids of the archive's YouTube entries.
func (a *Archive) YouTubeIDs() []string {
	var res []string
	for e := range a.entries {
		if ext, id, ok := strings.Cut(e, " "); ok && strings.EqualFold(ext, "youtube") {
			if id = strings.TrimSpace(id); id != "" {
				res = append(res, id)
			}
		}
	}
	slices.Sort(res)
	return res
}

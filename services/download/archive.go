package download

import (
	"bytes"
	"strings"
)

// Archive is a yt-dlp download archive: one "<extractor> <video id>" line per video that is never downloaded again.
// The original content is kept byte for byte; additions are appended.
type Archive struct {
	raw     []byte
	entries map[string]bool
	added   []string
}

// YouTubeEntry is the archive line of a YouTube video.
func YouTubeEntry(videoID string) string {
	return "youtube " + videoID
}

func ParseArchive(raw []byte) *Archive {
	a := &Archive{raw: bytes.Clone(raw), entries: map[string]bool{}}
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

// Add appends entry unless it is present; false if it was.
func (a *Archive) Add(entry string) bool {
	entry = strings.TrimSpace(entry)
	if entry == "" || a.entries[entry] {
		return false
	}
	a.entries[entry] = true
	a.added = append(a.added, entry)
	return true
}

// Added are the entries appended since parsing.
func (a *Archive) Added() []string {
	return append([]string(nil), a.added...)
}

func (a *Archive) Len() int {
	return len(a.entries)
}

// Bytes is the original content followed by the added entries, in the line ending of the original.
func (a *Archive) Bytes() []byte {
	nl := "\n"
	if bytes.Contains(a.raw, []byte("\r\n")) {
		nl = "\r\n"
	}
	var b bytes.Buffer
	b.Write(a.raw)
	if len(a.added) > 0 && len(a.raw) > 0 && a.raw[len(a.raw)-1] != '\n' {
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
	c := &Archive{raw: bytes.Clone(a.raw), entries: make(map[string]bool, len(a.entries)), added: append([]string(nil), a.added...)}
	for k := range a.entries {
		c.entries[k] = true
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

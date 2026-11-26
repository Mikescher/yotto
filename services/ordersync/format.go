// Package ordersync keeps the playlist order (order_entries) in the youtube-dl-viewer order-file format and exports it
// into the central order git repository.
package ordersync

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"

	"yotto/models"
)

const (
	// ExtractorFilename entries match the video file name, with or without extension.
	ExtractorFilename = "filename"
	// ExtractorFilepath entries hold the SHA-256 of the full legacy container path; yotto keeps but never matches them.
	ExtractorFilepath = "filepath"
)

// ws is the .NET \s class (Unicode white space), which the legacy regex relied on; RE2's \s is ASCII only.
const ws = `[\t\n\v\f\r \x{85}\p{Z}]`

// rexLine is OrderingList.REX_LINE of youtube-dl-viewer. RE2 uses leftmost-first matching like .NET, so the lazy
// id group ends at the same place.
var rexLine = regexp.MustCompile(`^(?P<extractor>[A-Za-z0-9_]+)` + ws + `+(?P<id>.+?)(?:` + ws + `+(?:\[(?P<date>[0-9\-: ]+)\]` + ws + `*)?(?://` + ws + `*(?P<comment>.*?)` + ws + `*)?)?` + ws + `*$`)

// Line is one parsed line of an order file.
type Line struct {
	Kind      models.OrderLineKind
	Extractor string
	ID        string
	Date      string
	Comment   string
	// Raw is the original text; nil for entries yotto added.
	Raw *string
}

// isTrivia is the legacy check for lines that are kept verbatim: blank, '#' or '//' comments.
func isTrivia(s string) bool {
	t := strings.TrimFunc(s, unicode.IsSpace)
	return t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "//")
}

// Format is the byte-level shape of an imported file that the lines do not carry. The zero value is what the old
// viewer wrote (File.WriteAllLines on Linux): no BOM, "\n" after every line.
type Format struct {
	BOM bool
	// EOL is the first line terminator of the file ("\r\n" or "\r"); "" means "\n".
	EOL        string
	NoFinalEOL bool
}

func (f Format) eol() string {
	if f.EOL == "" {
		return "\n"
	}
	return f.EOL
}

// DetectFormat records BOM, line terminator and final terminator of a file, so an unchanged order is exported as the
// same bytes. Mixed terminators are written with the first one.
func DetectFormat(text string) Format {
	var f Format
	if strings.HasPrefix(text, "\ufeff") {
		f.BOM = true
		text = text[len("\ufeff"):]
	}
	if i := strings.IndexAny(text, "\r\n"); i >= 0 && text[i] == '\r' {
		f.EOL = "\r"
		if i+1 < len(text) && text[i+1] == '\n' {
			f.EOL = "\r\n"
		}
	}
	f.NoFinalEOL = text != "" && !strings.HasSuffix(text, "\n") && !strings.HasSuffix(text, "\r")
	return f
}

// SplitLines splits like .NET File.ReadLines: \n, \r\n and \r end a line, a final terminator adds no empty line,
// a leading UTF-8 BOM is dropped.
func SplitLines(text string) []string {
	text = strings.TrimPrefix(text, "\ufeff")
	var res []string
	start := 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\n':
			res = append(res, text[start:i])
			start = i + 1
		case '\r':
			res = append(res, text[start:i])
			if i+1 < len(text) && text[i+1] == '\n' {
				i++
			}
			start = i + 1
		}
	}
	if start < len(text) {
		res = append(res, text[start:])
	}
	return res
}

// ParseLine classifies one line; lines the legacy regex rejects become error lines (written back as "#(ERR) …").
func ParseLine(s string) Line {
	raw := s
	if isTrivia(s) {
		return Line{Kind: models.OrderLineComment, Raw: &raw}
	}
	m := rexLine.FindStringSubmatch(s)
	if m == nil {
		return Line{Kind: models.OrderLineError, Raw: &raw}
	}
	return Line{
		Kind:      models.OrderLineEntry,
		Extractor: m[rexLine.SubexpIndex("extractor")],
		ID:        m[rexLine.SubexpIndex("id")],
		Date:      m[rexLine.SubexpIndex("date")],
		Comment:   m[rexLine.SubexpIndex("comment")],
		Raw:       &raw,
	}
}

func Parse(text string) []Line {
	src := SplitLines(text)
	res := make([]Line, 0, len(src))
	for _, s := range src {
		res = append(res, ParseLine(s))
	}
	return res
}

// Render writes the file like OrderingList.UpdateFile. As long as every entry still has its imported text the file is
// returned unchanged in the imported format f (the old viewer only rewrote it after appending); otherwise all entries
// are re-padded into columns, unparsable lines get the "#(ERR) " prefix and the file gets the legacy writer's format.
func Render(lines []Line, f Format) string {
	rewrite := false
	for _, l := range lines {
		if l.Kind == models.OrderLineEntry && l.Raw == nil {
			rewrite = true
			break
		}
	}

	var b strings.Builder
	if !rewrite {
		if f.BOM {
			b.WriteString("\ufeff")
		}
		for i, l := range lines {
			b.WriteString(deref(l.Raw))
			if i < len(lines)-1 || !f.NoFinalEOL {
				b.WriteString(f.eol())
			}
		}
		return b.String()
	}

	p1, p2, p3 := 0, 0, 0
	hasEntries := false
	for _, l := range lines {
		if l.Kind != models.OrderLineEntry {
			continue
		}
		hasEntries = true
		p1 = max(p1, utf16Len(l.Extractor))
		p2 = max(p2, utf16Len(l.ID))
		p3 = max(p3, utf16Len(l.Date))
	}
	if hasEntries {
		p3 += 2
	}
	for _, l := range lines {
		switch l.Kind {
		case models.OrderLineEntry:
			b.WriteString(entryLine(l, p1, p2, p3))
		case models.OrderLineError:
			b.WriteString("#(ERR) " + deref(l.Raw))
		default:
			b.WriteString(deref(l.Raw))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// entryLine is OrderEntry.AsLine: padded to UTF-16 lengths like .NET PadRight.
func entryLine(l Line, p1, p2, p3 int) string {
	r := padRight(l.Extractor, p1) + " " + padRight(l.ID, p2)
	if !isBlank(l.Date) {
		r += " " + padRight("["+l.Date+"]", p3)
	}
	if !isBlank(l.Comment) {
		r += "    // " + strings.NewReplacer("\r", "", "\n", "").Replace(l.Comment)
	}
	return r
}

func isBlank(s string) bool {
	return strings.TrimFunc(s, unicode.IsSpace) == ""
}

func padRight(s string, n int) string {
	if d := n - utf16Len(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

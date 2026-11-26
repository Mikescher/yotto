// Package tvc reads and writes the TVC playlist snapshots (<folder>/YYYY_MM_DD_HH_MM.json) in exactly the format of
// the legacy yt-playlist-dl script (Python pretty_format).
package tvc

import (
	"bytes"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"time"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

type Video struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// FileNameFormat is the local time of the sync, like `date +'%Y_%m_%d_%H_%M'` in the legacy script.
const FileNameFormat = "2006_01_02_15_04"

var rexFileName = regexp.MustCompile(`^\d{4}_\d{2}_\d{2}_\d{2}_\d{2}\.json$`)

func FileName(t time.Time) string {
	return t.Format(FileNameFormat) + ".json"
}

// IsFileName reports whether name is a snapshot name (YYYY_MM_DD_HH_MM.json).
func IsFileName(name string) bool {
	return rexFileName.MatchString(name)
}

// FileTime parses the time of a snapshot name in loc.
func FileTime(name string, loc *time.Location) (time.Time, bool) {
	if !IsFileName(name) {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(FileNameFormat, strings.TrimSuffix(name, ".json"), loc)
	return t, err == nil
}

// Latest picks the newest snapshot of a folder listing (names sort chronologically), "" if there is none.
func Latest(names []string) string {
	var res []string
	for _, n := range names {
		if IsFileName(n) {
			res = append(res, n)
		}
	}
	if len(res) == 0 {
		return ""
	}
	sort.Strings(res)
	return res[len(res)-1]
}

// Render writes the snapshot like yt-playlist-dl: only `\` and `"` are escaped, everything else (also control
// characters and non-ASCII) is written as is, every line ends with "\n". The script crashed on an empty list, so
// Render refuses one too.
func Render(videos []Video) ([]byte, error) {
	if len(videos) == 0 {
		return nil, exerr.New(yotto.ErrValidation, "a TVC snapshot needs at least one video").Build()
	}
	esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	var b bytes.Buffer
	b.WriteString("{\n   \"videos\": [\n")
	for i, v := range videos {
		b.WriteString(`      {"id": "`)
		b.WriteString(v.ID)
		b.WriteString(`",   "title": "`)
		b.WriteString(esc.Replace(v.Title))
		b.WriteString(`"}`)
		if i < len(videos)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("   ]\n}\n")
	return b.Bytes(), nil
}

// Parse reads a snapshot. Older files have CRLF line ends and some a "time" field; both are accepted.
func Parse(raw []byte) ([]Video, error) {
	var doc struct {
		Videos *[]Video `json:"videos"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")), &doc); err != nil {
		return nil, exerr.Wrap(err, "invalid TVC snapshot").WithType(yotto.ErrValidation).Build()
	}
	if doc.Videos == nil {
		return nil, exerr.New(yotto.ErrValidation, "TVC snapshot without videos list").Build()
	}
	return *doc.Videos, nil
}

// Same compares two snapshots like `diff --strip-trailing-cr` in the legacy script.
func Same(a []byte, b []byte) bool {
	return bytes.Equal(stripCR(a), stripCR(b))
}

func stripCR(b []byte) []byte {
	return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
}

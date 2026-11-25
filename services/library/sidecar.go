package library

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// longer descriptions are cut; the file itself stays untouched
const maxDescriptionBytes = 256 * 1024

// optString accepts a JSON string or number; anything else (null, objects, …) leaves it unset.
type optString struct{ V *string }

func (o *optString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || b[0] == 'n' {
		return nil
	}
	if b[0] == '"' {
		var s string
		if json.Unmarshal(b, &s) == nil {
			o.V = &s
		}
		return nil
	}
	if (b[0] >= '0' && b[0] <= '9') || b[0] == '-' {
		o.V = new(string(b))
	}
	return nil
}

// optFloat accepts a JSON number or a numeric string.
type optFloat struct{ V *float64 }

func (o *optFloat) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(bytes.TrimSpace(b)), `"`)
	if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		o.V = &f
	}
	return nil
}

func (o optFloat) Int() *int64 {
	if o.V == nil {
		return nil
	}
	return new(int64(math.Round(*o.V)))
}

// optStrings accepts an array of strings; other values are ignored.
type optStrings struct{ V []string }

func (o *optStrings) UnmarshalJSON(b []byte) error {
	var arr []any
	if json.Unmarshal(b, &arr) != nil {
		return nil
	}
	for _, v := range arr {
		if s, ok := v.(string); ok {
			o.V = append(o.V, s)
		}
	}
	return nil
}

// infoJSON holds the fields yotto keeps from a yt-dlp .info.json; the file itself stays on disk.
type infoJSON struct {
	ID           optString  `json:"id"`
	ExtractorKey optString  `json:"extractor_key"`
	Title        optString  `json:"title"`
	FullTitle    optString  `json:"fulltitle"`
	UploadDate   optString  `json:"upload_date"`
	Duration     optFloat   `json:"duration"`
	Uploader     optString  `json:"uploader"`
	Channel      optString  `json:"channel"`
	ChannelURL   optString  `json:"channel_url"`
	UploaderURL  optString  `json:"uploader_url"`
	WebpageURL   optString  `json:"webpage_url"`
	ViewCount    optFloat   `json:"view_count"`
	LikeCount    optFloat   `json:"like_count"`
	DislikeCount optFloat   `json:"dislike_count"`
	Width        optFloat   `json:"width"`
	Height       optFloat   `json:"height"`
	FPS          optFloat   `json:"fps"`
	VCodec       optString  `json:"vcodec"`
	ACodec       optString  `json:"acodec"`
	Categories   optStrings `json:"categories"`
	Tags         optStrings `json:"tags"`
}

// returns the parsed file and the sha256 of its bytes
func readInfoJSON(p string) (*infoJSON, string, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])

	var r infoJSON
	if err := json.Unmarshal(data, &r); err != nil {
		// hand-edited files contain trailing commas, which youtube-dl-viewer (Newtonsoft) accepted
		var r2 infoJSON
		if json.Unmarshal(stripTrailingCommas(data), &r2) != nil {
			return nil, hash, err
		}
		return &r2, hash, nil
	}
	return &r, hash, nil
}

// stripTrailingCommas removes commas directly before ']' or '}' outside of strings.
func stripTrailingCommas(data []byte) []byte {
	out := make([]byte, 0, len(data))
	inStr, esc := false, false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			out = append(out, c)
			continue
		}
		if c == '"' {
			inStr = true
		}
		if c == ',' {
			j := i + 1
			for j < len(data) && (data[j] == ' ' || data[j] == '\t' || data[j] == '\r' || data[j] == '\n') {
				j++
			}
			if j < len(data) && (data[j] == ']' || data[j] == '}') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// infoTOML is the hand-written override format used in curated folders (Anime, Kids).
type infoTOML struct {
	ID           *string
	Title        *string
	ExtractorKey *string
	UploadDate   *string
	Uploader     *string
	WebpageURL   *string
	Duration     *float64
	LikeCount    *int64
	DislikeCount *int64
	ViewCount    *int64
	Width        *int64
	Height       *int64
}

func readInfoTOML(p string) (*infoTOML, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := toml.Unmarshal(data, &m); err != nil {
		return nil, err
	}

	str := func(k string) *string {
		switch v := m[k].(type) {
		case string:
			return &v
		case int64:
			return new(strconv.FormatInt(v, 10))
		}
		return nil
	}
	flt := func(k string) *float64 {
		switch v := m[k].(type) {
		case int64:
			return new(float64(v))
		case float64:
			return &v
		case string:
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				return &f
			}
		}
		return nil
	}
	num := func(k string) *int64 {
		if f := flt(k); f != nil {
			return new(int64(math.Round(*f)))
		}
		return nil
	}

	return &infoTOML{
		ID:           str("id"),
		Title:        str("title"),
		ExtractorKey: str("extractor_key"),
		UploadDate:   str("upload_date"),
		Uploader:     str("uploader"),
		WebpageURL:   str("webpage_url"),
		Duration:     flt("duration"),
		LikeCount:    num("like_count"),
		DislikeCount: num("dislike_count"),
		ViewCount:    num("view_count"),
		Width:        num("width"),
		Height:       num("height"),
	}, nil
}

func readDescription(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxDescriptionBytes))
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(data), "�"), nil
}

func sidecarErr(kind string, name string, err error) string {
	return fmt.Sprintf("%s %s: %v", kind, name, err)
}

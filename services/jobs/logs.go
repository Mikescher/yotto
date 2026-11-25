package jobs

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"yotto"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// LogChunk is a piece of a job log, always ending at a line boundary.
type LogChunk struct {
	Text string `json:"text"`
	// Next is the offset to continue from.
	Next int64 `json:"next"`
	// Skipped: the log has more lines before Text that were left out.
	Skipped bool `json:"skipped"`
}

// ReadLog returns complete lines starting at offset, at most max bytes; offset < 0 returns the tail.
// A missing log file reads as empty.
func (s *Service) ReadLog(id models.JobID, offset int64, max int) (LogChunk, error) {
	f, err := os.Open(s.LogPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return LogChunk{Next: max64(offset, 0)}, nil
	}
	if err != nil {
		return LogChunk{}, exerr.Wrap(err, "failed to open job log").WithType(yotto.ErrFilesystem).Str("job", string(id)).Build()
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return LogChunk{}, exerr.Wrap(err, "failed to stat job log").WithType(yotto.ErrFilesystem).Build()
	}
	size := fi.Size()

	skipped := false
	if offset < 0 {
		offset = max64(size-int64(max), 0)
		skipped = offset > 0
	}
	if offset >= size {
		return LogChunk{Next: size}, nil
	}

	buf := make([]byte, min64(size-offset, int64(max)))
	n, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return LogChunk{}, exerr.Wrap(err, "failed to read job log").WithType(yotto.ErrFilesystem).Build()
	}
	buf = buf[:n]

	if skipped {
		// the tail starts mid-line: drop the partial first line
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
			offset += int64(i + 1)
		}
	}
	// a line still being written stays for the next read, unless it alone fills the chunk (the reader would never advance)
	end := bytes.LastIndexByte(buf, '\n')
	if end < 0 {
		if int64(len(buf)) < int64(max) || offset+int64(len(buf)) >= size {
			return LogChunk{Next: offset, Skipped: skipped}, nil
		}
		end = len(buf) - 1
	}
	buf = buf[:end+1]
	return LogChunk{Text: string(buf), Next: offset + int64(len(buf)), Skipped: skipped}, nil
}

// LogLine is a parsed job log line.
type LogLine struct {
	Time  string
	Level byte
	Text  string
}

// ParseLogLines splits log text into lines; lines not in the log format keep their text with level 0.
func ParseLogLines(text string) []LogLine {
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	res := make([]LogLine, 0, len(lines))
	for _, l := range lines {
		res = append(res, parseLogLine(l))
	}
	return res
}

func parseLogLine(l string) LogLine {
	n := len(LogTimeFormat)
	if len(l) >= n+3 && l[n] == ' ' && l[n+2] == ' ' {
		if _, err := time.Parse(LogTimeFormat, l[:n]); err == nil {
			return LogLine{Time: l[:n], Level: l[n+1], Text: l[n+3:]}
		}
	}
	return LogLine{Text: l}
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

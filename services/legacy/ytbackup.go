package legacy

import (
	"regexp"
	"strings"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// YtBackupTask is one task block of the yt-backup script (arr_name, arr_fn, arr_url, … appended together).
type YtBackupTask struct {
	Name string
	// Func is "dl_yt" (YouTube playlist) or "dl_gen" (any URL, not supported by yotto)
	Func       string
	PlaylistID string
	// Dir and Archive are paths in the Nextcloud (rclone remote "nextcloud:").
	Dir     string
	Archive string
	// Config is the shell variable of the config file without "$", e.g. "mkv".
	Config   string
	Template string
	Line     int
}

// only the arr_* appends are read; the rest of the script (proxy, credentials, …) is never looked at
var rexArrAppend = regexp.MustCompile(`^\s*arr_(name|fn|url|dir|arch|cfg|fmt)\+=\(\s*(?:'([^']*)'|"((?:[^"\\]|\\.)*)")\s*\)\s*$`)

func shellUnquote(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && strings.ContainsRune(`"\$`+"`", rune(s[i+1])) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// ParseYtBackup reads the task blocks of a yt-backup script; commented-out blocks are skipped.
func ParseYtBackup(text string) ([]YtBackupTask, error) {
	var res []YtBackupTask
	var cur *YtBackupTask
	for i, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		idx := rexArrAppend.FindStringSubmatchIndex(line)
		if idx == nil {
			continue
		}
		key := line[idx[2]:idx[3]]
		var v string
		if idx[4] >= 0 {
			v = line[idx[4]:idx[5]]
		} else {
			v = shellUnquote(line[idx[6]:idx[7]])
		}
		if key == "name" {
			res = append(res, YtBackupTask{Name: v, Line: i + 1})
			cur = &res[len(res)-1]
			continue
		}
		if cur == nil {
			return nil, exerr.New(yotto.ErrValidation, "arr_"+key+" before the first arr_name").Int("line", i+1).Build()
		}
		switch key {
		case "fn":
			cur.Func = v
		case "url":
			cur.PlaylistID = v
		case "dir":
			cur.Dir = v
		case "arch":
			cur.Archive = v
		case "cfg":
			cur.Config = strings.Trim(strings.TrimPrefix(v, "$"), "{}")
		case "fmt":
			cur.Template = v
		}
	}
	for _, t := range res {
		if t.Func == "" || t.PlaylistID == "" || t.Dir == "" || t.Archive == "" || t.Config == "" || t.Template == "" {
			return nil, exerr.New(yotto.ErrValidation, "incomplete task block "+t.Name).Int("line", t.Line).Build()
		}
	}
	return res, nil
}

// DefaultYtBackupPresets maps the config variables of yt-backup to the default presets.
var DefaultYtBackupPresets = map[string]string{"mkv": "mkv-best", "webm": "webm-best", "mp3": "mp3"}

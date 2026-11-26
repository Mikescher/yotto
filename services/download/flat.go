package download

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"yotto"
	"yotto/models"
	"yotto/services/jobs"
	"yotto/services/ytdlp"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// flatTimeout bounds a playlist listing; a listing of a few thousand entries takes well under a minute.
const flatTimeout = 10 * time.Minute

// FlatEntry is one entry of a playlist listing (yt-dlp --flat-playlist). Duration is in seconds, 0 = unknown.
type FlatEntry struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Duration float64 `json:"duration"`
	Channel  string  `json:"channel"`
	Uploader string  `json:"uploader"`
}

// Author is the channel name, else the uploader.
func (e FlatEntry) Author() string {
	if e.Channel != "" {
		return e.Channel
	}
	return e.Uploader
}

// FlatPlaylist lists the entries of the playlist's YouTube playlist without downloading, with the same binary,
// global options, proxy and cookies as a download; output lines are redacted before they reach the log.
func (s *Service) FlatPlaylist(ctx context.Context, r *jobs.Run, dir string, pl models.Playlist) ([]FlatEntry, error) {
	if pl.YoutubePlaylistID == nil || *pl.YoutubePlaylistID == "" {
		return nil, exerr.New(yotto.ErrConfig, "Die Playlist hat keine YouTube-Playlist.").Build()
	}
	set, err := s.ytdlp.Settings(ctx)
	if err != nil {
		return nil, err
	}
	args, err := ytdlp.BuildFlatArgs(ytdlp.FlatInput{Settings: set, CookiesFile: s.ytdlp.CookiesFile(), PlaylistID: *pl.YoutubePlaylistID})
	if err != nil {
		return nil, err
	}
	prog, err := s.ytdlp.Binary()
	if err != nil {
		return nil, err
	}
	r.LogCommand(prog, ytdlp.Redact(args))
	p := newOutputParser(ytdlp.Secrets(args), r.LogOutput, func(int, int, float64) {})
	defer s.ytdlp.UseBinary(prog)()
	res, err := cmdext.Runner(prog).
		Args(args).
		Context(ctx).
		KillProcessGroup().
		InheritEnv().
		Dir(dir).
		Timeout(flatTimeout).
		ListenStderr(p.line).
		Run()
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, cmdext.ErrCanceled):
		return nil, exerr.Wrap(err, "yt-dlp abgebrochen").WithType(yotto.ErrProcess).Build()
	case err != nil:
		return nil, exerr.Wrap(err, "yt-dlp ließ sich nicht starten").WithType(yotto.ErrProcess).Str("program", prog).Build()
	case res.CommandTimedOut:
		return nil, exerr.New(yotto.ErrProcess, "yt-dlp: Auflisten der Playlist dauerte zu lange").Build()
	}
	problems, _ := p.result()
	if kind, msg := failure(problems, res.ExitCode); kind != "" && kind != KindUnavailable {
		return nil, exerr.New(yotto.ErrExternal, s.explainCookies(kind, msg)).Str("kind", string(kind)).Build()
	}
	var out struct {
		Entries []*FlatEntry `json:"entries"`
	}
	// the document is the one line starting with "{"; anything else on stdout (plugin or wrapper output) is ignored
	doc := res.StdOut
	if i := strings.Index(doc, "\n{"); !strings.HasPrefix(doc, "{") && i >= 0 {
		doc = doc[i+1:]
	}
	if err := json.Unmarshal([]byte(doc), &out); err != nil {
		return nil, exerr.Wrap(err, "yt-dlp: Playlist-Liste ist kein JSON").WithType(yotto.ErrExternal).Int("exitCode", res.ExitCode).Build()
	}
	entries := make([]FlatEntry, 0, len(out.Entries))
	for _, e := range out.Entries {
		if e != nil && e.ID != "" {
			entries = append(entries, *e)
		}
	}
	r.Logf("yt-dlp: %d Einträge in der Playlist", len(entries))
	return entries, nil
}

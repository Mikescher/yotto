package media

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"yotto"
	"yotto/models"
	"yotto/services/jobs"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const (
	PoolTranscode        = "transcode"
	TypeTranscode        = "media.transcode"
	TypeTranscodeCleanup = "maintenance.transcode_cleanup"
)

// TranscodeParams: one job per playlist pre-transcodes the videos the browser cannot play directly (newest first);
// with VideoID only that video, also when it is playable or cached already (on demand).
type TranscodeParams struct {
	PlaylistID models.PlaylistID `json:"playlist,omitempty"`
	VideoID    models.VideoID    `json:"video,omitempty"`
	Retry      bool              `json:"retry,omitempty"`
}

func transcodeKey(p TranscodeParams) string {
	if p.VideoID != "" {
		return TypeTranscode + ":" + string(p.VideoID)
	}
	return TypeTranscode + ":" + string(p.PlaylistID)
}

func (s *Service) registerTranscodeJobs(j *jobs.Service) {
	j.RegisterPool(jobs.Pool{Name: PoolTranscode, Label: "Transcodes", DefaultParallelism: 1})

	s.transcodeJob = jobs.Register(j, jobs.Definition[TranscodeParams]{
		Type:  TypeTranscode,
		Label: "Transcodes erzeugen",
		Pool:  PoolTranscode,
		Describe: func(ctx context.Context, p TranscodeParams) (jobs.Meta, error) {
			if p.VideoID != "" {
				v, err := s.db.GetVideo(ctx, p.VideoID)
				if err != nil {
					return jobs.Meta{}, err
				}
				if v == nil {
					return jobs.Meta{}, exerr.New(yotto.ErrEntityNotFound, "video not found").Str("video", string(p.VideoID)).Build()
				}
				return jobs.Meta{Key: transcodeKey(p), Title: v.Title, PlaylistID: &v.PlaylistID, VideoID: &p.VideoID}, nil
			}
			pl, err := s.db.GetPlaylist(ctx, p.PlaylistID)
			if err != nil {
				return jobs.Meta{}, err
			}
			if pl == nil {
				return jobs.Meta{}, exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("playlist", string(p.PlaylistID)).Build()
			}
			return jobs.Meta{Key: transcodeKey(p), Title: pl.FullName(), PlaylistID: &p.PlaylistID}, nil
		},
		Run: s.runTranscode,
	})
	s.cleanupJob = jobs.Register(j, jobs.Definition[cacheMaintParams]{
		Type:        TypeTranscodeCleanup,
		Label:       "Transcode-Cache aufräumen",
		Pool:        jobs.PoolMaintenance,
		ManualStart: true,
		Describe: func(ctx context.Context, _ cacheMaintParams) (jobs.Meta, error) {
			return jobs.Meta{Key: TypeTranscodeCleanup, Title: "Transcode-Cache aufräumen"}, nil
		},
		Run: func(ctx context.Context, r *jobs.Run, _ cacheMaintParams) error {
			res, err := s.CleanupTranscodes(ctx, r, r.Events())
			if err != nil {
				return err
			}
			r.SetResult(fmt.Sprintf("%d veraltet, %d wegen Größenlimit gelöscht (%s)", res.Stale, res.Evicted, fmtBytes(res.Freed)))
			return nil
		},
	})
}

// EnqueueTranscodeCleanup queues deleting outdated transcodes and those above the size limit.
func (s *Service) EnqueueTranscodeCleanup(ctx context.Context, o jobs.Options) (models.Job, error) {
	j, _, err := s.cleanupJob.Enqueue(ctx, cacheMaintParams{}, o)
	return j, err
}

// transcodeRun reports per-file ffmpeg progress as progress of the whole run (weighted by duration).
type transcodeRun struct {
	*jobs.Run
	idx, n   int
	doneSec  float64
	totalSec float64
}

type transcodeLog interface {
	Log
	fileProgress(pos float64, duration float64)
}

func (t *transcodeRun) fileProgress(pos float64, duration float64) {
	if t.totalSec <= 0 {
		return
	}
	cur := min(max(pos, 0), duration)
	f := min((t.doneSec+cur)/t.totalSec, 1)
	t.SetProgress(&f, fmt.Sprintf("%d/%d · %s / %s", t.idx+1, t.n, fmtClock(cur), fmtClock(duration)))
}

func fmtClock(sec float64) string {
	s := int(sec)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

type transcodeStats struct {
	done, failed, skipped int
	bytes                 int64
	firstErr              error
}

func (s *Service) runTranscode(ctx context.Context, r *jobs.Run, p TranscodeParams) error {
	var states []*videoState
	force := false
	switch {
	case p.VideoID != "":
		v, err := s.db.GetVideo(ctx, p.VideoID)
		if err != nil {
			return err
		}
		if v == nil || v.MissingSince != nil {
			return jobs.Skip("Video nicht mehr vorhanden")
		}
		lib, err := s.db.GetPlaylistLibrary(ctx, v.PlaylistID)
		if err != nil {
			return err
		}
		if lib == nil || !lib.Enabled {
			return jobs.Skip("Bibliothek nicht aktiv")
		}
		probe, err := s.db.GetVideoProbe(ctx, v.ID)
		if err != nil {
			return err
		}
		states = []*videoState{{src: sourceOf(*v, lib.Path), probe: probe, loadEntries: true}}
		force = true
	default:
		lib, err := s.db.GetPlaylistLibrary(ctx, p.PlaylistID)
		if err != nil {
			return err
		}
		if lib == nil || !lib.Enabled {
			return jobs.Skip("Bibliothek nicht aktiv")
		}
		if states, err = s.loadStates(ctx, p.PlaylistID, lib.Path, models.CacheKindTranscode); err != nil {
			return err
		}
	}
	if err := s.checkTools(); err != nil {
		return err
	}
	ts, err := s.TranscodeSettings(ctx)
	if err != nil {
		return err
	}
	prof := ts.Build()
	if _, err := s.CleanupTranscodes(ctx, r, r.Events()); err != nil {
		return err
	}

	// probes first: duration and codecs decide what needs a transcode
	var probeStats Stats
	for _, st := range states {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if st.needProbe(Want{}) {
			s.stepProbeThumb(ctx, r, r.Events(), st, Want{}, &probeStats)
		}
	}

	var cands []*videoState
	compatible := 0
	for _, st := range states {
		switch {
		case force:
			cands = append(cands, st)
		case st.probe == nil || st.probe.Error != nil:
		case WebCompatible(st.src.RelPath, st.probe):
			compatible++
		default:
			cands = append(cands, st)
		}
	}
	// the cache stores transcodes under the file hash
	hs := s.hashStates(ctx, r, cands, nil)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := s.reloadEntries(ctx, cands, models.CacheKindTranscode); err != nil {
		return err
	}
	var todo []*videoState
	for _, st := range cands {
		switch {
		case st.src.Hash == "":
		case force:
			todo = append(todo, st)
		case UsableTranscode(st.entries, prof) != nil:
		case transcodeFailed(st.entries, prof) && !p.Retry:
		default:
			todo = append(todo, st)
		}
	}
	// newest downloads first: when the cache is full, they are the ones worth keeping
	slices.SortStableFunc(todo, func(a, b *videoState) int { return b.src.MTime.Compare(a.src.MTime) })

	tr := &transcodeRun{Run: r, n: len(todo)}
	for _, st := range todo {
		tr.totalSec += effectiveDuration(st.src, st.probe)
	}
	r.Logf("%d Videos, %d brauchen einen Transcode (Profil %s, %d direkt abspielbar, Limit %d GB%s)",
		len(states), len(todo), prof.Variant, compatible, ts.CacheLimitGB, retryText(Want{Retry: p.Retry}))
	r.Progress(0, int64(len(todo)))

	stats := transcodeStats{failed: hs.Failed, firstErr: hs.firstErr}
	for i, st := range todo {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		tr.idx = i
		dur := effectiveDuration(st.src, st.probe)
		n, err := s.transcodeStep(ctx, tr, r.Events(), st.src, prof, ts.CacheLimitGB, dur)
		tr.doneSec += dur
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, errSourceChanged):
			continue
		case errors.Is(err, errCacheFull):
			stats.skipped = len(todo) - i
			r.Warnf("Transcode-Cache voll (%d GB): %d Videos übersprungen; neuere Transcodes werden nicht für ältere Videos verdrängt", ts.CacheLimitGB, stats.skipped)
		case err != nil:
			r.Errorf("Transcode fehlgeschlagen: %s: %s", st.src.Title, ErrorText(err))
			stats.failed++
			if stats.firstErr == nil {
				stats.firstErr = err
			}
			continue
		default:
			stats.done++
			stats.bytes += n
			continue
		}
		break
	}
	r.SetResult(stats.summary())
	if stats.failed > 0 && stats.done == 0 && stats.skipped == 0 {
		return exerr.Wrap(stats.firstErr, fmt.Sprintf("%d of %d failed", stats.failed, stats.failed)).WithType(yotto.ErrProcess).Build()
	}
	return nil
}

func (st transcodeStats) summary() string {
	var parts []string
	switch {
	case st.done == 1:
		parts = append(parts, "1 Transcode ("+fmtBytes(st.bytes)+")")
	case st.done > 1:
		parts = append(parts, fmt.Sprintf("%d Transcodes (%s)", st.done, fmtBytes(st.bytes)))
	}
	if st.failed > 0 {
		parts = append(parts, fmt.Sprintf("%d Fehler", st.failed))
	}
	if st.skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d übersprungen (Cache voll)", st.skipped))
	}
	if len(parts) == 0 {
		return "nichts zu tun"
	}
	return strings.Join(parts, ", ")
}

// EnqueueTranscodes queues pre-transcoding for a playlist.
func (s *Service) EnqueueTranscodes(ctx context.Context, pid models.PlaylistID, retry bool, o jobs.Options) (models.Job, error) {
	j, _, err := s.transcodeJob.Enqueue(ctx, TranscodeParams{PlaylistID: pid, Retry: retry}, o)
	return j, err
}

// EnqueueVideoTranscode queues a transcode of one video into the cache (replacing an existing one).
func (s *Service) EnqueueVideoTranscode(ctx context.Context, id models.VideoID, o jobs.Options) (models.Job, error) {
	j, _, err := s.transcodeJob.Enqueue(ctx, TranscodeParams{VideoID: id}, o)
	return j, err
}

// TranscodeJobActive reports whether a transcode of the video (alone) is queued or running.
func (s *Service) TranscodeJobActive(ctx context.Context, id models.VideoID) (bool, error) {
	keys, err := s.jobs.ActiveKeys(ctx, TypeTranscode)
	if err != nil {
		return false, err
	}
	_, ok := keys[transcodeKey(TranscodeParams{VideoID: id})]
	return ok, nil
}

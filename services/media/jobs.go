package media

import (
	"context"
	"fmt"
	"strings"

	"yotto"
	"yotto/models"
	"yotto/services/jobs"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const (
	PoolMedia = "media"

	TypePlaylist = "media.playlist"
	TypeVideo    = "media.video"
	TypeAll      = "media.generate_all"

	scheduleAll    = "media.generate_all"
	defaultAllCron = "30 */6 * * *"
)

// PlaylistParams: one job per playlist generates what is missing for all its videos, so the change log gets one
// summary per kind instead of an event per video. All ignores the pregeneration switches (manual "Erzeugen").
type PlaylistParams struct {
	PlaylistID models.PlaylistID `json:"playlist"`
	All        bool              `json:"all,omitempty"`
	Retry      bool              `json:"retry,omitempty"`
}

// VideoParams: on-demand generation for one video; Force regenerates what exists.
type VideoParams struct {
	VideoID models.VideoID `json:"video"`
	Force   bool           `json:"force,omitempty"`
}

type AllParams struct{}

func playlistKey(pid models.PlaylistID) string { return TypePlaylist + ":" + string(pid) }
func videoKey(id models.VideoID) string        { return TypeVideo + ":" + string(id) }

func (s *Service) registerJobs(j *jobs.Service) {
	j.RegisterPool(jobs.Pool{Name: PoolMedia, Label: "Thumbnails & Previews", DefaultParallelism: 1})

	s.playlistJob = jobs.Register(j, jobs.Definition[PlaylistParams]{
		Type:  TypePlaylist,
		Label: "Medien erzeugen",
		Pool:  PoolMedia,
		Describe: func(ctx context.Context, p PlaylistParams) (jobs.Meta, error) {
			pl, err := s.db.GetPlaylist(ctx, p.PlaylistID)
			if err != nil {
				return jobs.Meta{}, err
			}
			if pl == nil {
				return jobs.Meta{}, exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("playlist", string(p.PlaylistID)).Build()
			}
			return jobs.Meta{Key: playlistKey(p.PlaylistID), Title: pl.FullName(), PlaylistID: &p.PlaylistID}, nil
		},
		Run:          s.runPlaylist,
		ReportStatus: true,
	})

	s.videoJob = jobs.Register(j, jobs.Definition[VideoParams]{
		Type:  TypeVideo,
		Label: "Medien eines Videos",
		Pool:  PoolMedia,
		Describe: func(ctx context.Context, p VideoParams) (jobs.Meta, error) {
			v, err := s.db.GetVideo(ctx, p.VideoID)
			if err != nil {
				return jobs.Meta{}, err
			}
			if v == nil {
				return jobs.Meta{}, exerr.New(yotto.ErrEntityNotFound, "video not found").Str("video", string(p.VideoID)).Build()
			}
			return jobs.Meta{Key: videoKey(p.VideoID), Title: v.Title, PlaylistID: &v.PlaylistID, VideoID: &p.VideoID}, nil
		},
		Run: s.runVideo,
	})

	s.allJob = jobs.Register(j, jobs.Definition[AllParams]{
		Type:        TypeAll,
		Label:       "Fehlende Medien erzeugen",
		Pool:        jobs.PoolMaintenance,
		ManualStart: true,
		Describe: func(ctx context.Context, _ AllParams) (jobs.Meta, error) {
			return jobs.Meta{Key: TypeAll, Title: "Alle Bibliotheken"}, nil
		},
		Run: func(ctx context.Context, r *jobs.Run, _ AllParams) error {
			n, err := s.EnqueueAll(ctx, jobs.Options{Parent: r})
			if err != nil {
				return err
			}
			r.Logf("%d Playlists eingereiht", n)
			r.SetResult(fmt.Sprintf("%d Playlists eingereiht", n))
			return nil
		},
	})

	j.DeclareSchedule(scheduleAll, TypeAll, AllParams{}, defaultAllCron, nil)
}

// loadStates reads the present videos of a playlist with their probe and cache entries of the given kinds.
func (s *Service) loadStates(ctx context.Context, pid models.PlaylistID, root string, kinds ...models.CacheKind) ([]*videoState, error) {
	vids, err := s.db.ListVideos(ctx, pid)
	if err != nil {
		return nil, err
	}
	probes, err := s.db.ListVideoProbes(ctx, pid)
	if err != nil {
		return nil, err
	}
	entries, err := s.db.ListPlaylistCacheEntries(ctx, pid, kinds)
	if err != nil {
		return nil, err
	}
	byProbe := make(map[models.VideoID]*models.VideoProbe, len(probes))
	for i := range probes {
		byProbe[probes[i].VideoID] = &probes[i]
	}
	byEntry := map[models.VideoID][]models.CacheEntry{}
	for _, e := range entries {
		byEntry[e.VideoID] = append(byEntry[e.VideoID], e)
	}
	res := make([]*videoState, 0, len(vids))
	for _, v := range vids {
		if v.MissingSince != nil {
			continue
		}
		res = append(res, &videoState{src: sourceOf(v, root), probe: byProbe[v.ID], entries: byEntry[v.ID]})
	}
	return res, nil
}

// runPlaylist probes, then makes thumbnails for all videos, then previews (thumbnails first: they are what the
// library shows). Only a run in which every attempt failed counts as failed job; single failures are stored per video.
func (s *Service) runPlaylist(ctx context.Context, r *jobs.Run, p PlaylistParams) error {
	pl, err := s.db.GetPlaylist(ctx, p.PlaylistID)
	if err != nil {
		return err
	}
	if pl == nil {
		return jobs.Skip("Playlist existiert nicht mehr")
	}
	lib, err := s.db.GetPlaylistLibrary(ctx, p.PlaylistID)
	if err != nil {
		return err
	}
	if lib == nil || !lib.Enabled {
		return jobs.Skip("Bibliothek nicht aktiv")
	}
	if err := s.checkTools(); err != nil {
		return err
	}

	w := Want{Thumb: p.All || lib.PregenThumbs, Preview: p.All || lib.PregenPreviews, Retry: p.Retry}
	states, err := s.loadStates(ctx, p.PlaylistID, lib.Path, models.CacheKindThumb, models.CacheKindPreview)
	if err != nil {
		return err
	}

	var first, second []*videoState
	for _, st := range states {
		if st.needProbe(w) || st.needThumb(w) {
			first = append(first, st)
		}
		if st.needPreview(w) {
			second = append(second, st)
		}
	}
	total := int64(len(first) + len(second))
	r.Logf("%s: %d Videos, %d brauchen Probe/Thumbnail, %d eine Preview (Thumbnails %s, Previews %s%s)",
		pl.FullName(), len(states), len(first), len(second), onOff(w.Thumb), onOff(w.Preview), retryText(w))
	r.Progress(0, total)

	var stats Stats
	b := r.Events()
	done := int64(0)
	for _, st := range first {
		if ctx.Err() != nil {
			break
		}
		s.stepProbeThumb(ctx, r, b, st, w, &stats)
		done++
		r.Progress(done, total)
	}
	for _, st := range second {
		if ctx.Err() != nil {
			break
		}
		s.stepPreview(ctx, r, b, st, w, &stats)
		done++
		r.Progress(done, total)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r.SetResult(stats.Summary())
	s.afterThumbs(ctx, r, p.PlaylistID, stats)
	// transcodes come last and run in their own pool: they take minutes per video
	if lib.PregenTranscodes {
		if _, err := s.EnqueueTranscodes(ctx, p.PlaylistID, p.Retry, jobs.Options{Parent: r}); err != nil {
			return err
		}
		r.Logf("Transcodes eingereiht")
	}
	return stats.err()
}

func (st Stats) err() error {
	if st.Failed == 0 || st.Probes+st.Thumbs+st.Previews > 0 {
		return nil
	}
	return exerr.Wrap(st.firstErr, fmt.Sprintf("%d of %d failed", st.Failed, st.Failed)).WithType(yotto.ErrProcess).Build()
}

func (s *Service) runVideo(ctx context.Context, r *jobs.Run, p VideoParams) error {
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
	if err := s.checkTools(); err != nil {
		return err
	}
	probe, err := s.db.GetVideoProbe(ctx, v.ID)
	if err != nil {
		return err
	}
	entries, err := s.db.ListCacheEntries(ctx, v.ID)
	if err != nil {
		return err
	}
	st := &videoState{src: sourceOf(*v, lib.Path), probe: probe, entries: entries}
	w := Want{Thumb: true, Preview: true, Retry: true, Force: p.Force}

	var stats Stats
	s.stepProbeThumb(ctx, r, r.Events(), st, w, &stats)
	if ctx.Err() == nil {
		s.stepPreview(ctx, r, r.Events(), st, w, &stats)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r.SetResult(stats.Summary())
	s.afterThumbs(ctx, r, v.PlaylistID, stats)
	return stats.err()
}

func (s *Service) afterThumbs(ctx context.Context, r *jobs.Run, pid models.PlaylistID, stats Stats) {
	if s.AfterThumbs == nil || stats.Thumbs == 0 {
		return
	}
	if err := s.AfterThumbs(ctx, r, pid); err != nil {
		r.Warnf("Nach den Thumbnails: %s", ErrorText(err))
	}
}

func onOff(b bool) string {
	if b {
		return "an"
	}
	return "aus"
}

func retryText(w Want) string {
	if w.Retry {
		return ", Fehler neu versuchen"
	}
	return ""
}

// EnqueuePlaylist queues generation for one playlist; all ignores the pregeneration switches, retry redoes failures.
func (s *Service) EnqueuePlaylist(ctx context.Context, pid models.PlaylistID, all bool, retry bool, o jobs.Options) (models.Job, error) {
	j, _, err := s.playlistJob.Enqueue(ctx, PlaylistParams{PlaylistID: pid, All: all, Retry: retry}, o)
	return j, err
}

// EnqueueVideo queues generation for one video (missing kinds, or everything with force).
func (s *Service) EnqueueVideo(ctx context.Context, id models.VideoID, force bool, o jobs.Options) (models.Job, error) {
	j, _, err := s.videoJob.Enqueue(ctx, VideoParams{VideoID: id, Force: force}, o)
	return j, err
}

// EnqueueAll queues a playlist job for every active library and returns their number.
func (s *Service) EnqueueAll(ctx context.Context, o jobs.Options) (int, error) {
	libs, err := s.db.ListPlaylistLibraries(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, l := range libs {
		if !l.Enabled {
			continue
		}
		if _, err := s.EnqueuePlaylist(ctx, l.PlaylistID, false, false, o); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// AfterScan queues generation for a playlist whose scan found new or changed videos.
func (s *Service) AfterScan(ctx context.Context, r *jobs.Run, pid models.PlaylistID) error {
	_, err := s.EnqueuePlaylist(ctx, pid, false, false, jobs.Options{Trigger: models.JobTriggerSystem, Parent: r})
	return err
}

// ActivePlaylists maps playlists with a queued or running generation job to "queued" or "running".
func (s *Service) ActivePlaylists(ctx context.Context) (map[models.PlaylistID]string, error) {
	keys, err := s.jobs.ActiveKeys(ctx, TypePlaylist)
	if err != nil {
		return nil, err
	}
	res := make(map[models.PlaylistID]string, len(keys))
	for k, st := range keys {
		if pid, ok := strings.CutPrefix(k, TypePlaylist+":"); ok {
			res[models.PlaylistID(pid)] = string(st)
		}
	}
	return res, nil
}

// VideoJobActive reports whether a generation job for the video is queued or running.
func (s *Service) VideoJobActive(ctx context.Context, id models.VideoID) (bool, error) {
	keys, err := s.jobs.ActiveKeys(ctx, TypeVideo)
	if err != nil {
		return false, err
	}
	_, ok := keys[videoKey(id)]
	return ok, nil
}

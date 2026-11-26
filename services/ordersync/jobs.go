package ordersync

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"yotto"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/jobs"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const (
	PoolOrder    = "order"
	TypePush     = "order.push"
	schedulePush = "order.push"
	// the scan hook queues pushes after appending; the schedule catches failed or skipped runs
	defaultPushCron = "30 4 * * *"
)

// PushParams selects one playlist; empty = every playlist with an enabled order module.
type PushParams struct {
	PlaylistID models.PlaylistID `json:"playlist,omitempty"`
}

func (s *Service) registerJobs(j *jobs.Service) {
	j.RegisterPool(jobs.Pool{Name: PoolOrder, Label: "Order-Export", DefaultParallelism: 1})
	s.pushJob = jobs.Register(j, jobs.Definition[PushParams]{
		Type:        TypePush,
		Label:       "Order committen",
		Pool:        PoolOrder,
		ManualStart: true,
		Describe: func(ctx context.Context, p PushParams) (jobs.Meta, error) {
			if p.PlaylistID == "" {
				return jobs.Meta{Key: TypePush, Title: "Alle Playlists"}, nil
			}
			pl, err := s.db.GetPlaylist(ctx, p.PlaylistID)
			if err != nil {
				return jobs.Meta{}, err
			}
			if pl == nil {
				return jobs.Meta{}, exerr.New(yotto.ErrEntityNotFound, "playlist not found").Str("playlist", string(p.PlaylistID)).Build()
			}
			return jobs.Meta{Key: TypePush + ":" + string(p.PlaylistID), Title: pl.FullName(), PlaylistID: &p.PlaylistID}, nil
		},
		Run: s.runPushJob,
	})
	j.DeclareSchedule(schedulePush, TypePush, PushParams{}, defaultPushCron, nil)
}

// EnqueuePush queues the export of one playlist ("" = all).
func (s *Service) EnqueuePush(ctx context.Context, pid models.PlaylistID, o jobs.Options) (models.Job, error) {
	j, _, err := s.pushJob.Enqueue(ctx, PushParams{PlaylistID: pid}, o)
	return j, err
}

// RepoConfig reads the repository settings. M4 replaces this with the referenced Git connection.
func (s *Service) RepoConfig(ctx context.Context) (RepoConfig, error) {
	var cfg RepoConfig
	for _, f := range []struct {
		key models.SettingKey
		dst *string
	}{{models.SettingOrderRemote, &cfg.Remote}, {models.SettingOrderBranch, &cfg.Branch}, {models.SettingOrderSSHKey, &cfg.SSHKey}} {
		v, _, err := s.db.GetSetting(ctx, f.key)
		if err != nil {
			return cfg, err
		}
		*f.dst = strings.TrimSpace(v)
	}
	if cfg.Branch == "" {
		cfg.Branch = DefaultBranch
	}
	return cfg, nil
}

type pushTarget struct {
	PlaylistID models.PlaylistID
	Name       string
	Filename   string
}

type pushResult struct {
	pushTarget
	Changed bool
	Added   int
	Removed int
	Commit  string
}

func (s *Service) pushTargets(ctx context.Context, only models.PlaylistID) ([]pushTarget, error) {
	orders, err := s.db.ListPlaylistOrders(ctx)
	if err != nil {
		return nil, err
	}
	var res []pushTarget
	for _, o := range orders {
		if !o.Enabled || o.Filename == "" || (only != "" && o.PlaylistID != only) {
			continue
		}
		pl, err := s.db.GetPlaylist(ctx, o.PlaylistID)
		if err != nil {
			return nil, err
		}
		if pl == nil {
			continue
		}
		res = append(res, pushTarget{PlaylistID: o.PlaylistID, Name: pl.FullName(), Filename: o.Filename})
	}
	return res, nil
}

func (s *Service) runPushJob(ctx context.Context, r *jobs.Run, p PushParams) error {
	targets, err := s.pushTargets(ctx, p.PlaylistID)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return jobs.Skip("keine Playlist mit aktivem Order-Export")
	}
	cfg, err := s.RepoConfig(ctx)
	if err != nil {
		return err
	}
	dry := r.DryRun(ctx)
	start := time.Now()

	results, err := s.push(ctx, r, cfg, targets, dry)
	if err != nil {
		text := jobs.ErrorText(err)
		for _, t := range targets {
			if derr := s.db.SetOrderError(context.WithoutCancel(ctx), t.PlaylistID, text); derr != nil {
				r.Warnf("Fehlerstatus nicht gespeichert: %s", jobs.ErrorText(derr))
			}
		}
		return err
	}

	var parts []string
	for _, res := range results {
		switch {
		case !res.Changed:
			if err := s.db.SetOrderSynced(ctx, res.PlaylistID, start, nil); err != nil {
				return err
			}
		case dry:
			parts = append(parts, fmt.Sprintf("%s (+%d/-%d, Dry-Run)", res.Filename, res.Added, res.Removed))
		default:
			if err := s.db.SetOrderSynced(ctx, res.PlaylistID, start, &res.Commit); err != nil {
				return err
			}
			if err := s.events.Write(ctx, events.Entry{
				Type:       models.EventOrderCommitted,
				Text:       fmt.Sprintf("Order committed: %s (+%d/-%d)", res.Filename, res.Added, res.Removed),
				PlaylistID: new(string(res.PlaylistID)),
				Details:    map[string]any{"file": res.Filename, "added": res.Added, "removed": res.Removed, "commit": res.Commit, "remote": cfg.Remote, "branch": cfg.Branch},
			}); err != nil {
				return err
			}
			parts = append(parts, fmt.Sprintf("%s (+%d/-%d)", res.Filename, res.Added, res.Removed))
		}
	}
	if len(parts) == 0 {
		r.SetResult("keine Änderungen")
	} else {
		r.SetResult(strings.Join(parts, ", "))
	}
	return nil
}

// push renders the targets into the working copy, commits each changed file and pushes. A rebase conflict or a
// rejected push is retried once from the fresh remote state; the database is the source of the file content.
// In dry-run it only logs what it would commit.
func (s *Service) push(ctx context.Context, cmd commander, cfg RepoConfig, targets []pushTarget, dry bool) ([]pushResult, error) {
	if cfg.Remote == "" {
		return nil, exerr.New(yotto.ErrConfig, "order repository not configured (Einstellungen → Order-Repository)").Build()
	}
	if err := ValidateRemote(cfg.Remote); err != nil {
		return nil, err
	}
	if err := ValidateBranch(cfg.Branch); err != nil {
		return nil, err
	}

	s.gitMu.Lock()
	defer s.gitMu.Unlock()

	repo, err := newGitRepo(cmd, s.gitDir, cfg)
	if err != nil {
		return nil, err
	}

	const attempts = 2
	for attempt := 1; ; attempt++ {
		hasRemote, err := repo.prepare(ctx)
		if err != nil {
			return nil, err
		}
		results := make([]pushResult, 0, len(targets))
		commits := 0
		for _, t := range targets {
			res, err := s.writeTarget(ctx, cmd, repo, t, dry)
			if err != nil {
				return nil, err
			}
			if res.Changed && !dry {
				commits++
			}
			results = append(results, res)
		}
		if commits == 0 {
			return results, nil
		}

		err = repo.push(ctx, hasRemote)
		if err == nil {
			hashes, err := repo.headCommits(ctx, commits)
			if err != nil {
				return nil, err
			}
			i := 0
			for k := range results {
				if results[k].Changed && i < len(hashes) {
					results[k].Commit = hashes[i]
					i++
				}
			}
			cmd.Logf("Gepusht nach %s (%s)", cfg.Remote, cfg.Branch)
			return results, nil
		}
		if attempt >= attempts || ctx.Err() != nil {
			return nil, err
		}
		if errors.Is(err, errRebaseConflict) {
			cmd.Warnf("Konflikt beim pull --rebase: Remote-Stand wird übernommen und die Dateien werden neu geschrieben")
		} else {
			cmd.Warnf("Push fehlgeschlagen (%s), neuer Versuch auf aktuellem Remote-Stand", jobs.ErrorText(err))
		}
	}
}

func (s *Service) writeTarget(ctx context.Context, cmd commander, repo *gitRepo, t pushTarget, dry bool) (pushResult, error) {
	res := pushResult{pushTarget: t}
	content, err := s.Export(ctx, t.PlaylistID)
	if err != nil {
		return res, err
	}
	old, exists, err := repo.readFile(t.Filename)
	if err != nil {
		return res, err
	}
	if exists && old == content {
		cmd.Logf("%s: unverändert", t.Filename)
		return res, nil
	}
	res.Changed = true
	res.Added, res.Removed = lineDiff(old, content)
	msg := fmt.Sprintf("yotto: %s (+%d/-%d)", t.Name, res.Added, res.Removed)
	if dry {
		cmd.Logf("Dry-Run: würde %s schreiben und committen: %q", t.Filename, msg)
		return res, nil
	}
	if res.Commit, err = repo.commitFile(ctx, t.Filename, content, msg); err != nil {
		return res, err
	}
	cmd.Logf("%s: committet (+%d/-%d)", t.Filename, res.Added, res.Removed)
	return res, nil
}

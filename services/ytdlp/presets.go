package ytdlp

import (
	"context"
	"regexp"
	"strings"

	"yotto"
	"yotto/models"
	"yotto/services/events"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// DefaultPresets are the configurations of yt-backup without its --cookies line (the cookie file is global).
var DefaultPresets = []PresetInput{
	{
		Name:        "mkv-best",
		Description: "Beste Video- und Audiospur als MKV, mit Beschreibung, info.json, Thumbnail und allen Untertiteln",
		Args:        "--format \"bestvideo+bestaudio/best\"\n--write-description\n--write-info-json\n--write-thumbnail\n--all-subs\n--recode-video mkv",
	},
	{
		Name:        "webm-best",
		Description: "Beste Video- und Audiospur als WebM, mit Beschreibung, info.json, Thumbnail und allen Untertiteln",
		Args:        "--format \"bestvideo+bestaudio/best\"\n--write-description\n--write-info-json\n--write-thumbnail\n--all-subs\n--recode-video webm",
	},
	{
		Name:        "mp3",
		Description: "Nur Audio als MP3",
		Args:        "--extract-audio\n--audio-format mp3",
	},
}

type PresetInput struct {
	Name        string
	Args        string
	Description string
}

var rexPresetName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,39}$`)

func normalizePreset(in *PresetInput) error {
	in.Name = strings.TrimSpace(in.Name)
	in.Args = strings.TrimSpace(strings.ReplaceAll(in.Args, "\r\n", "\n"))
	in.Description = strings.TrimSpace(in.Description)
	if !rexPresetName.MatchString(in.Name) {
		return validationErr("Name: 1–40 Zeichen aus Buchstaben, Ziffern, „.“, „_“, „+“ und „-“, z. B. mkv-best.")
	}
	if len(in.Description) > 300 {
		return validationErr("Beschreibung: höchstens 300 Zeichen.")
	}
	if _, err := ValidateUserArgs(in.Args); err != nil {
		return validationErr("Argumente: " + exerr.FromError(err).Message)
	}
	return nil
}

func (s *Service) seedPresets(ctx context.Context) error {
	if v, ok, err := s.db.GetSetting(ctx, models.SettingYtdlpPresetsSeeded); err != nil || (ok && v == "true") {
		return err
	}
	for _, p := range DefaultPresets {
		existing, err := s.db.GetPresetByName(ctx, p.Name)
		if err != nil {
			return err
		}
		if existing != nil {
			continue
		}
		if _, err := s.CreatePreset(ctx, p, nil); err != nil {
			return err
		}
	}
	return s.db.SetSetting(ctx, models.SettingYtdlpPresetsSeeded, "true")
}

// PresetUsage is a download task using a preset.
type PresetUsage struct {
	PlaylistID models.PlaylistID
	Playlist   string
	Task       string
}

type PresetRow struct {
	models.YtdlpPreset
	Usages []PresetUsage
}

// Presets lists all presets with the tasks using them.
func (s *Service) Presets(ctx context.Context) ([]PresetRow, error) {
	list, err := s.db.ListPresets(ctx)
	if err != nil {
		return nil, err
	}
	usages, err := s.presetUsages(ctx)
	if err != nil {
		return nil, err
	}
	res := make([]PresetRow, len(list))
	for i, p := range list {
		res[i] = PresetRow{YtdlpPreset: p, Usages: usages[p.ID]}
	}
	return res, nil
}

func (s *Service) presetUsages(ctx context.Context) (map[models.PresetID][]PresetUsage, error) {
	tasks, err := s.db.ListDownloadTasks(ctx, nil)
	if err != nil {
		return nil, err
	}
	pls, err := s.db.ListPlaylists(ctx)
	if err != nil {
		return nil, err
	}
	names := map[models.PlaylistID]string{}
	for _, p := range pls {
		names[p.ID] = p.FullName()
	}
	res := map[models.PresetID][]PresetUsage{}
	for _, t := range tasks {
		res[t.PresetID] = append(res[t.PresetID], PresetUsage{PlaylistID: t.PlaylistID, Playlist: names[t.PlaylistID], Task: t.Name})
	}
	return res, nil
}

func (s *Service) checkNameFree(ctx context.Context, name string, self models.PresetID) error {
	other, err := s.db.GetPresetByName(ctx, name)
	if err != nil {
		return err
	}
	if other != nil && other.ID != self {
		return validationErr("Es gibt bereits ein Preset „" + name + "“.")
	}
	return nil
}

func (s *Service) CreatePreset(ctx context.Context, in PresetInput, actor *models.AccountID) (*models.YtdlpPreset, error) {
	if err := normalizePreset(&in); err != nil {
		return nil, err
	}
	if err := s.checkNameFree(ctx, in.Name, ""); err != nil {
		return nil, err
	}
	now := s.now()
	p := models.YtdlpPreset{ID: models.NewPresetID(), Name: in.Name, Args: in.Args, Description: in.Description, CreatedAt: now, UpdatedAt: now}
	if err := s.db.InsertPreset(ctx, p); err != nil {
		return nil, err
	}
	return &p, s.events.Write(context.WithoutCancel(ctx), events.Entry{
		Type: models.EventPresetCreated, Text: "yt-dlp preset '" + p.Name + "' created", AccountID: actor,
		Details: map[string]any{"name": p.Name, "args": p.Args, "description": p.Description},
	})
}

func (s *Service) getPreset(ctx context.Context, id models.PresetID) (*models.YtdlpPreset, error) {
	p, err := s.db.GetPreset(ctx, id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, exerr.New(yotto.ErrEntityNotFound, "preset not found").Str("id", string(id)).Build()
	}
	return p, nil
}

// UpdatePreset stores the changes; false if nothing changed.
func (s *Service) UpdatePreset(ctx context.Context, id models.PresetID, in PresetInput, actor *models.AccountID) (bool, error) {
	p, err := s.getPreset(ctx, id)
	if err != nil {
		return false, err
	}
	if err := normalizePreset(&in); err != nil {
		return false, err
	}
	if err := s.checkNameFree(ctx, in.Name, id); err != nil {
		return false, err
	}
	changes := map[string][2]string{}
	for _, f := range []struct{ k, old, new string }{{"name", p.Name, in.Name}, {"args", p.Args, in.Args}, {"description", p.Description, in.Description}} {
		if f.old != f.new {
			changes[f.k] = [2]string{f.old, f.new}
		}
	}
	if len(changes) == 0 {
		return false, nil
	}
	old := p.Name
	p.Name, p.Args, p.Description, p.UpdatedAt = in.Name, in.Args, in.Description, s.now()
	if err := s.db.UpdatePreset(ctx, *p); err != nil {
		return false, err
	}
	text := "yt-dlp preset '" + old + "' changed"
	if old != p.Name {
		text += " (now '" + p.Name + "')"
	}
	return true, s.events.Write(context.WithoutCancel(ctx), events.Entry{Type: models.EventPresetUpdated, Text: text, AccountID: actor, Details: changes})
}

// DeletePreset refuses presets that tasks still use.
func (s *Service) DeletePreset(ctx context.Context, id models.PresetID, actor *models.AccountID) error {
	p, err := s.getPreset(ctx, id)
	if err != nil {
		return err
	}
	usages, err := s.presetUsages(ctx)
	if err != nil {
		return err
	}
	if u := usages[id]; len(u) > 0 {
		names := make([]string, 0, len(u))
		for _, x := range u {
			names = append(names, x.Playlist+" · "+x.Task)
		}
		return validationErr("Preset „" + p.Name + "“ wird noch verwendet von: " + strings.Join(names, ", ") + ".")
	}
	if err := s.db.DeletePreset(ctx, id); err != nil {
		return err
	}
	return s.events.Write(context.WithoutCancel(ctx), events.Entry{
		Type: models.EventPresetDeleted, Text: "yt-dlp preset '" + p.Name + "' deleted", AccountID: actor,
		Details: map[string]any{"name": p.Name, "args": p.Args},
	})
}

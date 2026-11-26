package ordersync

import (
	"context"
	"strings"

	"yotto/models"
	"yotto/services/connections"
	"yotto/services/events"
	"yotto/services/settings"

	"github.com/rs/zerolog/log"
)

// RegisterSettings adds the choice of the Git connection of the order repository to the settings page.
func (s *Service) RegisterSettings(reg *settings.Service, section string) {
	reg.Register(settings.Field{
		Key: models.SettingOrderConnection, Section: section, Label: "Git-Verbindung", Kind: settings.KindSelect,
		Hint: "Repository der Order-Dateien (Verwaltung → Verbindungen); keine = kein Export.",
		LoadOptions: func(ctx context.Context) ([]settings.Option, error) {
			return connectionOptions(ctx, s.conns, models.ConnectionTypeGit)
		},
	})
}

// connectionOptions lists the connections of type t for a select, with "(keine)" first.
func connectionOptions(ctx context.Context, conns *connections.Service, t models.ConnectionType) ([]settings.Option, error) {
	list, err := conns.ListByType(ctx, t)
	if err != nil {
		return nil, err
	}
	res := []settings.Option{{Value: "", Label: "(keine)"}}
	for _, c := range list {
		res = append(res, settings.Option{Value: string(c.ID), Label: c.Name})
	}
	return res, nil
}

// ConnectionID is the referenced Git connection, "" if none.
func (s *Service) ConnectionID(ctx context.Context) (models.ConnectionID, error) {
	v, _, err := s.db.GetSetting(ctx, models.SettingOrderConnection)
	return models.ConnectionID(strings.TrimSpace(v)), err
}

// Usages reports the order export as user of its Git connection.
func (s *Service) Usages(ctx context.Context) ([]connections.Usage, error) {
	id, err := s.ConnectionID(ctx)
	if err != nil || id == "" {
		return nil, err
	}
	return []connections.Usage{{ConnectionID: id, Label: "Order-Export", Href: "/admin/settings#order-repo"}}, nil
}

// legacyRepoSettings held the repository before Git connections existed.
var legacyRepoSettings = []models.SettingKey{"order.git_remote", "order.git_branch", "order.git_ssh_key"}

// MigrateRepoSettings moves the repository settings of an older version into a Git connection "Order-Repo" and
// references it; without a remote and key the old settings are just dropped. Idempotent.
func (s *Service) MigrateRepoSettings(ctx context.Context) error {
	var cfg connections.GitConfig
	found := false
	for i, dst := range []*string{&cfg.Remote, &cfg.Branch, &cfg.SSHKey} {
		v, ok, err := s.db.GetSetting(ctx, legacyRepoSettings[i])
		if err != nil {
			return err
		}
		found = found || ok
		*dst = strings.TrimSpace(v)
	}
	if !found {
		return nil
	}
	cur, err := s.ConnectionID(ctx)
	if err != nil {
		return err
	}
	if cur != "" || (cfg.Remote == "" && cfg.SSHKey == "") {
		return s.db.DeleteSettings(ctx, legacyRepoSettings)
	}
	if cfg.Branch == "" {
		cfg.Branch = connections.DefaultBranch
	}
	c, err := s.conns.NewGitRecord(ctx, "Order-Repo", cfg)
	if err != nil {
		return err
	}
	if err := s.db.MigrateSettingsToConnection(ctx, c, models.SettingOrderConnection, legacyRepoSettings); err != nil {
		return err
	}
	if err := s.events.Write(ctx, events.Entry{
		Type:    models.EventConnectionCreated,
		Text:    "Connection created: " + c.Name + " (Git) from the order repository settings",
		Details: map[string]any{"id": c.ID, "type": c.Type, "name": c.Name, "remote": cfg.Remote, "branch": cfg.Branch, "sshKey": cfg.SSHKey != ""},
	}); err != nil {
		return err
	}
	log.Info().Str("connection", string(c.ID)).Msg("Moved the order repository settings into a Git connection")
	return nil
}

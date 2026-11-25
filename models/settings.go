package models

type SettingKey string

const (
	SettingHMACSecret SettingKey = "hmac_secret"
	SettingDryRun     SettingKey = "dry_run"
	SettingSiteTitle  SettingKey = "site_title"
)

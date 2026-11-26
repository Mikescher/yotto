package models

type SettingKey string

const (
	SettingHMACSecret SettingKey = "hmac_secret"
	SettingDryRun     SettingKey = "dry_run"
	SettingSiteTitle  SettingKey = "site_title"
	// days after which finished jobs and their logs are deleted
	SettingJobRetentionDays SettingKey = "job_retention_days"
	SettingJobLogLimitMB    SettingKey = "job_log_limit_mb"

	// Zugang page (services/auth); the playlist list is comma-separated, "*" = all
	SettingAnonymousEnabled   SettingKey = "access.anonymous"
	SettingAnonymousPlaylists SettingKey = "access.anonymous_playlists"

	SettingTranscodeProfile      SettingKey = "transcode.profile"
	SettingTranscodeMaxHeight    SettingKey = "transcode.max_height"
	SettingTranscodePreset       SettingKey = "transcode.preset"
	SettingTranscodeCRF          SettingKey = "transcode.crf"
	SettingTranscodeVP9CRF       SettingKey = "transcode.vp9_crf"
	SettingTranscodeCustomArgs   SettingKey = "transcode.custom_args"
	SettingTranscodeCustomFormat SettingKey = "transcode.custom_format"
	SettingTranscodeLiveLimit    SettingKey = "transcode.live_limit"
	// GB of finished transcodes kept below /cache/transcode
	SettingTranscodeCacheLimit SettingKey = "transcode.cache_limit_gb"
	// set by migration 0016 when cache files were named after video IDs; the next start queues one reconcile
	SettingCacheOldLayoutCleanup SettingKey = "cache.old_layout_cleanup"

	// ConnectionID of the Git connection holding the order files ("" = no export)
	SettingOrderConnection SettingKey = "order.connection"

	// ConnectionID of the SCN connection for notifications ("" = none)
	SettingNotifyConnection SettingKey = "notify.connection"
	// a schedule is overdue after this many intervals without success
	SettingNotifyOverdueIntervals SettingKey = "notify.overdue_intervals"
)

// SettingJobParallelism is the number of concurrent jobs in a worker pool.
func SettingJobParallelism(pool string) SettingKey {
	return SettingKey("job_parallelism." + pool)
}

const (
	// yt-dlp page (services/ytdlp); SettingYtdlpProxy is a secret
	SettingYtdlpGlobalArgs       SettingKey = "ytdlp.global_args"
	SettingYtdlpRateLimit        SettingKey = "ytdlp.rate_limit"
	SettingYtdlpSleepRequests    SettingKey = "ytdlp.sleep_requests"
	SettingYtdlpSleepInterval    SettingKey = "ytdlp.sleep_interval"
	SettingYtdlpMaxSleepInterval SettingKey = "ytdlp.max_sleep_interval"
	SettingYtdlpProxy            SettingKey = "ytdlp.proxy"
	// JSON of ytdlp.State, written by the update job
	SettingYtdlpState SettingKey = "ytdlp.state"
	// set once the default presets were created; deleted defaults stay deleted
	SettingYtdlpPresetsSeeded SettingKey = "ytdlp.presets_seeded"
)

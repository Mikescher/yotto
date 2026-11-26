package models

type SettingKey string

const (
	SettingHMACSecret SettingKey = "hmac_secret"
	SettingDryRun     SettingKey = "dry_run"
	SettingSiteTitle  SettingKey = "site_title"
	// days after which finished jobs and their logs are deleted
	SettingJobRetentionDays SettingKey = "job_retention_days"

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

	SettingOrderRemote SettingKey = "order.git_remote"
	SettingOrderBranch SettingKey = "order.git_branch"
	// OpenSSH private key (PEM) for the order repository; never shown in the UI
	SettingOrderSSHKey SettingKey = "order.git_ssh_key"
)

// SettingJobParallelism is the number of concurrent jobs in a worker pool.
func SettingJobParallelism(pool string) SettingKey {
	return SettingKey("job_parallelism." + pool)
}

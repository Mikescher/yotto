package models

type SettingKey string

const (
	SettingHMACSecret SettingKey = "hmac_secret"
	SettingDryRun     SettingKey = "dry_run"
	SettingSiteTitle  SettingKey = "site_title"
	// days after which finished jobs and their logs are deleted
	SettingJobRetentionDays SettingKey = "job_retention_days"
)

// SettingJobParallelism is the number of concurrent jobs in a worker pool.
func SettingJobParallelism(pool string) SettingKey {
	return SettingKey("job_parallelism." + pool)
}

package yotto

import (
	"path/filepath"
)

type Config struct {
	Namespace string

	Host     string `env:"HOST"`
	Port     int    `env:"PORT"`
	DataDir  string `env:"DATA_DIR"`
	CacheDir string `env:"CACHE_DIR"`
	LogLevel string `env:"LOG_LEVEL"`

	GinDebug bool `env:"GIN_DEBUG"`

	// Secure flag on cookies; only off where the server is reached over plain http.
	CookieSecure bool `env:"COOKIE_SECURE"`

	// Forces dry-run regardless of the DB setting, so dev instances never touch external systems.
	ForceDryRun bool
}

func (c Config) IsLocalNamespace() bool {
	return c.Namespace == "local-host" || c.Namespace == "local-docker"
}

func (c Config) DBPath() string {
	return filepath.Join(c.DataDir, "yotto.db")
}

// TmpDir holds partial downloads; on the same volume as DataDir in production (/app/tmp).
func (c Config) TmpDir() string {
	return filepath.Join(c.DataDir, "tmp")
}

func (c Config) JobLogDir() string {
	return filepath.Join(c.DataDir, "logs", "jobs")
}

package yotto

import (
	"git.blackforestbytes.com/BlackForestBytes/goext/confext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

var configLocHost = func() Config {
	return Config{
		Namespace:    "local-host",
		Host:         "127.0.0.1",
		Port:         8080,
		DataDir:      "./_run-data/app",
		CacheDir:     "/tmp/yotto-local/cache",
		LogLevel:     "debug",
		GinDebug:     true,
		CookieSecure: false,
		ForceDryRun:  true,
	}
}

var configLocDocker = func() Config {
	return Config{
		Namespace:    "local-docker",
		Host:         "0.0.0.0",
		Port:         80,
		DataDir:      "/app",
		CacheDir:     "/cache",
		LogLevel:     "debug",
		GinDebug:     true,
		CookieSecure: false,
		ForceDryRun:  true,
	}
}

var configProd = func() Config {
	return Config{
		Namespace:    "production",
		Host:         "0.0.0.0",
		Port:         80,
		DataDir:      "/app",
		CacheDir:     "/cache",
		LogLevel:     "info",
		GinDebug:     false,
		CookieSecure: true,
		ForceDryRun:  false,
	}
}

var allConfig = map[string]func() Config{
	"local-host":   configLocHost,
	"local-docker": configLocDocker,
	"production":   configProd,
}

func getConfig(ns string) (Config, error) {
	if ns == "" {
		ns = "local-host"
	}
	cfn, ok := allConfig[ns]
	if !ok {
		return Config{}, exerr.New(ErrConfig, "unknown config namespace").Str("ns", ns).Build()
	}
	c := cfn()
	if err := confext.ApplyEnvOverrides("", &c, "_"); err != nil {
		return Config{}, exerr.Wrap(err, "failed to apply env overrides").WithType(ErrConfig).Build()
	}
	return c, nil
}

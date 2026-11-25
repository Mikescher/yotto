package yotto

import (
	"os"
	"strconv"
	"strings"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/langext"
	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

var Conf Config

func init() {
	cfg, err := getConfig(os.Getenv("CONF_NS"))
	if err != nil {
		log.Fatal().Err(err).Msg("Failed to load config")
	}
	Conf = cfg
}

func Init(cfg Config) {
	exerr.Init(exerr.ErrorPackageConfigInit{
		ZeroLogErrTraces:  langext.PTrue,
		ZeroLogAllTraces:  langext.PFalse,
		RecursiveErrors:   langext.PTrue,
		ExtendedGinOutput: new(cfg.IsLocalNamespace()),
	})

	cw := zerolog.ConsoleWriter{
		Out:        os.Stdout,
		TimeFormat: "2006-01-02 15:04:05 Z07:00",
	}

	zerolog.TimeFieldFormat = zerolog.TimeFormatUnix
	zerolog.CallerMarshalFunc = shortCaller

	log.Logger = zerolog.New(cw).With().Timestamp().Caller().Logger()

	level, err := zerolog.ParseLevel(strings.ToLower(cfg.LogLevel))
	if err != nil || cfg.LogLevel == "" {
		level = zerolog.InfoLevel
	}
	zerolog.SetGlobalLevel(level)

	if cfg.GinDebug {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.SetMode(gin.ReleaseMode)
	}
}

func shortCaller(_ uintptr, file string, line int) string {
	splt := strings.Split(file, "/")
	if len(splt) > 2 && strings.HasSuffix(splt[len(splt)-1], ".go") {
		return splt[len(splt)-2] + "/" + splt[len(splt)-1] + ":" + strconv.Itoa(line)
	}
	return file + ":" + strconv.Itoa(line)
}

// fake-ytdlp stands in for yt-dlp on dev instances: link it as <data>/bin/yt-dlp and point
// YOTTO_FAKE_YTDLP_SCENARIO at a scenario JSON (see services/download/ytdlpfake). It never contacts YouTube.
package main

import (
	"os"

	"yotto/services/download/ytdlpfake"
)

func main() {
	os.Exit(ytdlpfake.Main(os.Args[1:], os.Stdout, os.Stderr))
}

package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"unicode"

	"yotto/db"
	"yotto/models"
	"yotto/services/jobs"
	"yotto/services/settings"
)

const (
	ProfileH264   = "h264"
	ProfileVP9    = "vp9"
	ProfileCustom = "custom"

	FormatMP4  = "mp4"
	FormatWebM = "webm"

	DefaultLiveLimit    = 2
	DefaultCacheLimitGB = 100

	// keyframe distance of every transcode in seconds; live fragments end at keyframes, so it bounds the time
	// until the first bytes arrive
	keyframeSeconds = 2
)

var x264Presets = []string{"ultrafast", "superfast", "veryfast", "faster", "fast", "medium", "slow", "slower", "veryslow"}

// TranscodeSettings are the transcode settings as stored on the settings page.
type TranscodeSettings struct {
	Profile string
	// MaxHeight limits the shorter side (720 = 720p, also for portrait videos); 0 keeps the resolution.
	MaxHeight    int
	Preset       string
	CRF          int
	VP9CRF       int
	CustomArgs   string
	CustomFormat string
	LiveLimit    int
	CacheLimitGB int
}

func DefaultTranscodeSettings() TranscodeSettings {
	return TranscodeSettings{
		Profile: ProfileH264, MaxHeight: 720, Preset: "veryfast", CRF: 23, VP9CRF: 32, CustomFormat: FormatMP4,
		LiveLimit: DefaultLiveLimit, CacheLimitGB: DefaultCacheLimitGB,
	}
}

// TranscodeSettings reads the current settings; missing or invalid values fall back to the defaults.
func (s *Service) TranscodeSettings(ctx context.Context) (TranscodeSettings, error) {
	return loadTranscodeSettings(ctx, s.db)
}

func loadTranscodeSettings(ctx context.Context, d *db.Database) (TranscodeSettings, error) {
	t := DefaultTranscodeSettings()
	str := func(k models.SettingKey, dst *string) error {
		v, ok, err := d.GetSetting(ctx, k)
		if err == nil && ok && v != "" {
			*dst = v
		}
		return err
	}
	num := func(k models.SettingKey, dst *int) error {
		v, ok, err := d.GetSetting(ctx, k)
		if err == nil && ok {
			if n, perr := strconv.Atoi(v); perr == nil && n >= 0 {
				*dst = n
			}
		}
		return err
	}
	for _, err := range []error{
		str(models.SettingTranscodeProfile, &t.Profile),
		num(models.SettingTranscodeMaxHeight, &t.MaxHeight),
		str(models.SettingTranscodePreset, &t.Preset),
		num(models.SettingTranscodeCRF, &t.CRF),
		num(models.SettingTranscodeVP9CRF, &t.VP9CRF),
		str(models.SettingTranscodeCustomArgs, &t.CustomArgs),
		str(models.SettingTranscodeCustomFormat, &t.CustomFormat),
		num(models.SettingTranscodeLiveLimit, &t.LiveLimit),
		num(models.SettingTranscodeCacheLimit, &t.CacheLimitGB),
	} {
		if err != nil {
			return t, err
		}
	}
	if t.Profile == ProfileCustom && strings.TrimSpace(t.CustomArgs) == "" {
		t.Profile = ProfileH264
	}
	return t, nil
}

// TranscodeProfile is what a transcode with the current settings produces.
type TranscodeProfile struct {
	settings TranscodeSettings
	// Variant is the cache_entries variant of its cached files.
	Variant string
	Format  string
	// Sig identifies the encoding arguments; a cached file with another Sig is outdated.
	Sig string
}

func (t TranscodeSettings) Build() TranscodeProfile {
	p := TranscodeProfile{settings: t, Variant: t.Profile, Format: FormatMP4}
	switch t.Profile {
	case ProfileVP9:
		p.Format = FormatWebM
	case ProfileCustom:
		if t.CustomFormat == FormatWebM {
			p.Format = FormatWebM
		}
	}
	h := sha256.New()
	for _, a := range p.encodeArgs(false) {
		h.Write([]byte(a))
		h.Write([]byte{0})
	}
	h.Write([]byte(p.Format))
	p.Sig = hex.EncodeToString(h.Sum(nil))[:12]
	return p
}

func (p TranscodeProfile) Ext() string {
	return "." + p.Format
}

// MimeType is what the player checks with canPlayType before it uses a transcode of this profile.
func (p TranscodeProfile) MimeType() string {
	switch {
	case p.Variant == ProfileH264:
		return `video/mp4; codecs="avc1.640028, mp4a.40.2"`
	case p.Variant == ProfileVP9:
		return `video/webm; codecs="vp9, opus"`
	case p.Format == FormatWebM:
		return "video/webm"
	}
	return "video/mp4"
}

// ContentType is the Content-Type of a stream or cached file of this profile.
func (p TranscodeProfile) ContentType() string {
	return formatContentType(p.Format)
}

func formatContentType(format string) string {
	if format == FormatWebM {
		return "video/webm"
	}
	return "video/mp4"
}

// scaleFilter limits the shorter side to h and keeps both sides even (yuv420p, x264); it never upscales.
func scaleFilter(h int) string {
	m := strconv.Itoa(h)
	return "scale=w='if(gte(iw,ih),-2,trunc(min(iw," + m + ")/2)*2)':h='if(gte(iw,ih),trunc(min(ih," + m + ")/2)*2,-2)'"
}

// vp9Speed maps the x264 preset onto libvpx -cpu-used (ultrafast 8 … veryslow 0).
func vp9Speed(preset string) int {
	for i, p := range x264Presets {
		if p == preset {
			return 8 - i
		}
	}
	return 6
}

// encodeArgs are the stream selection, filter and codec arguments between input and output.
// Live encodes trade quality for speed only where the codec needs it (VP9 realtime).
func (p TranscodeProfile) encodeArgs(live bool) []string {
	t := p.settings
	// first real video stream (no cover art) and first audio stream, both optional
	args := []string{"-map", "0:V:0?", "-map", "0:a:0?", "-sn", "-dn", "-map_metadata", "-1", "-map_chapters", "-1"}
	if t.Profile == ProfileCustom {
		custom, _ := SplitArgs(t.CustomArgs)
		return append(args, custom...)
	}

	vf := "format=yuv420p"
	if t.MaxHeight > 0 {
		vf = scaleFilter(t.MaxHeight) + "," + vf
	}
	args = append(args, "-vf", vf, "-force_key_frames", "expr:gte(t,n_forced*"+strconv.Itoa(keyframeSeconds)+")")

	switch t.Profile {
	case ProfileVP9:
		speed := vp9Speed(t.Preset)
		deadline := "good"
		if live {
			deadline, speed = "realtime", max(speed, 7)
		}
		args = append(args, "-c:v", "libvpx-vp9", "-crf", strconv.Itoa(t.VP9CRF), "-b:v", "0",
			"-deadline", deadline, "-cpu-used", strconv.Itoa(speed), "-row-mt", "1",
			"-c:a", "libopus", "-b:a", "128k", "-ac", "2")
	default:
		args = append(args, "-c:v", "libx264", "-preset", t.Preset, "-crf", strconv.Itoa(t.CRF), "-profile:v", "high",
			"-c:a", "aac", "-b:a", "128k", "-ac", "2")
	}
	return args
}

// muxArgs choose the container: fragmented MP4 / WebM to a pipe for live streams, a seekable file for the cache.
func (p TranscodeProfile) muxArgs(live bool) []string {
	if p.Format == FormatWebM {
		return []string{"-f", "webm"}
	}
	if live {
		return []string{"-f", "mp4", "-movflags", "frag_keyframe+empty_moov+default_base_moof"}
	}
	return []string{"-f", "mp4", "-movflags", "+faststart"}
}

// LiveArgs is the ffmpeg command line of a live transcode starting at offset seconds (input seeking: -ss before -i).
func (p TranscodeProfile) LiveArgs(input string, offset float64) []string {
	args := []string{"-hide_banner", "-nostdin", "-v", "error"}
	if offset > 0 {
		args = append(args, "-ss", strconv.FormatFloat(offset, 'f', 3, 64))
	}
	args = append(args, "-i", input)
	args = append(args, p.encodeArgs(true)...)
	args = append(args, p.muxArgs(true)...)
	return append(args, "pipe:1")
}

// CacheArgs is the ffmpeg command line of a transcode into the cache; progress goes as key=value lines to stdout.
func (p TranscodeProfile) CacheArgs(input string, output string) []string {
	args := []string{"-hide_banner", "-nostdin", "-v", "error", "-y", "-progress", "pipe:1", "-nostats", "-i", input}
	args = append(args, p.encodeArgs(false)...)
	args = append(args, p.muxArgs(false)...)
	return append(args, output)
}

// SplitArgs splits a command line like a POSIX shell without expansions: whitespace separates, single quotes are
// literal, double quotes and backslashes escape.
func SplitArgs(s string) ([]string, error) {
	var res []string
	var cur strings.Builder
	inArg := false
	var quote rune
	escaped := false
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case quote == '"':
			switch r {
			case '"':
				quote = 0
			case '\\':
				escaped = true
			default:
				cur.WriteRune(r)
			}
		case r == '\\':
			escaped, inArg = true, true
		case r == '\'' || r == '"':
			quote, inArg = r, true
		case unicode.IsSpace(r):
			if inArg {
				res = append(res, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteRune(r)
			inArg = true
		}
	}
	if quote != 0 || escaped {
		return nil, errors.New("offenes Anführungszeichen oder Backslash am Ende")
	}
	if inArg {
		res = append(res, cur.String())
	}
	return res, nil
}

// flagOptions are ffmpeg options without a value; every other option takes the next argument as its value.
var flagOptions = map[string]bool{
	"-an": true, "-vn": true, "-sn": true, "-dn": true, "-n": true, "-shortest": true, "-nostdin": true,
	"-hide_banner": true, "-stats": true, "-nostats": true, "-re": true, "-copyts": true, "-start_at_zero": true,
	"-accurate_seek": true, "-noaccurate_seek": true, "-autorotate": true, "-noautorotate": true, "-autoscale": true,
	"-noautoscale": true, "-ignore_unknown": true, "-copy_unknown": true, "-fix_sub_duration": true, "-benchmark": true,
}

// validateCustomArgs rejects what would break the command line yotto builds around the custom arguments, and any
// argument that is neither an option nor an option's value: ffmpeg would take it as another output file.
func validateCustomArgs(v string) error {
	args, err := SplitArgs(v)
	if err != nil {
		return err
	}
	wantValue := ""
	for _, a := range args {
		if wantValue != "" {
			wantValue = ""
			continue
		}
		switch a {
		case "-i", "-f", "-y", "-progress":
			return errors.New(a + " setzt yotto selbst")
		}
		if len(a) < 2 || a[0] != '-' {
			return errors.New("„" + a + "“ ist weder Option noch Wert einer Option; weitere Ausgaben sind nicht erlaubt")
		}
		if !flagOptions[a] {
			wantValue = a
		}
	}
	if wantValue != "" {
		return errors.New(wantValue + " fehlt ein Wert")
	}
	return nil
}

// RegisterSettings adds the transcode settings to the settings page.
func (s *Service) RegisterSettings(reg *settings.Service, section string) {
	def := DefaultTranscodeSettings()
	presets := make([]settings.Option, len(x264Presets))
	for i, p := range x264Presets {
		presets[i] = settings.Option{Value: p, Label: p}
	}
	reg.Register(settings.Field{
		Key: models.SettingTranscodeProfile, Section: section, Label: "Profil", Kind: settings.KindSelect, Default: def.Profile,
		Hint: "Gilt für Live-Transcodes und den Cache; nach einer Änderung gelten gecachte Transcodes als veraltet und werden neu erzeugt.",
		Options: []settings.Option{
			{Value: ProfileH264, Label: "H.264/AAC, fragmentiertes MP4"},
			{Value: ProfileVP9, Label: "VP9/Opus, WebM"},
			{Value: ProfileCustom, Label: "Eigene ffmpeg-Argumente"},
		},
	})
	reg.Register(settings.Field{
		Key: models.SettingTranscodeMaxHeight, Section: section, Label: "Maximale Auflösung", Kind: settings.KindSelect,
		Default: strconv.Itoa(def.MaxHeight), Hint: "Kürzere Bildseite; kleinere Videos werden nicht vergrößert.",
		Options: []settings.Option{
			{Value: "360", Label: "360p"}, {Value: "480", Label: "480p"}, {Value: "720", Label: "720p"},
			{Value: "1080", Label: "1080p"}, {Value: "0", Label: "Original"},
		},
	})
	reg.Register(settings.Field{
		Key: models.SettingTranscodePreset, Section: section, Label: "Preset", Kind: settings.KindSelect, Default: def.Preset,
		Options: presets, Hint: "x264-Preset; bei VP9 als -cpu-used 8 (ultrafast) bis 0 (veryslow), live mindestens 7.",
	})
	reg.Register(settings.Field{
		Key: models.SettingTranscodeCRF, Section: section, Label: "CRF H.264", Kind: settings.KindInt,
		Default: strconv.Itoa(def.CRF), Min: 0, Max: 51, Hint: "Kleiner = bessere Qualität, größere Dateien.",
	})
	reg.Register(settings.Field{
		Key: models.SettingTranscodeVP9CRF, Section: section, Label: "CRF VP9", Kind: settings.KindInt,
		Default: strconv.Itoa(def.VP9CRF), Min: 0, Max: 63,
	})
	reg.Register(settings.Field{
		Key: models.SettingTranscodeCustomArgs, Section: section, Label: "Eigene Argumente", Kind: settings.KindText,
		Validate: validateCustomArgs,
		Hint:     "Nur für „Eigene“: Filter und Codecs zwischen Eingabe und Ausgabe, z. B. -c:v libx264 -preset fast -crf 21 -c:a aac. Container setzt yotto.",
	})
	reg.Register(settings.Field{
		Key: models.SettingTranscodeCustomFormat, Section: section, Label: "Container (eigene)", Kind: settings.KindSelect,
		Default: def.CustomFormat,
		Options: []settings.Option{{Value: FormatMP4, Label: "MP4 (live fragmentiert)"}, {Value: FormatWebM, Label: "WebM"}},
	})
	reg.Register(settings.Field{
		Key: models.SettingTranscodeLiveLimit, Section: section, Label: "Live-Transcodes", Kind: settings.KindInt,
		Default: strconv.Itoa(def.LiveLimit), Min: 1, Max: 32, Unit: "gleichzeitig",
		Hint: "Weitere Zuschauer bekommen „ausgelastet“; gecachte Transcodes zählen nicht.",
	})
	reg.Register(settings.Field{
		Key: models.SettingTranscodeCacheLimit, Section: section, Label: "Transcode-Cache", Kind: settings.KindInt,
		Default: strconv.Itoa(def.CacheLimitGB), Min: 1, Max: 100000, Unit: "GB",
		Hint: "Darüber werden die am längsten nicht genutzten Transcodes gelöscht.",
		Apply: func(ctx context.Context, _ string) error {
			_, err := s.EnqueueTranscodeCleanup(ctx, jobs.Options{Trigger: models.JobTriggerSystem})
			return err
		},
	})
}

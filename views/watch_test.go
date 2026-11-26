package views

import (
	"reflect"
	"testing"

	"yotto/models"
)

func TestDescriptionParts(t *testing.T) {
	got := DescriptionParts("Intro\n0:00 Start\n1:02:03 End (12:34), not 99:99 or 10:61. See https://example.org/a?b=1.")
	want := []descPart{
		{Text: "Intro\n"}, {Text: "0:00", IsSeek: true},
		{Text: " Start\n"}, {Text: "1:02:03", Seek: 3723, IsSeek: true},
		{Text: " End ("}, {Text: "12:34", Seek: 754, IsSeek: true},
		{Text: "), not 99:99 or 10:61. See "}, {Text: "https://example.org/a?b=1", Href: "https://example.org/a?b=1"},
		{Text: "."},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parts:\n got %+v\nwant %+v", got, want)
	}
}

func TestPlaybackTypes(t *testing.T) {
	s := func(v string) *string { return &v }
	cases := []struct {
		file, vc, ac string
		want         []string
	}{
		{"a.mkv", "vp9", "opus", []string{`video/x-matroska; codecs="vp09.00.10.08, opus"`, `video/webm; codecs="vp09.00.10.08, opus"`}},
		{"a.webm", "avc1.64002a", "mp4a.40.2", []string{`video/x-matroska; codecs="avc1.64002a, mp4a.40.2"`, `video/webm; codecs="avc1.64002a, mp4a.40.2"`}},
		{"a.mp4", "avc1.640028", "none", []string{`video/mp4; codecs="avc1.640028"`}},
		{"a.mkv", "av01.0.08M.08", "Opus", []string{`video/x-matroska; codecs="av01.0.08M.08, opus"`, `video/webm; codecs="av01.0.08M.08, opus"`}},
		{"a.MP4", "", "", []string{`video/mp4`}},
		{"a.mkv", "weird", "opus", []string{`video/x-matroska`, `video/webm`}},
		{"a.avi", "", "", []string{`video/x-msvideo`}},
	}
	for _, c := range cases {
		v := models.Video{RelPath: c.file}
		if c.vc != "" {
			v.VCodec = s(c.vc)
		}
		if c.ac != "" {
			v.ACodec = s(c.ac)
		}
		if got := PlaybackTypes(v); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %s/%s: %q", c.file, c.vc, c.ac, got)
		}
	}
}

func TestAppleMobileTypes(t *testing.T) {
	h264 := "avc1.640028"
	for file, want := range map[string]int{"a.mp4": 1, "a.M4V": 1, "a.mov": 2, "a.mkv": 0, "a.webm": 0, "a.avi": 0, "a.flv": 0} {
		got := AppleMobileTypes(models.Video{RelPath: file, VCodec: &h264})
		if len(got) != want || got == nil {
			t.Errorf("%s: %q", file, got)
		}
	}
}

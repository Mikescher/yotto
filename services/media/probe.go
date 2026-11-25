package media

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"yotto"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const probeTimeout = 60 * time.Second

type ffprobeOutput struct {
	Format struct {
		FormatName string `json:"format_name"`
		Duration   string `json:"duration"`
		BitRate    string `json:"bit_rate"`
	} `json:"format"`
	Streams []struct {
		CodecType    string `json:"codec_type"`
		CodecName    string `json:"codec_name"`
		Width        int64  `json:"width"`
		Height       int64  `json:"height"`
		AvgFrameRate string `json:"avg_frame_rate"`
		Duration     string `json:"duration"`
		Disposition  struct {
			AttachedPic int `json:"attached_pic"`
		} `json:"disposition"`
	} `json:"streams"`
}

// parseProbe turns ffprobe's JSON into a VideoProbe; cover images (attached_pic) are not the video stream.
func parseProbe(raw []byte) (models.VideoProbe, error) {
	var out ffprobeOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return models.VideoProbe{}, exerr.Wrap(err, "invalid ffprobe output").WithType(yotto.ErrProcess).Build()
	}
	var p models.VideoProbe
	if out.Format.FormatName != "" {
		p.Container = new(out.Format.FormatName)
	}
	p.Duration = positiveFloat(out.Format.Duration)
	if br, err := strconv.ParseInt(out.Format.BitRate, 10, 64); err == nil && br > 0 {
		p.Bitrate = new(br)
	}
	for _, st := range out.Streams {
		switch {
		case st.CodecType == "video" && st.Disposition.AttachedPic == 0 && p.VCodec == nil:
			p.VCodec = new(st.CodecName)
			if st.Width > 0 && st.Height > 0 {
				p.Width, p.Height = new(st.Width), new(st.Height)
			}
			p.FPS = frameRate(st.AvgFrameRate)
			if p.Duration == nil {
				p.Duration = positiveFloat(st.Duration)
			}
		case st.CodecType == "audio" && p.ACodec == nil:
			p.ACodec = new(st.CodecName)
			if p.Duration == nil {
				p.Duration = positiveFloat(st.Duration)
			}
		}
	}
	if p.VCodec == nil && p.ACodec == nil {
		return p, exerr.New(yotto.ErrProcess, "ffprobe found no audio or video stream").Build()
	}
	return p, nil
}

func positiveFloat(s string) *float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f <= 0 {
		return nil
	}
	return &f
}

// frameRate parses "30000/1001"; "0/0" means unknown.
func frameRate(s string) *float64 {
	num, den, ok := strings.Cut(s, "/")
	if !ok {
		return positiveFloat(s)
	}
	n, err1 := strconv.ParseFloat(num, 64)
	d, err2 := strconv.ParseFloat(den, 64)
	if err1 != nil || err2 != nil || n <= 0 || d <= 0 {
		return nil
	}
	f := float64(int(n/d*1000+0.5)) / 1000
	return &f
}

// probe runs ffprobe and stores the result; a failure is stored too (not retried until the file changes).
func (s *Service) probe(ctx context.Context, lg Log, src Source) (*models.VideoProbe, error) {
	file, err := src.abs(src.RelPath)
	if err != nil {
		return nil, err
	}
	res, runErr := s.run(ctx, lg, src.Root, probeTimeout, s.conf.FFprobe,
		"-v", "error", "-print_format", "json", "-show_format", "-show_streams", file)
	if ctx.Err() != nil {
		return nil, runErr
	}
	var p models.VideoProbe
	if runErr == nil {
		p, err = parseProbe([]byte(res.StdOut))
	} else {
		err = runErr
	}
	p.VideoID, p.SourceSize, p.SourceMTime, p.ProbedAt = src.ID, src.Size, src.MTime, s.now()
	if err != nil {
		p = models.VideoProbe{VideoID: src.ID, SourceSize: src.Size, SourceMTime: src.MTime, ProbedAt: p.ProbedAt, Error: new(ErrorText(err))}
	}
	if dbErr := s.db.UpsertVideoProbe(ctx, p); dbErr != nil {
		return nil, dbErr
	}
	return &p, err
}

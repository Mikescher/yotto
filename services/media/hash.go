package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const hashBufSize = 4 << 20

// HashFile streams the file through SHA-256 and returns it as lowercase hex. onRead (may be nil) gets the number
// of bytes read so far after every chunk; ctx is checked between chunks.
func HashFile(ctx context.Context, p string, onRead func(read int64)) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", exerr.Wrap(err, "failed to open video file").WithType(yotto.ErrFilesystem).Str("path", p).Build()
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	buf := make([]byte, hashBufSize)
	var read int64
	for {
		if err := ctx.Err(); err != nil {
			return "", exerr.Wrap(err, "hashing cancelled").WithType(yotto.ErrProcess).Str("path", p).NoLog().Build()
		}
		n, err := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			read += int64(n)
			if onRead != nil {
				onRead(read)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", exerr.Wrap(err, "failed to read video file").WithType(yotto.ErrFilesystem).Str("path", p).Build()
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// errFileChanged: size/mtime on disk differ from the scanned ones; the next scan updates the row, then it is hashed.
var errFileChanged = errors.New("video file differs from the last scan")

// HashSource hashes the file of src if its size/mtime on disk are still the scanned ones (also after reading).
func HashSource(ctx context.Context, src Source, onRead func(read int64)) (string, error) {
	p, err := src.abs(src.RelPath)
	if err != nil {
		return "", err
	}
	if err := sameFile(p, src.Size, src.MTime); err != nil {
		return "", err
	}
	h, err := HashFile(ctx, p, onRead)
	if err != nil {
		return "", err
	}
	if err := sameFile(p, src.Size, src.MTime); err != nil {
		return "", err
	}
	return h, nil
}

func sameFile(p string, size int64, mtime time.Time) error {
	fi, err := os.Stat(p)
	if err != nil {
		return exerr.Wrap(err, "video file not accessible").WithType(yotto.ErrFilesystem).Str("path", p).Build()
	}
	if fi.Size() != size || fi.ModTime().UnixMilli() != mtime.UnixMilli() {
		return exerr.Wrap(errFileChanged, "video file changed since the last scan").WithType(yotto.ErrFilesystem).Str("path", p).Build()
	}
	return nil
}

// hashProgress reports the hash phase of a job by bytes.
type hashProgress struct {
	set   func(frac *float64, text string)
	n     int
	idx   int
	total int64
	done  int64
	last  time.Time
}

func (hp *hashProgress) report(read int64, force bool) {
	if hp.set == nil || hp.total <= 0 {
		return
	}
	now := time.Now()
	if !force && now.Sub(hp.last) < 500*time.Millisecond {
		return
	}
	hp.last = now
	f := min(float64(hp.done+read)/float64(hp.total), 1)
	hp.set(&f, fmt.Sprintf("Prüfsummen %d/%d · %s / %s", hp.idx+1, hp.n, fmtBytes(hp.done+read), fmtBytes(hp.total)))
}

// HashStats counts the hash phase of a run.
type HashStats struct {
	Files    int
	Bytes    int64
	Duration time.Duration
	Changed  int
	Failed   int
	firstErr error
}

// Throughput is in bytes per second.
func (hs HashStats) Throughput() float64 {
	if hs.Duration <= 0 {
		return 0
	}
	return float64(hs.Bytes) / hs.Duration.Seconds()
}

// hashStates computes the missing file hashes of the given videos (a changed file is skipped until the next scan).
// progress may be nil.
func (s *Service) hashStates(ctx context.Context, lg Log, states []*videoState, progress func(frac *float64, text string)) HashStats {
	var todo []*videoState
	hp := &hashProgress{set: progress}
	for _, st := range states {
		if st.src.Hash == "" {
			todo = append(todo, st)
			hp.total += st.src.Size
		}
	}
	var hs HashStats
	if len(todo) == 0 {
		return hs
	}
	hp.n = len(todo)
	start := time.Now()
	for i, st := range todo {
		if ctx.Err() != nil {
			break
		}
		hp.idx = i
		hp.report(0, true)
		t0 := time.Now()
		h, err := HashSource(ctx, st.src, func(read int64) { hp.report(read, false) })
		hp.done += st.src.Size
		if ctx.Err() != nil {
			break
		}
		if err == nil {
			var stored bool
			stored, err = s.db.SetVideoHash(ctx, st.src.ID, h, st.src.Size, st.src.MTime)
			if err == nil && !stored {
				err = exerr.Wrap(errFileChanged, "video row changed while hashing").WithType(yotto.ErrFilesystem).Build()
			}
		}
		switch {
		case errors.Is(err, errFileChanged):
			hs.Changed++
			lg.Warnf("Prüfsumme übersprungen, Datei seit dem Scan geändert: %s", st.src.Title)
		case err != nil:
			hs.Failed++
			if hs.firstErr == nil {
				hs.firstErr = err
			}
			lg.Errorf("Prüfsumme fehlgeschlagen: %s: %s", st.src.Title, ErrorText(err))
		default:
			st.src.Hash = h
			st.loadEntries = true
			hs.Files++
			hs.Bytes += st.src.Size
			d := time.Since(t0)
			lg.Logf("Prüfsumme: %s (%s, %s, %s/s)", st.src.Title, fmtBytes(st.src.Size), fmtDur(d), fmtBytes(int64(float64(st.src.Size)/max(d.Seconds(), 0.001))))
		}
	}
	hs.Duration = time.Since(start)
	if hs.Files > 0 {
		lg.Logf("%d Prüfsummen über %s in %s (%s/s)", hs.Files, fmtBytes(hs.Bytes), fmtDur(hs.Duration), fmtBytes(int64(hs.Throughput())))
	}
	return hs
}

// hashSource is hashStates for one video.
func (s *Service) hashSource(ctx context.Context, lg Log, st *videoState) HashStats {
	return s.hashStates(ctx, lg, []*videoState{st}, nil)
}

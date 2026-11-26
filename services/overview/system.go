package overview

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"yotto/services/fsprobe"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
)

const (
	toolVersionTTL  = 10 * time.Minute
	toolMissingTTL  = time.Minute
	toolProbeLimit  = 5 * time.Second
	tmpWalkMaxFiles = 10000
	diskProbeTTL    = 30 * time.Second
	diskProbeWait   = 100 * time.Millisecond
)

// Tools whose version the overview shows; the first line of "<tool> -version" is parsed.
var Tools = []string{"ffmpeg", "ffprobe"}

// extraTool is a tool registered by another service, e.g. yt-dlp at its own path.
type extraTool struct {
	name  string
	probe func(ctx context.Context) ToolVersion
}

type ToolVersion struct {
	Name    string
	Version string
	// Error is set when the tool could not be run.
	Error string
}

type toolEntry struct {
	v       ToolVersion
	expires time.Time
}

type toolCache struct {
	dir string

	mu      sync.Mutex
	entries map[string]toolEntry
	// one probe per tool at a time; concurrent callers wait for its result
	probing map[string]chan struct{}
}

func newToolCache(dir string) *toolCache {
	return &toolCache{dir: dir, entries: map[string]toolEntry{}, probing: map[string]chan struct{}{}}
}

var rexToolVersion = regexp.MustCompile(`^\S+ version (\S+)`)

func (c *toolCache) get(ctx context.Context, name string) ToolVersion {
	for {
		c.mu.Lock()
		if e, ok := c.entries[name]; ok && time.Now().Before(e.expires) {
			c.mu.Unlock()
			return e.v
		}
		if wait, ok := c.probing[name]; ok {
			c.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return ToolVersion{Name: name, Error: "abgebrochen"}
			}
		}
		done := make(chan struct{})
		c.probing[name] = done
		c.mu.Unlock()

		v := c.probe(ctx, name)
		ttl := toolVersionTTL
		if v.Error != "" {
			ttl = toolMissingTTL
		}
		c.mu.Lock()
		if ctx.Err() == nil {
			c.entries[name] = toolEntry{v: v, expires: time.Now().Add(ttl)}
		}
		delete(c.probing, name)
		close(done)
		c.mu.Unlock()
		return v
	}
}

func (c *toolCache) probe(ctx context.Context, name string) ToolVersion {
	pctx, cancel := context.WithTimeout(ctx, toolProbeLimit)
	defer cancel()
	res, err := cmdext.Runner(name).
		Arg("-version").
		Context(pctx).
		KillProcessGroup().
		InheritEnv().
		Dir(c.dir).
		FailOnExitCode().
		Run()
	if err != nil {
		return ToolVersion{Name: name, Error: "nicht gefunden"}
	}
	line, _, _ := strings.Cut(res.StdOut, "\n")
	if m := rexToolVersion.FindStringSubmatch(line); m != nil {
		return ToolVersion{Name: name, Version: m[1]}
	}
	return ToolVersion{Name: name, Version: strings.TrimSpace(line)}
}

// RegisterTool adds a tool whose version the service behind probe determines (and caches) itself.
func (s *Service) RegisterTool(name string, probe func(ctx context.Context) ToolVersion) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.extraTools = append(s.extraTools, extraTool{name: name, probe: probe})
}

// ToolVersions returns the versions of Tools and the registered tools (cached; probed in parallel when expired).
func (s *Service) ToolVersions(ctx context.Context) []ToolVersion {
	s.mu.Lock()
	extra := append([]extraTool(nil), s.extraTools...)
	s.mu.Unlock()
	res := make([]ToolVersion, len(Tools)+len(extra))
	var wg sync.WaitGroup
	for i, t := range Tools {
		wg.Go(func() { res[i] = s.tools.get(ctx, t) })
	}
	for i, t := range extra {
		wg.Go(func() {
			v := t.probe(ctx)
			v.Name = t.name
			res[len(Tools)+i] = v
		})
	}
	wg.Wait()
	return res
}

// WarmUp probes the tool versions in the background, so the first overview does not wait for them.
func (s *Service) WarmUp(ctx context.Context) {
	go s.ToolVersions(ctx)
}

type Disk struct {
	Label string
	Path  string
	// Missing: the path does not exist; the other fields are zero.
	Missing bool
	// Unknown: not measured yet or the file system does not answer (text for the page); the other fields are zero.
	Unknown string
	Total   uint64
	Free    uint64
	// Content is the size of the files below Path; -1 = not measured.
	Content int64
	// ContentCapped: the walk stopped early, Content is a lower bound.
	ContentCapped bool
}

func (d Disk) UsedFraction() float64 {
	if d.Total == 0 {
		return 0
	}
	return float64(d.Total-d.Free) / float64(d.Total)
}

type SystemInfo struct {
	Tools   []ToolVersion
	DBPath  string
	DBSize  int64
	Disks   []Disk
	JobLogs LogFolder
	// JobLogLimit is the total size above which the daily cleanup deletes the oldest logs (bytes).
	JobLogLimit int64
	Started     time.Time
}

// LogFolder sums the job logs (one flat folder).
type LogFolder struct {
	Path  string
	Files int
	Bytes int64
	// Pending: not measured yet
	Pending bool
}

func logFolder(dir string) LogFolder {
	lf := LogFolder{Path: absPath(dir)}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return lf
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		if fi, err := e.Info(); err == nil {
			lf.Files++
			lf.Bytes += fi.Size()
		}
	}
	return lf
}

func (s *Service) System(ctx context.Context) SystemInfo {
	info := SystemInfo{
		Tools:   s.ToolVersions(ctx),
		DBPath:  absPath(s.conf.DBPath()),
		Started: s.started,
	}
	for _, suffix := range []string{"", "-wal"} {
		if fi, err := os.Stat(s.conf.DBPath() + suffix); err == nil {
			info.DBSize += fi.Size()
		}
	}
	if lr := s.jobLogs.Get(); lr.Pending {
		info.JobLogs = LogFolder{Path: absPath(s.conf.JobLogDir()), Pending: true}
	} else {
		info.JobLogs = lr.Value
	}
	info.JobLogLimit = s.jobs.LogLimitBytes(ctx)
	r := s.disks.Get()
	info.Disks = r.Value
	if r.Pending {
		info.Disks = []Disk{
			unknownDisk("Daten", s.conf.DataDir, r),
			unknownDisk("Cache", s.conf.CacheDir, r),
			unknownDisk("Temp", s.conf.TmpDir(), r),
		}
	}
	return info
}

func diskInfo(label string, path string, measure bool) Disk {
	d := Disk{Label: label, Path: absPath(path), Content: -1}
	if _, err := os.Stat(path); err != nil {
		d.Missing = true
		return d
	}
	d.Total, d.Free, _ = diskSpace(path)
	if measure {
		d.Content, d.ContentCapped = dirSize(path)
	}
	return d
}

func dirSize(root string) (int64, bool) {
	var n int64
	files := 0
	capped := false
	_ = filepath.WalkDir(root, func(_ string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if files >= tmpWalkMaxFiles {
			capped = true
			return fs.SkipAll
		}
		if e.Type().IsRegular() {
			files++
			if fi, err := e.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n, capped
}

func absPath(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// CacheDisk is the free space of the cache volume (one statfs, no walk).
func (s *Service) CacheDisk() Disk {
	r := s.cacheDisk.Get()
	if r.Pending {
		return unknownDisk("Cache", s.conf.CacheDir, r)
	}
	return r.Value
}

func unknownDisk[T any](label string, path string, r fsprobe.Result[T]) Disk {
	d := Disk{Label: label, Path: absPath(path), Content: -1, Unknown: "wird geprüft"}
	if r.Busy >= time.Second {
		d.Unknown = "reagiert nicht"
	}
	return d
}

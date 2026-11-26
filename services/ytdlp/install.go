package ytdlp

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"yotto"
	"yotto/models"
	"yotto/services/events"
	"yotto/services/jobs"

	"git.blackforestbytes.com/BlackForestBytes/goext/cmdext"
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

const (
	// DefaultReleaseBase serves /latest (redirect to /tag/<version>) and /download/<version>/<asset>.
	DefaultReleaseBase = "https://github.com/yt-dlp/yt-dlp/releases"
	// the Python zipapp; the image has python3
	releaseAsset = "yt-dlp"
	releaseSums  = "SHA2-256SUMS"
	maxAssetSize = 64 << 20
	maxSumsSize  = 1 << 20
	httpTimeout  = 5 * time.Minute
)

// State is the result of the last update check (setting models.SettingYtdlpState).
type State struct {
	Version     string     `json:"version,omitempty"`
	Latest      string     `json:"latest,omitempty"`
	CheckedAt   *time.Time `json:"checked_at,omitempty"`
	InstalledAt *time.Time `json:"installed_at,omitempty"`
	Error       string     `json:"error,omitempty"`
}

var rexVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]{0,63}$`)

func (s *Service) loadState(ctx context.Context) (State, error) {
	var st State
	raw, ok, err := s.db.GetSetting(ctx, models.SettingYtdlpState)
	if err != nil || !ok || raw == "" {
		return st, err
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return State{}, nil
	}
	return st, nil
}

func (s *Service) saveState(ctx context.Context, st State) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return exerr.Wrap(err, "failed to marshal yt-dlp state").WithType(yotto.ErrInternal).Build()
	}
	return s.db.SetSetting(ctx, models.SettingYtdlpState, string(raw))
}

// latestVersion reads the tag that <base>/latest redirects to.
func (s *Service) latestVersion(ctx context.Context) (string, error) {
	cl := *s.http
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.conf.ReleaseBase+"/latest", nil)
	if err != nil {
		return "", exerr.Wrap(err, "failed to build request").WithType(yotto.ErrInternal).Build()
	}
	resp, err := cl.Do(req)
	if err != nil {
		return "", exerr.Wrap(err, "Neueste yt-dlp-Version nicht abrufbar").WithType(yotto.ErrExternal).Build()
	}
	defer func() { _ = resp.Body.Close() }()
	loc := resp.Header.Get("Location")
	if resp.StatusCode < 300 || resp.StatusCode >= 400 || !strings.Contains(loc, "/tag/") {
		return "", exerr.New(yotto.ErrExternal, "Neueste yt-dlp-Version nicht abrufbar: HTTP "+resp.Status).Build()
	}
	v := path.Base(strings.TrimRight(loc, "/"))
	if !rexVersion.MatchString(v) {
		return "", exerr.New(yotto.ErrExternal, "Unerwartete yt-dlp-Version „"+v+"“").Build()
	}
	return v, nil
}

func (s *Service) fetch(ctx context.Context, url string, limit int64, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return exerr.Wrap(err, "failed to build request").WithType(yotto.ErrInternal).Build()
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return exerr.Wrap(err, "Download fehlgeschlagen").WithType(yotto.ErrExternal).Str("url", url).Build()
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return exerr.New(yotto.ErrExternal, "Download fehlgeschlagen: HTTP "+resp.Status).Str("url", url).Build()
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return exerr.Wrap(err, "Download abgebrochen").WithType(yotto.ErrExternal).Str("url", url).Build()
	}
	if n > limit {
		return exerr.New(yotto.ErrExternal, "Download zu groß").Str("url", url).Build()
	}
	return nil
}

// expectedSum reads the checksum of the asset from the release's SHA2-256SUMS.
func (s *Service) expectedSum(ctx context.Context, version string) (string, error) {
	var buf strings.Builder
	if err := s.fetch(ctx, s.conf.ReleaseBase+"/download/"+version+"/"+releaseSums, maxSumsSize, &buf); err != nil {
		return "", err
	}
	sc := bufio.NewScanner(strings.NewReader(buf.String()))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == releaseAsset {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", exerr.New(yotto.ErrExternal, releaseSums+" enthält keine Prüfsumme für "+releaseAsset).Build()
}

// probeVersion runs "<bin> --version" and returns its first line.
func probeVersion(ctx context.Context, dir string, bin string, args ...string) (string, error) {
	if len(args) == 0 {
		args = []string{"--version"}
	}
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := cmdext.Runner(bin).Args(args).Context(pctx).KillProcessGroup().InheritEnv().Dir(dir).FailOnExitCode().Run()
	if err != nil {
		return "", exerr.Wrap(err, "failed to run "+bin).WithType(yotto.ErrProcess).NoLog().Build()
	}
	line, _, _ := strings.Cut(strings.TrimSpace(res.StdOut), "\n")
	return strings.TrimSpace(line), nil
}

// UpdateParams: Force reinstalls even when the latest version is installed.
type UpdateParams struct {
	Force bool `json:"force,omitempty"`
}

func (s *Service) runUpdate(ctx context.Context, r *jobs.Run, p UpdateParams) error {
	st, err := s.loadState(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	st.CheckedAt = &now

	err = s.update(ctx, r, p, &st)
	if err != nil {
		st.Error = jobs.ErrorText(err)
	} else {
		st.Error = ""
	}
	if serr := s.saveState(context.WithoutCancel(ctx), st); serr != nil && err == nil {
		err = serr
	}
	s.versions.invalidate()
	return err
}

func (s *Service) update(ctx context.Context, r *jobs.Run, p UpdateParams, st *State) error {
	bin := s.conf.Binary
	dir := filepath.Dir(bin)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return exerr.Wrap(err, "failed to create bin directory").WithType(yotto.ErrFilesystem).Str("dir", dir).Build()
	}

	cur := ""
	if _, err := os.Stat(bin); err == nil {
		if v, err := probeVersion(ctx, dir, bin); err == nil {
			cur = v
		} else {
			r.Warnf("Installierte Version nicht lesbar: %s", exerr.FromError(err).Message)
		}
	}
	if cur == "" {
		r.Logf("yt-dlp ist nicht installiert (%s)", bin)
	} else {
		r.Logf("Installiert: %s", cur)
	}
	st.Version = cur

	latest, err := s.latestVersion(ctx)
	if err != nil {
		return err
	}
	st.Latest = latest
	r.Logf("Neueste Version: %s", latest)
	if cur == latest && !p.Force {
		r.SetResult("aktuell: " + cur)
		return nil
	}

	versioned := filepath.Join(dir, filepath.Base(bin)+"-"+latest)
	tmp := versioned + ".download"
	defer func() { _ = os.Remove(tmp) }()

	sum, err := s.expectedSum(ctx, latest)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return exerr.Wrap(err, "failed to create file").WithType(yotto.ErrFilesystem).Str("file", tmp).Build()
	}
	h := sha256.New()
	r.Logf("Lade %s/download/%s/%s", s.conf.ReleaseBase, latest, releaseAsset)
	err = s.fetch(ctx, s.conf.ReleaseBase+"/download/"+latest+"/"+releaseAsset, maxAssetSize, io.MultiWriter(f, h))
	if cerr := f.Close(); err == nil && cerr != nil {
		err = exerr.Wrap(cerr, "failed to write file").WithType(yotto.ErrFilesystem).Str("file", tmp).Build()
	}
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return exerr.New(yotto.ErrExternal, "Prüfsumme von yt-dlp "+latest+" stimmt nicht").Str("want", sum).Str("got", got).Build()
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return exerr.Wrap(err, "failed to chmod").WithType(yotto.ErrFilesystem).Str("file", tmp).Build()
	}
	res, err := r.Exec(ctx, dir, tmp, "--version")
	if err != nil {
		return exerr.Wrap(err, "Neue yt-dlp-Version startet nicht").WithType(yotto.ErrProcess).Build()
	}
	got, _, _ := strings.Cut(strings.TrimSpace(res.StdOut), "\n")
	got = strings.TrimSpace(got)
	if err := os.Rename(tmp, versioned); err != nil {
		return exerr.Wrap(err, "failed to move file").WithType(yotto.ErrFilesystem).Str("file", versioned).Build()
	}
	prev, _ := filepath.EvalSymlinks(bin)
	if err := replaceLink(bin, filepath.Base(versioned)); err != nil {
		return err
	}
	removeOldVersions(dir, filepath.Base(bin), append([]string{versioned, prev}, s.binariesInUse()...)...)

	now := s.now()
	st.Version, st.InstalledAt = got, &now
	from := cur
	if from == "" {
		from = "(none)"
	}
	if err := s.events.Write(ctx, events.Entry{
		Type:    models.EventYtdlpUpdated,
		Text:    "yt-dlp updated: " + from + " → " + got,
		Details: map[string]any{"from": cur, "to": got, "release": latest},
	}); err != nil {
		return err
	}
	if cur == "" {
		r.SetResult("installiert: " + got)
	} else {
		r.SetResult(cur + " → " + got)
	}
	return nil
}

// replaceLink points the symlink link at target (relative) atomically, replacing a file or link at that path.
// Running downloads keep their versioned file: Python's zipimport reopens the archive by path.
func replaceLink(link string, target string) error {
	tmp := link + ".link"
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return exerr.Wrap(err, "failed to create symlink").WithType(yotto.ErrFilesystem).Str("link", tmp).Build()
	}
	if err := os.Rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return exerr.Wrap(err, "failed to replace symlink").WithType(yotto.ErrFilesystem).Str("link", link).Build()
	}
	return nil
}

// UseBinary keeps the versioned binary path (from Binary) from being removed by an update until release is called;
// a download may run for longer than two updates.
func (s *Service) UseBinary(path string) (release func()) {
	s.inUseMu.Lock()
	defer s.inUseMu.Unlock()
	if s.inUse == nil {
		s.inUse = map[string]int{}
	}
	s.inUse[path]++
	var once sync.Once
	return func() {
		once.Do(func() {
			s.inUseMu.Lock()
			defer s.inUseMu.Unlock()
			if s.inUse[path]--; s.inUse[path] <= 0 {
				delete(s.inUse, path)
			}
		})
	}
}

func (s *Service) binariesInUse() []string {
	s.inUseMu.Lock()
	defer s.inUseMu.Unlock()
	res := make([]string, 0, len(s.inUse))
	for p := range s.inUse {
		res = append(res, p)
	}
	return res
}

// removeOldVersions deletes versioned binaries other than the ones to keep (current, previous, in use).
func removeOldVersions(dir string, base string, keep ...string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, base+"-") || e.IsDir() {
			continue
		}
		p := filepath.Join(dir, name)
		kept := false
		for _, k := range keep {
			if k != "" && filepath.Clean(k) == p {
				kept = true
			}
		}
		if !kept {
			_ = os.Remove(p)
		}
	}
}

// Installed reports whether the binary (or its link target) exists.
func (s *Service) Installed() bool {
	_, err := os.Stat(s.conf.Binary)
	return err == nil
}

// Binary is the resolved path of the installed yt-dlp; run this path, not the link, so an update during a download
// does not swap the file under the running process.
func (s *Service) Binary() (string, error) {
	p, err := filepath.EvalSymlinks(s.conf.Binary)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", exerr.New(yotto.ErrConfig, "yt-dlp ist nicht installiert (Update-Job auf der yt-dlp-Seite starten)").Str("binary", s.conf.Binary).Build()
		}
		return "", exerr.Wrap(err, "failed to resolve yt-dlp binary").WithType(yotto.ErrFilesystem).Str("binary", s.conf.Binary).Build()
	}
	return p, nil
}

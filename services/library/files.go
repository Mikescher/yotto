package library

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"yotto"
	"yotto/models"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

var videoExts = map[string]bool{
	"mkv": true, "mp4": true, "webm": true, "avi": true, "flv": true, "wmv": true, "mpg": true, "mpeg": true,
	"m4v": true, "mov": true,
}

// order matters: the first existing one is the thumbnail
var thumbExts = []string{"jpg", "jpeg", "webp", "png"}

// ThumbExts are the extensions of thumbnail sidecars (<basename>.<ext>), the preferred one first.
func ThumbExts() []string {
	return slices.Clone(thumbExts)
}

// yt-dlp leftovers: format streams before merging (x.f616.mp4, x.f251-drc.webm) and temp files (x.temp.mkv, x.part.mp4)
var rexPartial = regexp.MustCompile(`(?i)\.(f\d+(-[a-z0-9]+)?|temp|part)\.[a-z0-9]+$`)

// bump to force a re-parse of all videos when parsing rules change
const scanSigVersion = "2"

type fileEntry struct {
	Name  string
	Size  int64
	MTime time.Time
}

type dirListing struct {
	// relative to the library root, '/'-separated, "" for the root
	Rel   string
	Files map[string]fileEntry
}

// listTree reads root and its subdirectories up to depth levels below it. Symlinks are followed only while they
// stay inside root: the media routes open files through os.Root and could not serve anything outside.
func listTree(root string, depth int) ([]dirListing, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, exerr.Wrap(err, "failed to resolve library folder").WithType(yotto.ErrFilesystem).Str("path", root).Build()
	}
	var res []dirListing
	var walk func(rel string, depth int) error
	walk = func(rel string, depth int) error {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		entries, err := os.ReadDir(abs)
		if err != nil {
			return exerr.Wrap(err, "failed to read directory").WithType(yotto.ErrFilesystem).Str("dir", abs).Build()
		}
		dl := dirListing{Rel: rel, Files: make(map[string]fileEntry, len(entries))}
		var subdirs []string
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				continue // vanished between ReadDir and Lstat
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				target, err := filepath.EvalSymlinks(filepath.Join(abs, name))
				if err != nil {
					continue // dangling link
				}
				if rel, err := filepath.Rel(realRoot, target); err != nil || !filepath.IsLocal(rel) {
					continue
				}
				fi, err = os.Stat(target)
				if err != nil {
					continue
				}
			}
			switch {
			case fi.IsDir():
				subdirs = append(subdirs, name)
			case fi.Mode().IsRegular():
				dl.Files[name] = fileEntry{Name: name, Size: fi.Size(), MTime: fi.ModTime()}
			}
		}
		res = append(res, dl)
		if depth > 0 {
			sort.Strings(subdirs)
			for _, sd := range subdirs {
				if err := walk(path.Join(rel, sd), depth-1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk("", depth); err != nil {
		return nil, err
	}
	return res, nil
}

func fileExt(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return strings.ToLower(name[i+1:])
	}
	return ""
}

func isVideoFile(name string) bool {
	return videoExts[fileExt(name)] && !rexPartial.MatchString(name)
}

// compileGlob turns a '*'/'?' pattern into a regex matching the whole name, case-insensitively (legacy filter
// semantics). Nil matches everything.
func compileGlob(pattern string) (*regexp.Regexp, error) {
	if pattern == "" || pattern == "*" {
		return nil, nil
	}
	var sb strings.Builder
	sb.WriteString("(?is)^")
	for _, r := range pattern {
		switch r {
		case '*':
			sb.WriteString(".*")
		case '?':
			sb.WriteString(".")
		default:
			sb.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	sb.WriteString("$")
	rex, err := regexp.Compile(sb.String())
	if err != nil {
		return nil, exerr.Wrap(err, "invalid file filter").WithType(yotto.ErrConfig).Str("filter", pattern).Build()
	}
	return rex, nil
}

// candidate is a video file with its sidecars, as found on disk.
type candidate struct {
	RelPath string
	Dir     string
	Video   fileEntry
	Base    string

	InfoJSON *fileEntry
	InfoTOML *fileEntry
	Desc     *fileEntry
	Thumb    *fileEntry
	// lang -> file
	Subs map[string]fileEntry
}

func (c candidate) relOf(f *fileEntry) *string {
	if f == nil {
		return nil
	}
	return new(path.Join(c.Dir, f.Name))
}

// thumbSig is models.ThumbSig of the sidecar image, models.ThumbSigFrame without one.
func (c candidate) thumbSig() string {
	if c.Thumb == nil {
		return models.ThumbSigFrame
	}
	return models.ThumbSig(strings.TrimPrefix(path.Ext(c.Thumb.Name), "."), c.Thumb.Size, c.Thumb.MTime)
}

func findCandidates(dirs []dirListing, filter *regexp.Regexp) []candidate {
	var res []candidate
	for _, d := range dirs {
		names := make([]string, 0, len(d.Files))
		for n := range d.Files {
			names = append(names, n)
		}
		sort.Strings(names)

		for _, n := range names {
			if !isVideoFile(n) || (filter != nil && !filter.MatchString(n)) {
				continue
			}
			base := n[:len(n)-len(fileExt(n))-1]
			c := candidate{RelPath: path.Join(d.Rel, n), Dir: d.Rel, Video: d.Files[n], Base: base}
			if f, ok := d.Files[base+".info.json"]; ok {
				c.InfoJSON = &f
			}
			if f, ok := d.Files[base+".info.toml"]; ok {
				c.InfoTOML = &f
			}
			if f, ok := d.Files[base+".description"]; ok {
				c.Desc = &f
			}
			for _, ext := range thumbExts {
				if f, ok := d.Files[base+"."+ext]; ok {
					c.Thumb = &f
					break
				}
			}
			prefix := base + "."
			for _, sn := range names {
				if strings.HasPrefix(sn, prefix) && strings.HasSuffix(sn, ".vtt") && len(sn) > len(prefix)+len(".vtt") {
					if c.Subs == nil {
						c.Subs = map[string]fileEntry{}
					}
					c.Subs[sn[len(prefix):len(sn)-len(".vtt")]] = d.Files[sn]
				}
			}
			res = append(res, c)
		}
	}
	return res
}

// signature changes whenever the video, any sidecar or a setting that affects parsing changes.
func (c candidate) signature(titleFromFilename bool) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "v%s|tff=%t\n", scanSigVersion, titleFromFilename)
	write := func(kind string, f *fileEntry) {
		if f != nil {
			_, _ = fmt.Fprintf(h, "%s\t%s\t%d\t%d\n", kind, f.Name, f.Size, f.MTime.UnixNano())
		}
	}
	write("video", &c.Video)
	write("json", c.InfoJSON)
	write("toml", c.InfoTOML)
	write("desc", c.Desc)
	write("thumb", c.Thumb)
	langs := make([]string, 0, len(c.Subs))
	for l := range c.Subs {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	for _, l := range langs {
		f := c.Subs[l]
		write("sub", &f)
	}
	return hex.EncodeToString(h.Sum(nil))
}

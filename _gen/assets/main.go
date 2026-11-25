// Bundles web/ts and web/css with esbuild and copies web/static into webassets/dist.
// Every output file carries a content hash in its name; dist/manifest.json maps logical names
// (app.js, app.css, favicon.svg, …) to the hashed file names.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

const (
	outDir    = "webassets/dist"
	staticDir = "web/static"
)

var entryPoints = map[string]string{
	"web/ts/main.ts":   "app.js",
	"web/css/main.css": "app.css",
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "[assets] "+err.Error())
		os.Exit(1)
	}
}

func run() error {
	if err := os.RemoveAll(outDir); err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	// keeps the go:embed pattern valid in a fresh checkout before the first generate
	if err := os.WriteFile(filepath.Join(outDir, ".gitkeep"), nil, 0o644); err != nil {
		return err
	}

	manifest := map[string]string{}

	if err := bundle(manifest); err != nil {
		return err
	}
	if err := copyStatic(manifest); err != nil {
		return err
	}

	bin, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outDir, "manifest.json"), bin, 0o644); err != nil {
		return err
	}

	keys := make([]string, 0, len(manifest))
	for k := range manifest {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("[assets] %-24s -> %s\n", k, manifest[k])
	}
	return nil
}

func bundle(manifest map[string]string) error {
	eps := make([]string, 0, len(entryPoints))
	for k := range entryPoints {
		eps = append(eps, k)
	}
	sort.Strings(eps)

	res := api.Build(api.BuildOptions{
		EntryPoints:       eps,
		Bundle:            true,
		Write:             true,
		Outdir:            outDir,
		Outbase:           "web",
		EntryNames:        "app.[hash]",
		AssetNames:        "assets/[name].[hash]",
		MinifyWhitespace:  true,
		MinifyIdentifiers: true,
		MinifySyntax:      true,
		Sourcemap:         api.SourceMapLinked,
		Target:            api.ES2020,
		Format:            api.FormatIIFE,
		Metafile:          true,
		LogLevel:          api.LogLevelWarning,
		Loader: map[string]api.Loader{
			".svg":   api.LoaderFile,
			".png":   api.LoaderFile,
			".woff2": api.LoaderFile,
			".woff":  api.LoaderFile,
		},
	})
	if len(res.Errors) > 0 {
		msgs := api.FormatMessages(res.Errors, api.FormatMessagesOptions{Kind: api.ErrorMessage})
		return fmt.Errorf("esbuild failed:\n%s", strings.Join(msgs, "\n"))
	}

	var meta struct {
		Outputs map[string]struct {
			EntryPoint string `json:"entryPoint"`
		} `json:"outputs"`
	}
	if err := json.Unmarshal([]byte(res.Metafile), &meta); err != nil {
		return err
	}

	for out, info := range meta.Outputs {
		logical, ok := entryPoints[filepath.ToSlash(info.EntryPoint)]
		if !ok {
			continue
		}
		rel, err := filepath.Rel(outDir, out)
		if err != nil {
			return err
		}
		manifest[logical] = filepath.ToSlash(rel)
	}

	for _, logical := range entryPoints {
		if _, ok := manifest[logical]; !ok {
			return fmt.Errorf("esbuild produced no output for %s", logical)
		}
	}
	return nil
}

func copyStatic(manifest map[string]string) error {
	return filepath.WalkDir(staticDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)

		rel, err := filepath.Rel(staticDir, path)
		if err != nil {
			return err
		}
		ext := filepath.Ext(rel)
		hashed := strings.TrimSuffix(rel, ext) + "." + strings.ToUpper(hex.EncodeToString(sum[:])[:8]) + ext

		dst := filepath.Join(outDir, hashed)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return err
		}

		manifest[filepath.ToSlash(rel)] = filepath.ToSlash(hashed)
		return nil
	})
}

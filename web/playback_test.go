package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/evanw/esbuild/pkg/api"
)

// TestPlaybackChoice runs web/ts/core/playback.test.ts: which source the player picks per browser and play mode.
func TestPlaybackChoice(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	out := filepath.Join(t.TempDir(), "playback.test.js")
	res := api.Build(api.BuildOptions{
		EntryPoints: []string{"ts/core/playback.test.ts"},
		Bundle:      true,
		Platform:    api.PlatformNode,
		Format:      api.FormatCommonJS,
		Outfile:     out,
		Write:       true,
		LogLevel:    api.LogLevelSilent,
	})
	for _, m := range res.Errors {
		t.Errorf("esbuild: %s", m.Text)
	}
	if t.Failed() {
		return
	}
	cmd := exec.Command(node, out)
	cmd.Dir = filepath.Dir(out)
	cmd.Env = os.Environ()
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	t.Log(string(b))
}

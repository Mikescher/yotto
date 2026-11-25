package jobs

import (
	"context"
	"os"
	"strconv"
)

const TypeDevProcess = "dev.process"

type devProcessParams struct {
	Seconds int `json:"seconds"`
}

// RegisterDevJobs adds a manually startable job that runs a shell loop for a minute; only for local namespaces,
// to try log tail, progress and cancellation without real work.
func (s *Service) RegisterDevJobs() {
	Register(s, Definition[devProcessParams]{
		Type:        TypeDevProcess,
		Label:       "Test-Prozess (Dev)",
		Pool:        PoolMaintenance,
		ManualStart: true,
		Describe: func(ctx context.Context, p devProcessParams) (Meta, error) {
			return Meta{Title: "sh-Schleife mit Unterprozess"}, nil
		},
		Run: func(ctx context.Context, r *Run, p devProcessParams) error {
			n := p.Seconds
			if n <= 0 {
				n = 60
			}
			script := `sleep 3600 & for i in $(seq 1 ` + strconv.Itoa(n) + `); do echo "tick $i"; [ $((i % 7)) -eq 0 ] && echo "warning at $i" >&2; sleep 1; done; kill $!`
			cmd := r.Command(ctx, os.TempDir(), "sh", "-c", script)
			done := 0
			cmd.ListenStdout(func(string) {
				done++
				r.Progress(int64(done), int64(n))
			})
			res, err := cmd.FailOnExitCode().Run()
			if err != nil {
				return err
			}
			r.SetResult(strconv.Itoa(n) + " Ticks, Exit-Code " + strconv.Itoa(res.ExitCode))
			return nil
		},
	})
}

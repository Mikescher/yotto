package api

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestShutdownEndsMediaStreams(t *testing.T) {
	c, _, app := setupApp(t)
	pid, _ := libraryFixture(t, app)
	ctx := context.Background()

	lib, err := app.DB.GetPlaylistLibrary(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(lib.Path, "long.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(1 << 30); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if _, err := app.Library.Scan(ctx, pid, nil); err != nil {
		t.Fatal(err)
	}
	v := videoByFile(t, app, pid, "long.mkv")
	acc, err := app.DB.GetFirstAdmin(ctx)
	if err != nil || acc == nil {
		t.Fatal(acc, err)
	}

	r := c.r
	if _, err := r.ListenAndServe(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.httpServer.Close() })

	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", r.Port()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := io.WriteString(conn, "GET "+app.MediaURLs.Sign("/media/file/"+string(v.ID), acc.ID)+" HTTP/1.1\r\nHost: localhost\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream: %d", resp.StatusCode)
	}
	// stop reading like a paused player, so the server blocks in Write
	if _, err := io.ReadFull(resp.Body, make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)

	stopCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	start := time.Now()
	app.BeginStop()
	if err := r.Stop(stopCtx); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("shutdown waited %s for an open stream", d)
	}

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, _ := io.Copy(io.Discard, resp.Body)
	if n >= 1<<30-64<<10 {
		t.Error("stream was not cut off")
	}
}

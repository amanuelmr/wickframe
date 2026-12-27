// SPDX-License-Identifier: AGPL-3.0-only

//go:build nightly

package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestLoadOnARunningServer_NFRPERF04 puts NFR-PERF-04's load on the server at
// WICKFRAME_LOAD_ADDR, in personal mode: a fake source of 500 instruments,
// and 200 WebSocket clients with 25 of them each, a tenth reading one frame a
// second. The nightly workflow runs the server in the reference container and
// reads its peak memory (NFR-PERF-06) afterwards.
func TestLoadOnARunningServer_NFRPERF04(t *testing.T) {
	addr := os.Getenv("WICKFRAME_LOAD_ADDR")
	if addr == "" {
		t.Skip("WICKFRAME_LOAD_ADDR is not set")
	}
	const (
		clients     = 200
		slow        = clients / 10
		instruments = 500
		perClient   = 25
	)
	run := 5 * time.Minute
	if d, err := time.ParseDuration(os.Getenv("WICKFRAME_LOAD_DURATION")); err == nil {
		run = d
	}
	body := `{"connector":"fake","slug":"load","settings":{"instruments":"500"}}`
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/api/v1/sources", strings.NewReader(body)) //nolint:gosec // G704: the server under test
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req) //nolint:gosec // G704: the server under test
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/sources = %d %s", res.StatusCode, b)
	}
	symbol := func(n int) string { // DEMO, then DEMO002 and on
		if n == 1 {
			return "load:DEMO"
		}
		return fmt.Sprintf("load:DEMO%03d", n)
	}

	ctx, cancel := context.WithTimeout(t.Context(), run+2*time.Minute)
	defer cancel()
	var (
		frames, healthyEnded, slowEnded atomic.Int64
		clientsDone                     sync.WaitGroup
	)
	for i := range clients {
		c, _, err := websocket.Dial(ctx, "ws://"+addr+"/api/v1/ws", &websocket.DialOptions{Subprotocols: []string{"wickframe.v1"}}) //nolint:bodyclose // closed by the library on success
		if err != nil {
			t.Fatalf("dial client %d: %v", i, err)
		}
		c.SetReadLimit(1 << 20)
		clientsDone.Go(func() {
			defer func() { _ = c.CloseNow() }()
			go func() {
				for j := range perClient {
					msg := fmt.Sprintf(`{"type":"subscribe","id":"r%d","sub":"s%d","channel":"candles","instrument":%q,"tf":"1m"}`, j, j, symbol((i*perClient+j)%instruments+1))
					if c.Write(ctx, websocket.MessageText, []byte(msg)) != nil {
						return
					}
					time.Sleep(60 * time.Millisecond) // within 20 subscribes a second
				}
			}()
			for {
				if i < slow {
					select {
					case <-time.After(time.Second):
					case <-ctx.Done():
						return
					}
				}
				if _, _, err := c.Read(ctx); err != nil {
					if ctx.Err() == nil {
						if i < slow {
							slowEnded.Add(1)
						} else {
							healthyEnded.Add(1)
						}
					}
					return
				}
				frames.Add(1)
			}
		})
	}
	time.Sleep(run)
	t.Logf("NFR-PERF-04: %d clients (%d throttled) on %d instruments for %v: %d frames read, %d healthy and %d throttled clients disconnected",
		clients, slow, instruments, run, frames.Load(), healthyEnded.Load(), slowEnded.Load())
	if n := healthyEnded.Load(); n != 0 {
		t.Errorf("%d healthy clients were disconnected", n)
	}
	cancel()
	clientsDone.Wait()
}

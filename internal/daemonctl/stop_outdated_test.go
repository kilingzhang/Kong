//go:build !ios && !android

package daemonctl

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// serveOutdatedServer stands in for a server from before this protocol: it
// answers /api/status and nothing else.
func serveOutdatedServer(t *testing.T, resolved Config, st kongproto.ServerStatus) {
	t.Helper()
	ln, err := net.Listen("unix", resolved.SocketPath)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(st)
	})
	mux.HandleFunc("/", http.NotFound)
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
}

func TestStopEndsAnOutdatedServerWithTheSameRefusals(t *testing.T) {
	origLookup := processCommandLineLookup
	origGrace := evictGracefulWait
	t.Cleanup(func() {
		processCommandLineLookup = origLookup
		evictGracefulWait = origGrace
	})
	evictGracefulWait = 2 * time.Second

	for _, tc := range []struct {
		name     string
		turns    int
		force    bool
		wantStop bool
	}{
		{name: "busy refuses", turns: 1},
		{name: "busy forced", turns: 1, force: true, wantStop: true},
		{name: "idle", wantStop: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := os.MkdirTemp("/tmp", "kong-old-*")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			resolved, err := ResolveConfig(Config{
				StateDir:   dir,
				SocketPath: filepath.Join(dir, "s.sock"),
				Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
			})
			if err != nil {
				t.Fatal(err)
			}
			pid := spawnTestSleeper(t, false)
			processCommandLineLookup = func(got int) (string, bool) {
				if got != pid {
					return "", false
				}
				return "/tmp/old/kong server run --listen " + resolved.Endpoint + " --state-dir " + resolved.StateDir, true
			}
			serveOutdatedServer(t, resolved, kongproto.ServerStatus{Running: true, PID: pid, Version: "0.2.58-beta.1", ActiveTurns: tc.turns})

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err = Stop(ctx, resolved, StopOptions{Force: tc.force})
			if tc.wantStop {
				if err != nil {
					t.Fatalf("Stop: %v", err)
				}
				if ProcessAlive(pid) {
					t.Fatalf("the outdated server (pid %d) must have stopped", pid)
				}
				return
			}
			var apiErr *kongproto.APIError
			if !errors.As(err, &apiErr) || apiErr.Code != kongproto.ErrCodeConflict {
				t.Fatalf("Stop on a busy outdated server without force = %v, want a conflict", err)
			}
			if !ProcessAlive(pid) {
				t.Fatal("a refused stop must leave the outdated server running")
			}
		})
	}
}

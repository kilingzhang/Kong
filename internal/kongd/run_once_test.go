//go:build !ios && !android

package kongd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

// A command whose connection broke is sent a second time. When Kong restarted
// in between, it no longer knows whether the command ran, so it must not run
// it again. On 2026-12-24 an update of Kong ran a script twice this way.
func TestARestartedKongDoesNotRunACommandASecondTime(t *testing.T) {
	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	httpc := unixHTTPClient(filepath.Join(dir, "s.sock"))
	defer httpc.CloseIdleConnections()
	ran := filepath.Join(t.TempDir(), "ran")
	send := func(key string, firstSent time.Duration) (int, string) {
		t.Helper()
		body, err := json.Marshal(remoteExecCommandArgs("echo ran >> '" + ran + "'"))
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost"+kongproto.RPCPathPrefix+"remote.exec", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(kongproto.HeaderClient, "run-once")
		req.Header.Set(kongproto.HeaderIdempotencyKey, key)
		if firstSent > 0 {
			req.Header.Set(kongproto.HeaderFirstSentMs, strconv.FormatInt(firstSent.Milliseconds(), 10))
		}
		resp, err := httpc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		reply, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(reply)
	}
	runs := func() int {
		raw, err := os.ReadFile(ran)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return strings.Count(string(raw), "ran")
	}

	// First sent before this server started: it may have run already.
	status, reply := send("before", time.Since(srv.startedAt)+time.Minute)
	if status != http.StatusConflict || !strings.Contains(reply, "may have run already") {
		t.Fatalf("a retry from before the restart got %d %s", status, reply)
	}
	if n := runs(); n != 0 {
		t.Fatalf("a retry from before the restart ran %d times", n)
	}

	// Lost on the way to this same server: nothing ran, so it runs now, and
	// one more retry gets the first result.
	time.Sleep(5 * time.Millisecond)
	for range 2 {
		if status, reply := send("lost", time.Millisecond); status != http.StatusOK {
			t.Fatalf("a retry to the same server got %d %s", status, reply)
		}
	}
	if n := runs(); n != 1 {
		t.Fatalf("the command ran %d times, want once", n)
	}
	if status, reply := send("fresh", 0); status != http.StatusOK || runs() != 2 {
		t.Fatalf("a new command got %d %s after %d runs", status, reply, runs())
	}
}

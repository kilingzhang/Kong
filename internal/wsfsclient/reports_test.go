//go:build !ios && !android

package wsfsclient

import (
	"testing"
	"time"
)

// Two signals keep the stream of changes open, and one of them says nothing
// about the workspace. The cache was emptied after each of those, twice a
// minute.
func TestASignalWithoutAGenerationKeepsTheCache(t *testing.T) {
	t.Parallel()
	tr := newMockWSFSTransport()
	tr.files["main.go"] = []byte("package main\n")
	cli := newRecoveryClient(tr, nil)
	defer cli.Close(false)
	mustRead(t, cli, "main.go", 64)
	for cli.streamGen.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	before := cli.CacheBytes()
	tr.streamCh <- `{"type":"ping"}`
	tr.streamCh <- `{"type":"ping","workspace_gen":1}`
	tr.streamCh <- `{"type":"ping","workspace_gen":1}`
	time.Sleep(50 * time.Millisecond)
	if got := cli.CacheBytes(); got != before || got == 0 {
		t.Fatalf("the cache holds %d bytes after the signals, want %d", got, before)
	}
}

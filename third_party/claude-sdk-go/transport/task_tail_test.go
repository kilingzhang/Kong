package transport

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTailTaskOutputWithStopFlushesTrailingChunk(t *testing.T) {
	root := t.TempDir()
	sessionID := "sess-tail"
	taskID := "task-1"
	path := filepath.Join(root, "proj-hash", sessionID, "tasks", taskID+".output")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("first line\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var chunks []string
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopCh := make(chan struct{})
	done := make(chan struct{})

	go func() {
		defer close(done)
		TailTaskOutputWithStop(ctx, stopCh, root, sessionID, taskID, func(s string) {
			mu.Lock()
			chunks = append(chunks, s)
			mu.Unlock()
		})
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(chunks)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Write trailing chunk without waiting for tick, then trigger graceful stop.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("trailing final line\n"); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	close(stopCh)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("TailTaskOutputWithStop did not exit after stopCh closed")
	}

	mu.Lock()
	joined := strings.Join(chunks, "")
	mu.Unlock()
	if !strings.Contains(joined, "first line\n") || !strings.Contains(joined, "trailing final line\n") {
		t.Fatalf("expected graceful stop to flush trailing chunk, got %q", joined)
	}
}

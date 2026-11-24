package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

func shortTempDir(t *testing.T) (string, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "kdchk-")
	if err != nil {
		dir = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
	}
	return dir, filepath.Join(dir, "s.sock")
}

func TestChunkedResponseAndEventExceedingMaxMessageBytes(t *testing.T) {
	dir, sock := shortTempDir(t)
	resolved, err := ResolveConfig(Config{StateDir: dir, SocketPath: sock, DisableMCPHTTP: true})
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	largePayload := strings.Repeat("0123456789abcdef", 160*1024) // ~2.56 MiB (> 1 MiB MaxMessageBytes)
	srv.RegisterMethod("test.large_response", "Returns a >1 MiB payload", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		return map[string]string{"blob": largePayload}, nil
	})
	srv.RegisterMethod("test.emit_large_event", "Broadcasts a >1 MiB event", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		srv.mu.Lock()
		srv.broadcastAllLocked("test_large_event", map[string]string{"blob": largePayload})
		srv.mu.Unlock()
		return map[string]bool{"ok": true}, nil
	})
	srv.RegisterMethod("test.echo_large_request", "Accepts a >1 MiB request payload", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		var in map[string]string
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return map[string]any{"len": len(in["blob"]), "prefix": in["blob"][:16]}, nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	// Wait until server is accepting connections.
	evCh := make(chan string, 1)
	var chunkClient *Client
	var lastErr error
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c, _, cErr := Connect(ctx, ClientOptions{
			Config:    resolved,
			AutoStart: false,
			OnEvent: func(ev SequencedEvent) {
				if ev.Type == "test_large_event" {
					var m map[string]string
					if json.Unmarshal(ev.Data, &m) == nil {
						evCh <- m["blob"]
					}
				}
			},
		})
		if cErr == nil {
			chunkClient = c
			break
		}
		lastErr = cErr
		time.Sleep(15 * time.Millisecond)
	}
	if chunkClient == nil {
		t.Fatalf("failed to connect chunk-capable client: %v", lastErr)
	}
	defer chunkClient.Close(ctx)

	if !chunkClient.SupportsFeature(FeatureChunkedMessages) {
		t.Fatalf("expected server welcome to advertise %q", FeatureChunkedMessages)
	}

	// 1. Chunk-capable client receives >1 MiB response transparently.
	var resp map[string]string
	if _, err := chunkClient.Call(ctx, "test.large_response", nil, &resp); err != nil {
		t.Fatalf("chunked large response failed: %v", err)
	}
	if resp["blob"] != largePayload {
		t.Fatalf("chunked response mismatch: got len=%d want len=%d", len(resp["blob"]), len(largePayload))
	}

	// 2. Chunk-capable client receives >1 MiB broadcast event transparently without disconnect.
	if _, err := chunkClient.Call(ctx, "test.emit_large_event", nil, nil); err != nil {
		t.Fatalf("emit large event RPC failed: %v", err)
	}
	select {
	case got := <-evCh:
		if got != largePayload {
			t.Fatalf("chunked event mismatch: got len=%d want len=%d", len(got), len(largePayload))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for chunked large event")
	}

	// 2b. Chunk-capable client sends a >1 MiB request transparently to the server.
	var echoResp struct {
		Len    int    `json:"len"`
		Prefix string `json:"prefix"`
	}
	if _, err := chunkClient.Call(ctx, "test.echo_large_request", map[string]string{"blob": largePayload}, &echoResp); err != nil {
		t.Fatalf("chunked large request failed: %v", err)
	}
	if echoResp.Len != len(largePayload) || echoResp.Prefix != largePayload[:16] {
		t.Fatalf("chunked request echo mismatch: got %+v want len=%d", echoResp, len(largePayload))
	}

	// 3. Legacy client without chunked_messages still receives 413 too_large on >1 MiB response.
	legacyClient, _, err := Connect(ctx, ClientOptions{
		Config:                 resolved,
		AutoStart:              false,
		DisableChunkedMessages: true,
	})
	if err != nil {
		t.Fatalf("connect legacy client: %v", err)
	}
	defer legacyClient.Close(ctx)

	var legacyResp map[string]string
	_, err = legacyClient.Call(ctx, "test.large_response", nil, &legacyResp)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != ErrCodeTooLarge || apiErr.Status != 413 {
		t.Fatalf("expected legacy client to receive 413 too_large, got %v", err)
	}

	// 4. If full server.bootstrap exceeds MaxMessageBytes on a non-chunked connection
	// (e.g. bloated shared state on an older server), Bootstrap automatically falls back
	// to Lite:true so the client still connects instead of looping on 413 too_large.
	srv.mu.Lock()
	if srv.stateData == nil {
		srv.stateData = make(map[string]any)
	}
	srv.stateData["test_huge_state"] = strings.Repeat("x", MaxMessageBytes+64*1024)
	srv.mu.Unlock()

	fallbackClient, boot, err := Connect(ctx, ClientOptions{
		Config:                 resolved,
		AutoStart:              false,
		DisableChunkedMessages: true,
	})
	if err != nil {
		t.Fatalf("expected Connect to succeed via Lite bootstrap fallback on 413 too_large, got %v", err)
	}
	defer fallbackClient.Close(ctx)
	if boot.ClientID == "" || !boot.ServerStatus.Running {
		t.Fatalf("unexpected fallback bootstrap output: %+v", boot)
	}
}

func TestAgentIndexDeltaBroadcastAndWireProjection(t *testing.T) {
	dir, sock := shortTempDir(t)
	resolved, err := ResolveConfig(Config{StateDir: dir, SocketPath: sock, DisableMCPHTTP: true})
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	var (
		mu          sync.Mutex
		deltaEvents []agentsvc.IndexDelta
		deltaFulls  int
		legacyFulls int
	)

	var cDelta *Client
	var bootDelta BootstrapOutput
	var lastErr error
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c, b, cErr := Connect(ctx, ClientOptions{
			Config:          resolved,
			AutoStart:       false,
			AgentIndexDelta: true,
			OnEvent: func(ev SequencedEvent) {
				mu.Lock()
				defer mu.Unlock()
				switch ev.Type {
				case "agent_index_delta":
					var d agentsvc.IndexDelta
					if json.Unmarshal(ev.Data, &d) == nil {
						deltaEvents = append(deltaEvents, d)
					}
				case "agent_index_changed":
					deltaFulls++
				}
			},
		})
		if cErr == nil {
			cDelta = c
			bootDelta = b
			break
		}
		lastErr = cErr
		time.Sleep(15 * time.Millisecond)
	}
	if cDelta == nil {
		t.Fatalf("failed to connect delta client: %v", lastErr)
	}
	defer cDelta.Close(ctx)

	cLegacy, _, err := Connect(ctx, ClientOptions{
		Config:    resolved,
		AutoStart: false,
		OnEvent: func(ev SequencedEvent) {
			if ev.Type == "agent_index_changed" {
				mu.Lock()
				legacyFulls++
				mu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatalf("connect legacy client: %v", err)
	}
	defer cLegacy.Close(ctx)

	// Add a project via RPC; delta client should receive agent_index_delta, legacy gets agent_index_changed.
	var addOut struct {
		Project agentsvc.Project       `json:"project"`
		Index   agentsvc.IndexSnapshot `json:"index"`
	}
	if _, err := cDelta.Call(ctx, "agent.project.add", map[string]any{
		"name":      "DeltaProj",
		"root_path": t.TempDir(),
	}, &addOut); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}

	waitDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) {
		mu.Lock()
		gotD, gotL := len(deltaEvents), legacyFulls
		mu.Unlock()
		if gotD >= 1 && gotL >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	gotDeltas := append([]agentsvc.IndexDelta(nil), deltaEvents...)
	gotDeltaFulls := deltaFulls
	gotLegacyFulls := legacyFulls
	mu.Unlock()

	if len(gotDeltas) == 0 {
		t.Fatal("expected delta client to receive agent_index_delta")
	}
	if gotDeltaFulls != 0 {
		t.Fatalf("expected delta client to receive 0 full agent_index_changed events, got %d", gotDeltaFulls)
	}
	if gotLegacyFulls == 0 {
		t.Fatal("expected legacy client to receive agent_index_changed")
	}

	cur := bootDelta.AgentIndex
	for _, d := range gotDeltas {
		next, ok := agentsvc.ApplyIndexDelta(cur, d)
		if !ok {
			t.Fatalf("ApplyIndexDelta failed: cur.Rev=%d delta=%+v", cur.Revision, d)
		}
		cur = next
	}
	if len(cur.Projects) != 1 || cur.Projects[0].Name != "DeltaProj" {
		t.Fatalf("expected applied delta snapshot to include DeltaProj, got %+v", cur.Projects)
	}
}

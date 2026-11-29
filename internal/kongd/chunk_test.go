package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/agentproto"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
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
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: dir, SocketPath: sock, DisableMCPHTTP: true})
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	largePayload := strings.Repeat("0123456789abcdef", 160*1024) // ~2.56 MiB (> 1 MiB MaxMessageBytes)
	srv.RegisterMethod("test.large_response", "Returns a >1 MiB payload", false, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		return map[string]string{"blob": largePayload}, nil
	})
	srv.RegisterMethod("test.emit_large_event", "Broadcasts a >1 MiB event", false, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		srv.mu.Lock()
		srv.broadcastAllLocked("test_large_event", map[string]string{"blob": largePayload})
		srv.mu.Unlock()
		return map[string]bool{"ok": true}, nil
	})
	srv.RegisterMethod("test.echo_large_request", "Accepts a >1 MiB request payload", false, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in map[string]string
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
	var chunkClient *kongrpc.Client
	var lastErr error
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c, _, cErr := kongrpc.Connect(ctx, kongrpc.ClientOptions{
			Config:    resolved,
			AutoStart: false,
			OnEvent: func(ev kongrpc.SequencedEvent) {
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

	if !chunkClient.SupportsFeature(kongproto.FeatureChunkedMessages) {
		t.Fatalf("expected server welcome to advertise %q", kongproto.FeatureChunkedMessages)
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
	legacyClient, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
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
	var apiErr *kongproto.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != kongproto.ErrCodeTooLarge || apiErr.Status != 413 {
		t.Fatalf("expected legacy client to receive 413 too_large, got %v", err)
	}

	// 4. If full server.bootstrap exceeds MaxMessageBytes on a non-chunked connection,
	// Bootstrap automatically falls back to Lite:true so the client still connects
	// instead of looping on 413 too_large.
	srv.RegisterMethod("test.huge_doc", strings.Repeat("x", kongproto.MaxMessageBytes+64*1024), false, func(_ context.Context, _ kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		return map[string]bool{"ok": true}, nil
	})

	fallbackClient, boot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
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
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: dir, SocketPath: sock, DisableMCPHTTP: true})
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
		mu              sync.Mutex
		deltaEvents     []agentproto.IndexDelta
		slimDeltaEvents []agentproto.IndexDelta
		deltaFulls      int
		slimFulls       int
		legacyFulls     int
	)

	connectDelta := func(omitMutation bool, onDelta func(agentproto.IndexDelta), onFull func()) (*kongrpc.Client, kongrpc.BootstrapOutput) {
		var cli *kongrpc.Client
		var boot kongrpc.BootstrapOutput
		var lastErr error
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			c, b, cErr := kongrpc.Connect(ctx, kongrpc.ClientOptions{
				Config:          resolved,
				AutoStart:       false,
				AgentIndexDelta: true,
				Bootstrap:       kongrpc.ClientBootstrapOptions{OmitMutationIndex: omitMutation},
				OnEvent: func(ev kongrpc.SequencedEvent) {
					mu.Lock()
					defer mu.Unlock()
					switch ev.Type {
					case "agent_index_delta":
						var d agentproto.IndexDelta
						if json.Unmarshal(ev.Data, &d) == nil {
							onDelta(d)
						}
					case "agent_index_changed":
						onFull()
					}
				},
			})
			if cErr == nil {
				cli = c
				boot = b
				break
			}
			lastErr = cErr
			time.Sleep(15 * time.Millisecond)
		}
		if cli == nil {
			t.Fatalf("failed to connect delta client (omitMutation=%v): %v", omitMutation, lastErr)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli, boot
	}

	cLegacyDelta, bootDelta := connectDelta(false, func(d agentproto.IndexDelta) {
		deltaEvents = append(deltaEvents, d)
	}, func() {
		deltaFulls++
	})
	cSlimDelta, bootSlim := connectDelta(true, func(d agentproto.IndexDelta) {
		slimDeltaEvents = append(slimDeltaEvents, d)
	}, func() {
		slimFulls++
	})

	cLegacy, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:    resolved,
		AutoStart: false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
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

	// Legacy delta client (AgentIndexDelta without FeatureOmitMutationIndex) must still receive full "index" in mutation replies.
	var addLegacyOut struct {
		Project agentproto.Project        `json:"project"`
		Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
	}
	if _, err := cLegacyDelta.Call(ctx, "agent.project.add", map[string]any{
		"name":      "DeltaProj",
		"root_path": t.TempDir(),
	}, &addLegacyOut); err != nil {
		t.Fatalf("agent.project.add (legacy delta): %v", err)
	}
	if addLegacyOut.Index == nil || addLegacyOut.Index.Revision == 0 || len(addLegacyOut.Index.Projects) != 1 {
		t.Fatalf("expected non-empty full index for legacy delta client without FeatureOmitMutationIndex, got %+v", addLegacyOut.Index)
	}

	// Opt-in client (FeatureAgentIndexDelta + FeatureOmitMutationIndex) has "index" stripped from mutation replies.
	var addSlimOut struct {
		Project agentproto.Project        `json:"project"`
		Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
	}
	if _, err := cSlimDelta.Call(ctx, "agent.project.add", map[string]any{
		"name":      "SlimDeltaProj",
		"root_path": t.TempDir(),
	}, &addSlimOut); err != nil {
		t.Fatalf("agent.project.add (slim delta): %v", err)
	}
	if addSlimOut.Index != nil {
		t.Fatalf("expected opt-in client mutation RPC reply to omit redundant full index, got rev=%d projects=%d sessions=%d",
			addSlimOut.Index.Revision, len(addSlimOut.Index.Projects), len(addSlimOut.Index.Sessions))
	}

	waitDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) {
		mu.Lock()
		gotD, gotS, gotL := len(deltaEvents), len(slimDeltaEvents), legacyFulls
		mu.Unlock()
		if gotD >= 2 && gotS >= 2 && gotL >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	gotDeltas := append([]agentproto.IndexDelta(nil), deltaEvents...)
	gotSlimDeltas := append([]agentproto.IndexDelta(nil), slimDeltaEvents...)
	gotDeltaFulls := deltaFulls
	gotSlimFulls := slimFulls
	gotLegacyFulls := legacyFulls
	mu.Unlock()

	if len(gotDeltas) < 2 || len(gotSlimDeltas) < 2 {
		t.Fatalf("expected >= 2 agent_index_delta events for both clients, got legacy=%d slim=%d", len(gotDeltas), len(gotSlimDeltas))
	}
	if gotDeltaFulls != 0 || gotSlimFulls != 0 {
		t.Fatalf("expected delta clients to receive 0 full agent_index_changed events, got legacy=%d slim=%d", gotDeltaFulls, gotSlimFulls)
	}
	if gotLegacyFulls < 2 {
		t.Fatalf("expected legacy client to receive >= 2 agent_index_changed events, got %d", gotLegacyFulls)
	}

	applyAll := func(base agentproto.IndexSnapshot, ds []agentproto.IndexDelta) agentproto.IndexSnapshot {
		cur := base
		for _, d := range ds {
			next, ok := agentproto.ApplyIndexDelta(cur, d)
			if !ok {
				t.Fatalf("ApplyIndexDelta failed: cur.Rev=%d delta=%+v", cur.Revision, d)
			}
			cur = next
		}
		return cur
	}
	curLegacy := applyAll(bootDelta.AgentIndex, gotDeltas)
	curSlim := applyAll(bootSlim.AgentIndex, gotSlimDeltas)
	if len(curLegacy.Projects) != 2 || len(curSlim.Projects) != 2 {
		t.Fatalf("expected 2 projects after applying deltas, got legacy=%d slim=%d", len(curLegacy.Projects), len(curSlim.Projects))
	}
}

//go:build !ios && !android

package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestACPOutlivingBackgroundToolBlocksIdleClose(t *testing.T) {
	var (
		mu     sync.Mutex
		sendFn func(any)
	)

	factory := func(context.Context, SpawnSpec) (StdioPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		var writeMu sync.Mutex
		send := func(v any) {
			raw, _ := json.Marshal(v)
			raw = append(raw, '\n')
			writeMu.Lock()
			_, _ = serverOut.Write(raw)
			writeMu.Unlock()
		}
		mu.Lock()
		sendFn = send
		mu.Unlock()

		go func() {
			defer func() {
				_ = serverIn.Close()
				_ = serverOut.Close()
			}()
			sc := bufio.NewScanner(serverIn)
			sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
			for sc.Scan() {
				var msg struct {
					ID     json.RawMessage `json:"id,omitempty"`
					Method string          `json:"method,omitempty"`
					Params map[string]any  `json:"params,omitempty"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil || msg.Method == "" {
					continue
				}
				switch msg.Method {
				case "initialize":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"protocolVersion": 1,
							"agentInfo":       map[string]any{"name": "fake-acp", "version": "1.0.0"},
						},
					})
				case "session/new":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  map[string]any{"sessionId": "acp-idle-1"},
					})
				case "session/prompt":
					sid, _ := msg.Params["sessionId"].(string)
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update": map[string]any{
								"sessionUpdate": "tool_call",
								"toolCallId":    "bg-idle-1",
								"title":         "bash",
								"kind":          "execute",
								"status":        "in_progress",
							},
						},
					})
					time.Sleep(15 * time.Millisecond)
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  map[string]any{"stopReason": "end_turn"},
					})
				case "session/close":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
				}
			}
		}()

		return StdioPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill: func() error {
				_ = clientOut.Close()
				_ = serverOut.Close()
				return nil
			},
		}, nil
	}

	drv := NewDriver(Options{
		KongExecutable:   "/usr/local/bin/kong",
		TransportFactory: factory,
		IdleTimeout:      60 * time.Millisecond,
	})
	defer drv.Close()

	turnDone := make(chan struct{})
	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-acp-idle",
		ProviderInstanceID: "acp:kimi",
		Cwd:                "/tmp/work",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "turn_completed" {
				select {
				case <-turnDone:
				default:
					close(turnDone)
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	sess := ps.(*Session)
	defer sess.Close()

	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: "run bg"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn_completed")
	}

	if got := sess.RunningBackgroundTaskCount(); got != 1 {
		t.Fatalf("RunningBackgroundTaskCount = %d, want 1", got)
	}

	time.Sleep(300 * time.Millisecond)
	if !sess.Alive() {
		t.Fatal("idle timeout closed a session with an outliving background tool")
	}

	mu.Lock()
	send := sendFn
	mu.Unlock()
	send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": "acp-idle-1",
			"update": map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    "bg-idle-1",
				"kind":          "execute",
				"status":        "completed",
			},
		},
	})

	deadline := time.Now().Add(2 * time.Second)
	for sess.RunningBackgroundTaskCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := sess.RunningBackgroundTaskCount(); got != 0 {
		t.Fatalf("RunningBackgroundTaskCount = %d after tool completion, want 0", got)
	}

	deadline = time.Now().Add(2 * time.Second)
	for sess.Alive() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if sess.Alive() {
		t.Fatal("expected idle session to close after the outliving tool completed")
	}
}

func TestACPRunningBackgroundTaskCountDeduplicatesSubagentIDs(t *testing.T) {
	s := &Session{
		bg: acpBackgroundState{
			outlivingBgTools: map[string]inFlightACPTool{
				"agent-1": {ItemKind: "subagent"},
				"agent-2": {ItemKind: "subagent"},
			},
			carryoverSubagents: map[string]struct{}{
				"agent-1": {},
			},
		},
	}
	if got := s.RunningBackgroundTaskCount(); got != 2 {
		t.Fatalf("RunningBackgroundTaskCount = %d, want 2 (duplicate agent-1 counted once)", got)
	}
}

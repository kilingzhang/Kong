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

func TestACPOutlivingBackgroundToolsUpdateAndClearOnSettledInterrupt(t *testing.T) {
	var (
		mu       sync.Mutex
		events   []agentproto.SessionEvent
		cancelCh = make(chan struct{})
		sendFn   func(any)
		canceled bool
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
						"result":  map[string]any{"sessionId": "acp-bg-1"},
					})
				case "session/prompt":
					sid, _ := msg.Params["sessionId"].(string)
					// Start two background tools; neither finishes before session/prompt completes!
					for _, cid := range []string{"bg-call-1", "bg-call-2"} {
						send(map[string]any{
							"jsonrpc": "2.0",
							"method":  "session/update",
							"params": map[string]any{
								"sessionId": sid,
								"update": map[string]any{
									"sessionUpdate": "tool_call",
									"toolCallId":    cid,
									"title":         "bash",
									"kind":          "execute",
									"status":        "in_progress",
								},
							},
						})
					}
					time.Sleep(15 * time.Millisecond)
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  map[string]any{"stopReason": "end_turn"},
					})
				case "session/cancel":
					mu.Lock()
					if !canceled {
						canceled = true
						close(cancelCh)
					}
					mu.Unlock()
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
	})
	defer drv.Close()

	turnDone := make(chan struct{})
	ps, err := drv.OpenSession(t.Context(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-acp-bg",
		ProviderInstanceID: "acp:kimi",
		Cwd:                "/tmp/work",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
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
	defer ps.Close()

	sess := ps.(*Session)
	if _, err := sess.StartTurn(t.Context(), agentsvc.ProviderTurnRequest{Prompt: "run bg"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn_completed")
	}

	if got := sess.RunningBackgroundTaskCount(); got != 2 {
		t.Fatalf("expected 2 outliving background tools preserved after clean turn completion, got %d", got)
	}

	// Complete bg-call-1 after turn ended (turnID == "") -> should emit item_completed and leave 1.
	mu.Lock()
	send := sendFn
	mu.Unlock()
	send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": "acp-bg-1",
			"update": map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    "bg-call-1",
				"kind":          "execute",
				"status":        "completed",
			},
		},
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if sess.RunningBackgroundTaskCount() == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := sess.RunningBackgroundTaskCount(); got != 1 {
		t.Fatalf("expected bg-call-1 completion to leave 1 outliving bg tool, got %d", got)
	}

	// InterruptTurn on settled session should send session/cancel and interrupt bg-call-2.
	if err := sess.InterruptTurn(t.Context(), ""); err != nil {
		t.Fatalf("InterruptTurn: %v", err)
	}
	select {
	case <-cancelCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected session/cancel for settled background work")
	}
	if got := sess.RunningBackgroundTaskCount(); got != 0 {
		t.Fatalf("expected InterruptTurn on settled session to clear remaining bg work, got %d", got)
	}

	mu.Lock()
	defer mu.Unlock()
	var completed1, interrupted2 bool
	for _, ev := range events {
		if ev.Type == "item_completed" && ev.ItemID == "bg-call-1" && ev.Status == "completed" {
			completed1 = true
		}
		if ev.Type == "item_completed" && ev.ItemID == "bg-call-2" && ev.Status == "interrupted" {
			interrupted2 = true
		}
	}
	if !completed1 || !interrupted2 {
		t.Fatalf("expected bg-call-1 completed and bg-call-2 interrupted events, got completed1=%v interrupted2=%v", completed1, interrupted2)
	}
}

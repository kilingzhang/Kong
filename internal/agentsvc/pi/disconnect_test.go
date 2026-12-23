//go:build !ios && !android

package pi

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

func TestPiDisconnectTerminalizesOutlivingTools(t *testing.T) {
	var (
		mu         sync.Mutex
		disconnect func()
		events     []agentproto.SessionEvent
	)
	turnDone := make(chan struct{})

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
		var once sync.Once
		mu.Lock()
		disconnect = func() {
			once.Do(func() { _ = serverOut.Close() })
		}
		mu.Unlock()

		go func() {
			defer func() {
				_ = serverIn.Close()
				_ = clientOut.Close()
			}()
			sc := bufio.NewScanner(serverIn)
			sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
			for sc.Scan() {
				var cmd map[string]any
				if json.Unmarshal(sc.Bytes(), &cmd) != nil {
					continue
				}
				id, _ := cmd["id"].(string)
				typ, _ := cmd["type"].(string)
				switch typ {
				case "get_entries":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": false, "error": "Unknown command: get_entries"})
				case "get_available_models":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{"models": []map[string]any{}},
					})
				case "get_state":
					send(map[string]any{
						"id": id, "type": "response", "command": typ, "success": true,
						"data": map[string]any{
							"sessionFile":   "/tmp/pi-disconnect.jsonl",
							"thinkingLevel": "medium",
							"model":         map[string]any{"provider": "anthropic", "id": "claude-sonnet-4-5"},
						},
					})
				case "prompt":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": true})
					send(map[string]any{
						"type":       "tool_execution_start",
						"toolCallId": "bg-tool-disconnect",
						"toolName":   "bash",
						"args":       map[string]any{"command": "sleep 30"},
					})
					send(map[string]any{"type": "agent_end"})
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
		ResolveExecutablePath: func(context.Context) string { return "/opt/custom/pi" },
		TransportFactory:      factory,
		IdleTimeout:           time.Hour,
	})
	defer drv.Close()

	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-pi-disconnect",
		ProviderInstanceID: "pi:default",
		Cwd:                "/tmp/repo",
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

	mu.Lock()
	stop := disconnect
	mu.Unlock()
	if stop == nil {
		t.Fatal("disconnect hook was not installed")
	}
	stop()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sess.mu.Lock()
		outliving := len(sess.outlivingTools)
		alive := sess.alive
		sess.mu.Unlock()
		if !alive && outliving == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := sess.RunningBackgroundTaskCount(); got != 0 {
		t.Fatalf("RunningBackgroundTaskCount = %d after disconnect, want 0", got)
	}

	var terminal *agentproto.SessionEvent
	mu.Lock()
	for i := range events {
		ev := events[i]
		if ev.Type == "item_completed" && ev.ItemID == "bg-tool-disconnect" {
			terminal = &ev
		}
	}
	mu.Unlock()
	if terminal == nil {
		t.Fatal("missing item_completed event for outliving tool after disconnect")
	}
	if terminal.Item == nil || terminal.Item.Status != "failed" {
		t.Fatalf("terminal item = %+v, want failed", terminal.Item)
	}
}

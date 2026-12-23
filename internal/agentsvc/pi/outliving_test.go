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

func TestPiOutlivingToolBlocksIdleCloseAndClearsOnEnd(t *testing.T) {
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
							"sessionFile":   "/tmp/pi-outliving.jsonl",
							"thinkingLevel": "medium",
							"model":         map[string]any{"provider": "anthropic", "id": "claude-sonnet-4-5"},
						},
					})
				case "prompt":
					send(map[string]any{"id": id, "type": "response", "command": typ, "success": true})
					send(map[string]any{
						"type":       "tool_execution_start",
						"toolCallId": "bg-tool-1",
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
		IdleTimeout:           60 * time.Millisecond,
	})
	defer drv.Close()

	turnDone := make(chan struct{})
	ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "sess-pi-outliving",
		ProviderInstanceID: "pi:default",
		Cwd:                "/tmp/repo",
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
		t.Fatal("idle timeout closed a session with an outliving tool")
	}

	mu.Lock()
	send := sendFn
	mu.Unlock()
	send(map[string]any{
		"type":       "tool_execution_end",
		"toolCallId": "bg-tool-1",
		"toolName":   "bash",
		"result":     map[string]any{"content": []map[string]any{{"type": "text", "text": "done"}}},
		"isError":    false,
	})

	deadline := time.Now().Add(2 * time.Second)
	for sess.RunningBackgroundTaskCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := sess.RunningBackgroundTaskCount(); got != 0 {
		t.Fatalf("RunningBackgroundTaskCount = %d after tool end, want 0", got)
	}

	deadline = time.Now().Add(2 * time.Second)
	for sess.Alive() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if sess.Alive() {
		t.Fatal("expected idle session to close after the outliving tool ended")
	}
}

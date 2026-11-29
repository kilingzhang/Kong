//go:build !ios && !android

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kilingzhang/acp-sdk-go/replay"
)

func TestRecordACPReplayOfflineAndRedaction(t *testing.T) {
	if os.Getenv("KONG_FAKE_ACP_CHILD") == "1" {
		runFakeACPChild()
		return
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	binDir := t.TempDir()
	fakeACP := filepath.Join(binDir, "fake-acp")
	wrapper := fmt.Sprintf("#!/bin/sh\nKONG_FAKE_ACP_CHILD=1 exec %q -test.run=^TestRecordACPReplayOfflineAndRedaction$\n", exe)
	if err := os.WriteFile(fakeACP, []byte(wrapper), 0o755); err != nil {
		t.Fatalf("write fake-acp wrapper: %v", err)
	}

	t.Setenv("KONG_SERVER_SOCK", "/tmp/leaked-acp.sock")
	t.Setenv("KONG_SERVER", "127.0.0.1:9998")
	t.Setenv("KONG_STATE_DIR", "/tmp/leaked-acp-state")

	workspace := filepath.Join(t.TempDir(), "secret-acp-project")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	outPath := filepath.Join(t.TempDir(), "out", "acp_transcript.ndjson")

	err = runMain([]string{
		"-backend", "kimi",
		"-acp-bin", fakeACP,
		"-scenario", "offline_approval_check",
		"-cwd", workspace,
		"-runtime-mode", "approval-required",
		"-prompt", "Verify tool and form",
		"-out", outPath,
		"-timeout", "10s",
	}, io.Discard)
	if err != nil {
		t.Fatalf("runMain: %v", err)
	}

	rawBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read output transcript: %v", err)
	}
	rawText := string(rawBytes)
	if strings.Contains(rawText, workspace) {
		t.Fatalf("expected workspace %q to be redacted, got:\n%s", workspace, rawText)
	}
	if !strings.Contains(rawText, "/tmp/acp-replay-offline_approval_check") {
		t.Fatalf("expected canonical redacted marker in transcript, got:\n%s", rawText)
	}

	tr, err := replay.LoadTranscript(outPath)
	if err != nil {
		t.Fatalf("LoadTranscript: %v", err)
	}
	if tr.Start.Backend != "kimi" || tr.Start.Provider != "acp" {
		t.Fatalf("unexpected start metadata: %+v", tr.Start)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sum, err := replay.ReplayTranscript(ctx, tr)
	if err != nil {
		t.Fatalf("ReplayTranscript: %v", err)
	}
	if sum.PermissionsHandled != 1 || sum.ElicitationsHandled != 1 || sum.ToolCallCount < 2 || len(sum.CompletedPrompts) != 1 {
		t.Fatalf("unexpected replay summary: %+v", sum)
	}
}

func runFakeACPChild() {
	for _, key := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		if v := os.Getenv(key); v != "" {
			fmt.Fprintf(os.Stderr, "unexpected inherited env %s=%q\n", key, v)
			os.Exit(2)
		}
	}

	cwd, _ := os.Getwd()
	scanner := bufio.NewScanner(os.Stdin)
	writeJSON := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(os.Stdout, "%s\n", b)
	}

	var promptID json.RawMessage
	awaitingReplies := 0

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
			Result map[string]any  `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		if req.Method == "" && len(req.ID) > 0 && awaitingReplies > 0 {
			awaitingReplies--
			if awaitingReplies == 1 {
				writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      9002,
					"method":  "elicitation/create",
					"params": map[string]any{
						"sessionId":     "acp-rec-1",
						"elicitationId": "el-rec-1",
						"message":       "Select target",
						"requestedSchema": map[string]any{
							"properties": map[string]any{
								"target": map[string]any{"title": "Target", "enum": []string{"staging", "prod"}},
							},
						},
					},
				})
				continue
			}
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "acp-rec-1",
					"update": map[string]any{
						"sessionUpdate": "tool_call_update",
						"toolCallId":    "tc-rec-1",
						"status":        "completed",
						"rawOutput":     map[string]any{"exitCode": 0, "stdout": "done"},
					},
				},
			})
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "acp-rec-1",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "Finished."},
					},
				},
			})
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      promptID,
				"result":  map[string]any{"stopReason": "end_turn"},
			})
			continue
		}

		switch req.Method {
		case "initialize":
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion":   1,
					"agentInfo":         map[string]any{"name": "fake-acp", "version": "1.0.0"},
					"agentCapabilities": map[string]any{"loadSession": true},
				},
			})
		case "session/new":
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"sessionId": "acp-rec-1"},
			})
		case "session/prompt":
			promptID = append(json.RawMessage(nil), req.ID...)
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "acp-rec-1",
					"update": map[string]any{
						"sessionUpdate": "tool_call",
						"toolCallId":    "tc-rec-1",
						"title":         "Run command",
						"kind":          "execute",
						"status":        "in_progress",
						"rawInput":      map[string]any{"command": "ls", "cwd": cwd},
					},
				},
			})
			awaitingReplies = 2
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      9001,
				"method":  "session/request_permission",
				"params": map[string]any{
					"sessionId": "acp-rec-1",
					"toolCall": map[string]any{
						"toolCallId": "tc-rec-1",
						"title":      "Bash",
						"kind":       "execute",
						"rawInput":   map[string]any{"command": "ls", "cwd": cwd},
					},
					"options": []map[string]any{
						{"optionId": "opt-allow", "name": "Allow once", "kind": "allow_once"},
					},
				},
			})
		case "session/close":
			writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{},
			})
			os.Exit(0)
		}
	}
	os.Exit(0)
}

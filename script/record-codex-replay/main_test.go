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

	"github.com/dominicnunez/codex-sdk-go/appserver/replay"
)

func TestRecordCodexReplayOfflineAndRedaction(t *testing.T) {
	if os.Getenv("KONG_FAKE_CODEX_CHILD") == "1" {
		runFakeCodexChild(t)
		return
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	binDir := t.TempDir()
	fakeCodex := filepath.Join(binDir, "fake-codex")
	wrapperScript := fmt.Sprintf("#!/bin/sh\nKONG_FAKE_CODEX_CHILD=1 exec %q -test.run=^TestRecordCodexReplayOfflineAndRedaction$\n", exe)
	if err := os.WriteFile(fakeCodex, []byte(wrapperScript), 0o755); err != nil {
		t.Fatalf("write fake codex wrapper: %v", err)
	}

	t.Setenv("KONG_SERVER_SOCK", "/tmp/leaked.sock")
	t.Setenv("KONG_SERVER", "127.0.0.1:9999")
	t.Setenv("KONG_STATE_DIR", "/tmp/leaked-state")

	workspace := filepath.Join(t.TempDir(), "secret-project-workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	outPath := filepath.Join(t.TempDir(), "out", "codex_transcript.ndjson")

	err = runMain([]string{
		"-codex-bin", fakeCodex,
		"-scenario", "offline_approval_check",
		"-cwd", workspace,
		"-runtime-mode", "approval-required",
		"-prompt", "Run echo hi",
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
		t.Fatalf("expected workspace path %q to be redacted, got:\n%s", workspace, rawText)
	}
	if !strings.Contains(rawText, "/tmp/codex-replay-offline_approval_check") {
		t.Fatalf("expected canonical redacted workspace marker in transcript, got:\n%s", rawText)
	}

	tr, err := replay.LoadTranscript(outPath)
	if err != nil {
		t.Fatalf("LoadTranscript: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sum, err := replay.ReplayTranscript(ctx, tr)
	if err != nil {
		t.Fatalf("ReplayTranscript: %v", err)
	}
	if sum.ApprovalsHandled != 1 {
		t.Fatalf("expected 1 approval handled during replay, got %d", sum.ApprovalsHandled)
	}
	if len(sum.CompletedTurns) != 1 {
		t.Fatalf("expected 1 completed turn during replay, got %d", len(sum.CompletedTurns))
	}
}

func runFakeCodexChild(t *testing.T) {
	t.Helper()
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

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			writeJSON(map[string]any{
				"id": req.ID,
				"result": map[string]any{
					"codexHome":      filepath.Join(cwd, ".codex"),
					"platformFamily": "unix",
					"platformOs":     "macos",
					"userAgent":      "codex-fake/0.156.1",
				},
			})
		case "initialized":
		case "thread/start":
			writeJSON(map[string]any{
				"id": req.ID,
				"result": map[string]any{
					"approvalPolicy":    "on-request",
					"approvalsReviewer": "user",
					"cwd":               cwd,
					"model":             "gpt-5.4",
					"modelProvider":     "openai",
					"sandbox":           map[string]any{"type": "workspaceWrite"},
					"thread": map[string]any{
						"id": "thr-rec-1", "projectId": nil, "sessionId": "thr-rec-1",
						"cliVersion": "0.156.1", "createdAt": 1700000000, "updatedAt": 1700000000,
						"cwd": cwd, "modelProvider": "openai", "preview": "",
						"source": "vscode", "status": map[string]any{"type": "idle"}, "turns": []any{}, "ephemeral": false,
					},
				},
			})
		case "turn/start":
			writeJSON(map[string]any{
				"id": req.ID,
				"result": map[string]any{
					"turn": map[string]any{"id": "turn-rec-1", "status": "inProgress", "items": []any{}},
				},
			})
			writeJSON(map[string]any{
				"method": "turn/started",
				"params": map[string]any{
					"threadId": "thr-rec-1",
					"turn":     map[string]any{"id": "turn-rec-1", "status": "inProgress", "items": []any{}},
				},
			})
			writeJSON(map[string]any{
				"id":     9001,
				"method": "item/commandExecution/requestApproval",
				"params": map[string]any{
					"threadId":    "thr-rec-1",
					"turnId":      "turn-rec-1",
					"itemId":      "cmd-1",
					"command":     "echo hi",
					"cwd":         cwd,
					"startedAtMs": 1700000001000,
				},
			})
		default:
			if req.Method == "" && len(req.ID) > 0 {
				writeJSON(map[string]any{
					"method": "item/started",
					"params": map[string]any{
						"threadId":    "thr-rec-1",
						"turnId":      "turn-rec-1",
						"startedAtMs": 1700000001500,
						"item": map[string]any{
							"id": "msg-1", "type": "agentMessage", "text": "",
						},
					},
				})
				writeJSON(map[string]any{
					"method": "item/agentMessage/delta",
					"params": map[string]any{
						"threadId": "thr-rec-1", "turnId": "turn-rec-1", "itemId": "msg-1", "delta": "ok",
					},
				})
				writeJSON(map[string]any{
					"method": "item/completed",
					"params": map[string]any{
						"threadId":      "thr-rec-1",
						"turnId":        "turn-rec-1",
						"completedAtMs": 1700000002000,
						"item": map[string]any{
							"id": "msg-1", "type": "agentMessage", "text": "ok",
						},
					},
				})
				writeJSON(map[string]any{
					"method": "turn/completed",
					"params": map[string]any{
						"threadId": "thr-rec-1",
						"turn": map[string]any{
							"id": "turn-rec-1", "status": "completed", "items": []any{},
						},
					},
				})
			}
		}
	}
	os.Exit(0)
}

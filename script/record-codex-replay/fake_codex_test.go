//go:build !ios && !android

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeCodexTestName is the test the fake app-server runs inside. The wrapper
// script starts this test binary with that one test and fakeCodexChildEnv set,
// so the fake never runs during a normal test pass.
const (
	fakeCodexTestName = "TestRecordCodexReplayOffline"
	fakeCodexChildEnv = "KONG_FAKE_CODEX_CHILD"
	fakeCodexLeakEnv  = "KONG_FAKE_EMIT_TEXT"
	fakeCodexHomeEnv  = "KONG_FAKE_EXPECT_CODEX_HOME"
)

const fakeThreadID = "thr-rec-1"

// fakeCodexBinary writes a wrapper that runs the fake app-server from this
// test binary, and returns its path.
func fakeCodexBinary(t testing.TB) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	fakeCodex := filepath.Join(t.TempDir(), "fake-codex")
	script := fmt.Sprintf("#!/bin/sh\n%s=1 exec %q -test.run=^%s$\n", fakeCodexChildEnv, exe, fakeCodexTestName)
	if err := os.WriteFile(fakeCodex, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake codex wrapper: %v", err)
	}
	return fakeCodex
}

// fakeRecorderArgs names the fake app-server and passes the variables that say
// what it must expect and what to emit. The recorded app-server inherits only
// what the recorder allows, so the settings of the fake go through -keep-env
// like those of any other app-server.
func fakeRecorderArgs(t testing.TB) []string {
	t.Helper()
	return []string{
		"-codex-bin", fakeCodexBinary(t),
		"-keep-env", fakeCodexHomeEnv,
		"-keep-env", fakeCodexLeakEnv,
	}
}

// isolatedCodexHome creates the isolated home the recorder requires and makes
// the fake app-server fail when the child process receives any other one.
func isolatedCodexHome(t testing.TB) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "codex-home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatalf("mkdir isolated codex home: %v", err)
	}
	t.Setenv(fakeCodexHomeEnv, home)
	return home
}

// runFakeCodexChild is a scripted codex app-server. It answers the requests
// both recording modes send, asks for approval when a turn is on-request, and
// exits when the client closes stdin.
func runFakeCodexChild() {
	fail := func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, "fake codex: "+format+"\n", args...)
		os.Exit(2)
	}
	for _, key := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR", forbiddenValuesEnv} {
		if os.Getenv(key) != "" {
			fail("unexpected inherited env %s", key)
		}
	}
	if home := os.Getenv(fakeCodexHomeEnv); home == "" || os.Getenv("CODEX_HOME") != home {
		fail("CODEX_HOME must be the isolated home the recorder was given")
	}
	cwd, _ := os.Getwd()
	scanner := bufio.NewScanner(os.Stdin)
	writeJSON := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(os.Stdout, "%s\n", b)
	}
	thread := func() map[string]any {
		return map[string]any{
			"id": fakeThreadID, "projectId": nil, "sessionId": fakeThreadID,
			"cliVersion": "0.174.0", "createdAt": 1700000000, "updatedAt": 1700000000,
			"cwd": cwd, "modelProvider": "openai", "preview": "",
			"source": "vscode", "status": map[string]any{"type": "idle"}, "turns": []any{}, "ephemeral": false,
		}
	}
	turn := func(status string) map[string]any {
		return map[string]any{"id": "turn-rec-1", "status": status, "items": []any{}}
	}
	finishTurn := func() {
		text := "ok" + os.Getenv(fakeCodexLeakEnv)
		writeJSON(map[string]any{"method": "item/started", "params": map[string]any{
			"threadId": fakeThreadID, "turnId": "turn-rec-1", "startedAtMs": 1700000001500,
			"item": map[string]any{"id": "msg-1", "type": "agentMessage", "text": ""},
		}})
		writeJSON(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{
			"threadId": fakeThreadID, "turnId": "turn-rec-1", "itemId": "msg-1", "delta": text,
		}})
		writeJSON(map[string]any{"method": "item/completed", "params": map[string]any{
			"threadId": fakeThreadID, "turnId": "turn-rec-1", "completedAtMs": 1700000002000,
			"item": map[string]any{"id": "msg-1", "type": "agentMessage", "text": text},
		}})
		writeJSON(map[string]any{"method": "turn/completed", "params": map[string]any{
			"threadId": fakeThreadID, "turn": turn("completed"),
		}})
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
			fail("cannot decode request %q", line)
		}
		switch req.Method {
		case "initialize":
			writeJSON(map[string]any{
				"id": req.ID,
				"result": map[string]any{
					"codexHome":      os.Getenv("CODEX_HOME"),
					"platformFamily": "unix",
					"platformOs":     "macos",
					"userAgent":      "codex-fake/0.174.0 (test)",
				},
			})
		case "initialized":
		case "config/read":
			writeJSON(map[string]any{"id": req.ID, "result": map[string]any{
				"config": map[string]any{}, "origins": map[string]any{},
			}})
		case "thread/start":
			writeJSON(map[string]any{"id": req.ID, "result": map[string]any{
				"approvalPolicy": "never", "approvalsReviewer": "user", "cwd": cwd,
				"model": "fake-model", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "dangerFullAccess"}, "thread": thread(),
			}})
			writeJSON(map[string]any{"method": "thread/started", "params": map[string]any{"thread": thread()}})
		case "thread/name/set":
			var params struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &params)
			writeJSON(map[string]any{"id": req.ID, "result": map[string]any{}})
			writeJSON(map[string]any{"method": "thread/name/updated", "params": map[string]any{
				"threadId": fakeThreadID, "threadName": params.Name,
			}})
		case "turn/start":
			var params struct {
				ApprovalPolicy string `json:"approvalPolicy"`
			}
			_ = json.Unmarshal(req.Params, &params)
			writeJSON(map[string]any{"id": req.ID, "result": map[string]any{"turn": turn("inProgress")}})
			writeJSON(map[string]any{"method": "turn/started", "params": map[string]any{
				"threadId": fakeThreadID, "turn": turn("inProgress"),
			}})
			if params.ApprovalPolicy == "on-request" {
				writeJSON(map[string]any{
					"id":     9001,
					"method": "item/commandExecution/requestApproval",
					"params": map[string]any{
						"threadId": fakeThreadID, "turnId": "turn-rec-1", "itemId": "cmd-1",
						"command": "echo hi", "cwd": cwd, "startedAtMs": 1700000001000,
					},
				})
				continue
			}
			finishTurn()
		default:
			// The client's answer to the approval request above.
			if req.Method == "" && len(req.ID) > 0 {
				finishTurn()
			}
		}
	}
	os.Exit(0)
}

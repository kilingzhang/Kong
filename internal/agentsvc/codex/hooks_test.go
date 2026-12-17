package codex

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestCodexHooksListTrustToggleAndNotifications(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pluginHooksPath := filepath.Join(tmp, "plugins", "workstation", "hooks", "hooks.json")
	userHooksPath := filepath.Join(tmp, "codex_home", "hooks.json")

	var mu sync.Mutex
	pluginTrust := "modified"
	userTrust := "untrusted"
	userEnabled := true
	var capturedWrites []protocol.ConfigBatchWriteParams
	var capturedHooksList []protocol.HooksListParams

	tr := &mockTransport{}
	m2BaseTransportHandlers(repoDir, tr, func(_ context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "hooks/list":
			var lp protocol.HooksListParams
			if len(req.Params) > 0 {
				if err := json.Unmarshal(req.Params, &lp); err != nil {
					return protocol.Response{}, true, err
				}
			}
			if lp.ThreadID != nil && strings.TrimSpace(*lp.ThreadID) != "" && len(lp.Cwds) > 0 {
				return protocol.Response{
					ID:    req.ID,
					Error: &protocol.Error{Code: -32600, Message: "specify either threadId or cwds"},
				}, true, nil
			}
			mu.Lock()
			capturedHooksList = append(capturedHooksList, lp)
			pt := pluginTrust
			ut := userTrust
			ue := userEnabled
			mu.Unlock()
			pluginID := "workstation@codingspace"
			matcher := "Bash"
			cmdPlugin := "bash plugin.sh"
			cmdUser := "bash user.sh"
			cmdManaged := "bash managed.sh"
			respBytes, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"cwd":      repoDir,
						"warnings": []string{"notice-1"},
						"errors":   []any{},
						"hooks": []any{
							map[string]any{
								"key":          "workstation@codingspace:hooks/hooks.json:pre_tool_use:0:0",
								"eventName":    "preToolUse",
								"handlerType":  "command",
								"command":      cmdPlugin,
								"async":        false,
								"matcher":      matcher,
								"timeoutSec":   30,
								"sourcePath":   pluginHooksPath,
								"source":       "plugin",
								"pluginId":     pluginID,
								"displayOrder": 0,
								"enabled":      true,
								"isManaged":    false,
								"currentHash":  "sha256:hookhash1/sha256:contenthash1",
								"trustStatus":  pt,
							},
							map[string]any{
								"key":          userHooksPath + ":session_start:0:0",
								"eventName":    "sessionStart",
								"handlerType":  "command",
								"command":      cmdUser,
								"async":        false,
								"timeoutSec":   30,
								"sourcePath":   userHooksPath,
								"source":       "user",
								"displayOrder": 1,
								"enabled":      ue,
								"isManaged":    false,
								"currentHash":  "sha256:userhash1",
								"trustStatus":  ut,
							},
							map[string]any{
								"key":          "managed:session_start:0:0",
								"eventName":    "sessionStart",
								"handlerType":  "command",
								"command":      cmdManaged,
								"async":        false,
								"timeoutSec":   30,
								"sourcePath":   filepath.Join(tmp, "managed.json"),
								"source":       "mdm",
								"displayOrder": 2,
								"enabled":      true,
								"isManaged":    true,
								"currentHash":  "sha256:managed",
								"trustStatus":  "managed",
							},
						},
					},
				},
			})
			return protocol.Response{ID: req.ID, Result: respBytes}, true, nil

		case "config/batchWrite":
			var p protocol.ConfigBatchWriteParams
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return protocol.Response{}, true, err
			}
			mu.Lock()
			capturedWrites = append(capturedWrites, p)
			for _, edit := range p.Edits {
				switch edit.KeyPath {
				case `hooks.state."workstation@codingspace:hooks/hooks.json:pre_tool_use:0:0".trusted_content_hash`:
					pluginTrust = "trusted"
				case `hooks.state."` + userHooksPath + `:session_start:0:0".trusted_hash`:
					userTrust = "trusted"
				case `hooks.state."` + userHooksPath + `:session_start:0:0".enabled`:
					var b bool
					if err := json.Unmarshal(edit.Value, &b); err == nil {
						userEnabled = b
					}
				}
			}
			mu.Unlock()
			respBytes, _ := json.Marshal(map[string]any{
				"filePath": filepath.Join(tmp, "codex_home", "config.toml"),
				"status":   "ok",
				"version":  "sha256:v2",
			})
			return protocol.Response{ID: req.ID, Result: respBytes}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	evCh := make(chan agentproto.SessionEvent, 32)
	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			evCh <- ev
		},
	}, tr, "/opt/homebrew/bin/codex")
	_ = drv

	proj, _, err := svc.AddProject("HooksProj", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Hooks Session", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "go", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}

	listed, err := svc.ProviderHooksList(context.Background(), "", sess.ID, nil, "")
	if err != nil {
		t.Fatalf("ProviderHooksList: %v", err)
	}
	if listed.Driver != agentproto.EngineCodex || len(listed.Data) != 1 || len(listed.Data[0].Hooks) != 3 {
		t.Fatalf("unexpected listed hooks: %+v", listed)
	}
	if listed.Data[0].Hooks[0].TrustStatus != agentproto.HookTrustModified || listed.Data[0].Hooks[0].PluginID != "workstation@codingspace" {
		t.Fatalf("unexpected plugin hook metadata: %+v", listed.Data[0].Hooks[0])
	}
	mu.Lock()
	if len(capturedHooksList) != 1 || capturedHooksList[0].ThreadID == nil || *capturedHooksList[0].ThreadID != "thr-m2" || len(capturedHooksList[0].Cwds) != 0 {
		mu.Unlock()
		t.Fatalf("expected loaded thread hooks/list to send threadId only, got %+v", capturedHooksList)
	}
	mu.Unlock()

	// Reject stale hash pin cleanly.
	if _, err := svc.ProviderHooksTrust(context.Background(), "", sess.ID, nil, "", []agentproto.HookTrustTarget{
		{Key: "workstation@codingspace:hooks/hooks.json:pre_tool_use:0:0", CurrentHash: "sha256:old"},
	}, false); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("expected hash conflict error, got %v", err)
	}

	// Trust all pending non-managed hooks.
	trusted, err := svc.ProviderHooksTrust(context.Background(), "", sess.ID, nil, "", nil, true)
	if err != nil {
		t.Fatalf("ProviderHooksTrust(all): %v", err)
	}
	if trusted.Data[0].Hooks[0].TrustStatus != agentproto.HookTrustTrusted || trusted.Data[0].Hooks[1].TrustStatus != agentproto.HookTrustTrusted {
		t.Fatalf("expected untrusted/modified hooks to become trusted, got %+v", trusted.Data[0].Hooks)
	}

	mu.Lock()
	if len(capturedWrites) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 batchWrite for trust all, got %d", len(capturedWrites))
	}
	bw := capturedWrites[0]
	mu.Unlock()
	if bw.ReloadUserConfig == nil || !*bw.ReloadUserConfig {
		t.Fatalf("expected reloadUserConfig=true, got %+v", bw.ReloadUserConfig)
	}
	if len(bw.Edits) != 3 {
		t.Fatalf("expected 3 edits (plugin 2 + user 1, managed skipped), got %+v", bw.Edits)
	}

	// Toggle user hook enabled=false.
	toggled, err := svc.ProviderHooksSetEnabled(context.Background(), "", sess.ID, nil, "", userHooksPath+":session_start:0:0", false)
	if err != nil {
		t.Fatalf("ProviderHooksSetEnabled: %v", err)
	}
	if toggled.Data[0].Hooks[1].Enabled {
		t.Fatalf("expected user hook enabled=false after toggle, got %+v", toggled.Data[0].Hooks[1])
	}

	// Verify hook/started & hook/completed map to Kind: "hook" (never "hook_prompt").
	tr.emitNotify(context.Background(), "hook/started", map[string]any{
		"threadId": "thr-m2",
		"turnId":   "turn-hook-1",
		"run": map[string]any{
			"id":            "run-1",
			"eventName":     "preToolUse",
			"executionMode": "sync",
			"handlerType":   "command",
			"scope":         "turn",
			"sourcePath":    pluginHooksPath,
			"source":        "plugin",
			"startedAt":     1700000001,
			"status":        "running",
			"statusMessage": "Running check",
			"displayOrder":  0,
			"entries":       []any{},
		},
	})
	startedEv := batch1SessionEventWait(t, evCh, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "item_started" && ev.ItemID == "hook-run-1"
	})
	if startedEv.Item == nil || startedEv.Item.Kind != "hook" || startedEv.Item.Source != "plugin" || startedEv.Item.ToolName != "preToolUse" || startedEv.Item.Query != pluginHooksPath {
		t.Fatalf("unexpected started hook item: %+v", startedEv.Item)
	}

	tr.emitNotify(context.Background(), "hook/completed", map[string]any{
		"threadId": "thr-m2",
		"turnId":   "turn-hook-1",
		"run": map[string]any{
			"id":            "run-1",
			"eventName":     "preToolUse",
			"executionMode": "sync",
			"handlerType":   "command",
			"scope":         "turn",
			"sourcePath":    pluginHooksPath,
			"source":        "plugin",
			"startedAt":     1700000001,
			"completedAt":   1700000002,
			"durationMs":    12,
			"status":        "blocked",
			"displayOrder":  0,
			"entries": []any{
				map[string]any{"kind": "error", "text": "plugin contents changed; hook approval required"},
			},
		},
	})
	completedEv := batch1SessionEventWait(t, evCh, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "item_completed" && ev.ItemID == "hook-run-1"
	})
	if completedEv.Item == nil || completedEv.Item.Kind != "hook" || completedEv.Item.Status != "failed" || !strings.Contains(completedEv.Item.Output, "hook approval required") {
		t.Fatalf("unexpected completed hook item: %+v", completedEv.Item)
	}

	tr.emitNotify(context.Background(), "hook/completed", map[string]any{
		"threadId": "thr-m2",
		"turnId":   "turn-hook-1",
		"run": map[string]any{
			"id":            "run-2",
			"eventName":     "sessionStart",
			"executionMode": "sync",
			"handlerType":   "command",
			"scope":         "thread",
			"sourcePath":    userHooksPath,
			"source":        "user",
			"startedAt":     1700000003,
			"completedAt":   1700000004,
			"durationMs":    5,
			"status":        "stopped",
			"displayOrder":  1,
			"entries":       []any{},
		},
	})
	stoppedEv := batch1SessionEventWait(t, evCh, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "item_completed" && ev.ItemID == "hook-run-2"
	})
	if stoppedEv.Item == nil || stoppedEv.Item.Kind != "hook" || stoppedEv.Item.Status != "interrupted" {
		t.Fatalf("unexpected stopped hook item: %+v", stoppedEv.Item)
	}
}

func TestRealGameHooksListResponseUnmarshalAndConvert(t *testing.T) {
	// Representative payload matching codex 0.175.0 hooks/list response captured from remote host.
	raw := `{
  "data": [
    {
      "cwd": "/Users/dev/dias",
      "hooks": [
        {
          "key": "/Users/game-netease/.codex/hooks.json:session_start:0:0",
          "eventName": "sessionStart",
          "handlerType": "command",
          "command": "/bin/sh -c 'rex __internal session-start --agent codex 2>/dev/null || true'",
          "async": false,
          "matcher": null,
          "timeoutSec": 5,
          "statusMessage": null,
          "additionalContextLimit": null,
          "sourcePath": "/Users/game-netease/.codex/hooks.json",
          "source": "user",
          "pluginId": null,
          "environmentId": null,
          "displayOrder": 0,
          "enabled": true,
          "isManaged": false,
          "currentHash": "sha256:7ac16f27c7b29bec5952047d0a2193dc7595d731faca5a12c3c476194bd2d532",
          "trustStatus": "untrusted"
        },
        {
          "key": "workstation@codingspace:hooks/hooks.json:pre_tool_use:0:0",
          "eventName": "preToolUse",
          "handlerType": "command",
          "command": "\"/Users/game-netease/.codex/plugins/cache/codingspace/workstation/1.0.7/bin/cs-agent-report\" hook codex PreToolUse 2>/dev/null || true",
          "async": false,
          "matcher": null,
          "timeoutSec": 5,
          "statusMessage": null,
          "additionalContextLimit": null,
          "sourcePath": "/Users/game-netease/.codex/plugins/cache/codingspace/workstation/1.0.7/hooks/hooks.json",
          "source": "plugin",
          "pluginId": "workstation@codingspace",
          "environmentId": null,
          "displayOrder": 10,
          "enabled": true,
          "isManaged": false,
          "currentHash": "sha256:320cce7cf3f5b58b4610799eb1b477d192e6ae6c6b2a2cdc530a686b09d7624d/sha256:23068b176c5663899c91f66b758dbd5edd9281570754bdb103bf88d3a7fd5d0b",
          "trustStatus": "modified"
        }
      ],
      "warnings": [],
      "errors": []
    }
  ]
}`
	var protoResp protocol.HooksListResponse
	if err := json.Unmarshal([]byte(raw), &protoResp); err != nil {
		t.Fatalf("protocol.HooksListResponse.UnmarshalJSON failed on real payload: %v", err)
	}
	res := convertProtocolHooksList(protoResp)
	if len(res.Data) != 1 || len(res.Data[0].Hooks) != 2 {
		t.Fatalf("unexpected converted list: %+v", res)
	}
	if res.Data[0].Hooks[0].TrustStatus != agentproto.HookTrustUntrusted ||
		res.Data[0].Hooks[1].TrustStatus != agentproto.HookTrustModified ||
		res.Data[0].Hooks[1].PluginID != "workstation@codingspace" {
		t.Fatalf("unexpected hook conversion details: %+v", res.Data[0].Hooks)
	}
}

func TestCodexHooksListParameterModesAndFallback(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var calls []protocol.HooksListParams
	rejectLoadedThread := false

	tr := &mockTransport{}
	m2BaseTransportHandlers(repoDir, tr, func(_ context.Context, req protocol.Request) (protocol.Response, bool, error) {
		if req.Method != "hooks/list" {
			return protocol.Response{}, false, nil
		}
		var lp protocol.HooksListParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &lp); err != nil {
				return protocol.Response{}, true, err
			}
		}
		if lp.ThreadID != nil && strings.TrimSpace(*lp.ThreadID) != "" && len(lp.Cwds) > 0 {
			return protocol.Response{
				ID:    req.ID,
				Error: &protocol.Error{Code: -32600, Message: "specify either threadId or cwds"},
			}, true, nil
		}
		mu.Lock()
		calls = append(calls, lp)
		shouldReject := rejectLoadedThread
		mu.Unlock()
		if lp.ThreadID != nil && strings.TrimSpace(*lp.ThreadID) != "" && shouldReject {
			return protocol.Response{
				ID:    req.ID,
				Error: &protocol.Error{Code: -32600, Message: "thread not found: " + *lp.ThreadID},
			}, true, nil
		}
		cwd := repoDir
		if len(lp.Cwds) > 0 {
			cwd = lp.Cwds[0]
		}
		b, _ := json.Marshal(map[string]any{
			"data": []any{
				map[string]any{
					"cwd":      cwd,
					"hooks":    []any{},
					"warnings": []any{},
					"errors":   []any{},
				},
			},
		})
		return protocol.Response{ID: req.ID, Result: b}, true, nil
	})

	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
	}, tr, "/opt/homebrew/bin/codex")

	// 1. No projects, no cwds, no threadId -> sends empty params without error.
	if _, err := svc.ProviderHooksList(context.Background(), agentproto.EngineCodex, "", nil, ""); err != nil {
		t.Fatalf("empty ProviderHooksList: %v", err)
	}
	mu.Lock()
	if len(calls) != 1 || calls[0].ThreadID != nil || len(calls[0].Cwds) != 0 {
		mu.Unlock()
		t.Fatalf("expected empty HooksListParams, got %+v", calls)
	}
	calls = nil
	mu.Unlock()

	// 2. Historical session whose native Codex thread is NOT loaded in proc -> queries cwds only.
	proj, _, err := svc.AddProject("HooksProj", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Historical", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverCodex, "codex:default", "", "01999999-0000-4000-8000-000000000001", 1)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ProviderHooksList(context.Background(), agentproto.EngineCodex, sess.ID, nil, ""); err != nil {
		t.Fatalf("unloaded thread ProviderHooksList: %v", err)
	}
	mu.Lock()
	if len(calls) != 1 || calls[0].ThreadID != nil || len(calls[0].Cwds) != 1 || calls[0].Cwds[0] != proj.RootPath {
		mu.Unlock()
		t.Fatalf("expected cwds-only query for unloaded thread, got %+v", calls)
	}
	calls = nil
	mu.Unlock()

	// 3. Loaded thread that returns thread-not-found -> unmarks loaded and falls back to cwds.
	drv.markThreadLoaded("01999999-0000-4000-8000-000000000001")
	mu.Lock()
	rejectLoadedThread = true
	mu.Unlock()
	if _, err := svc.ProviderHooksList(context.Background(), agentproto.EngineCodex, sess.ID, nil, ""); err != nil {
		t.Fatalf("fallback ProviderHooksList: %v", err)
	}
	if drv.IsThreadLoaded("01999999-0000-4000-8000-000000000001") {
		t.Fatal("expected thread to be unmarked loaded after thread-not-found error")
	}
	mu.Lock()
	if len(calls) != 2 || calls[0].ThreadID == nil || len(calls[0].Cwds) != 0 || calls[1].ThreadID != nil || len(calls[1].Cwds) != 1 {
		mu.Unlock()
		t.Fatalf("expected threadId attempt then cwds fallback, got %+v", calls)
	}
	calls = nil
	mu.Unlock()

	// 4. Session bound to Claude queried with driver=codex -> must not leak Claude threadId.
	claudeSess, _, err := svc.CreateSessionWithContext(context.Background(), agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Switched",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Store().UpdateSession(claudeSess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", "claude-thr-1", 1)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ProviderHooksList(context.Background(), agentproto.EngineCodex, claudeSess.ID, nil, ""); err != nil {
		t.Fatalf("cross-engine ProviderHooksList: %v", err)
	}
	mu.Lock()
	if len(calls) != 1 || calls[0].ThreadID != nil || len(calls[0].Cwds) != 1 || calls[0].Cwds[0] != proj.RootPath {
		mu.Unlock()
		t.Fatalf("expected cwds-only query without leaking claude threadId, got %+v", calls)
	}
	mu.Unlock()
}

func TestRealCodexBinaryHooksListWithLoadedAndUnloadedThread(t *testing.T) {
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("codex CLI not found in PATH")
	}
	tmp := t.TempDir()
	codexHome := filepath.Join(tmp, "codex-home")
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(codexHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hooksJSON := `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"echo ok"}]}]}}`
	if err := os.WriteFile(filepath.Join(codexHome, "hooks.json"), []byte(hooksJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", codexHome)

	svc, drv := newCodexDriverService(t, agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		Version:  "0.2.2",
	}, nil, "")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Settings-style list with no projects/session.
	res0, err := svc.ProviderHooksList(ctx, agentproto.EngineCodex, "", nil, "")
	if err != nil {
		t.Fatalf("settings ProviderHooksList against real codex: %v", err)
	}
	if len(res0.Data) == 0 {
		t.Fatalf("expected at least one HooksListEntry, got %+v", res0)
	}

	// 2. Session with an unloaded historical Codex thread ID (must query cwds, not fail).
	proj, _, err := svc.AddProject("RealHooksProj", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "RealHooks", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverCodex, "codex:default", "", "01999999-0000-4000-8000-000000000099", 1)
	}); err != nil {
		t.Fatal(err)
	}
	resUnloaded, err := svc.ProviderHooksList(ctx, "", sess.ID, nil, "")
	if err != nil {
		t.Fatalf("unloaded session ProviderHooksList against real codex: %v", err)
	}
	if len(resUnloaded.Data) != 1 || len(resUnloaded.Data[0].Hooks) == 0 {
		t.Fatalf("expected user hook for unloaded session, got %+v", resUnloaded)
	}

	// 3. Session with a real loaded thread in codex app-server (reproduces the fixed -32600 bug).
	proc, _, ok := drv.currentProc()
	if !ok {
		t.Fatal("expected active codex process")
	}
	thID, _, _, err := drv.ensureThreadForSession(ctx, proc, sess, proj, "", "", agentproto.RuntimeModeReadOnly)
	if err != nil {
		t.Fatalf("ensureThreadForSession: %v", err)
	}
	if _, _, err := svc.UpdateSessionAny(sess.ID, false, func(s *agentproto.Session) bool {
		s.BindProviderThread(agentproto.DriverCodex, "codex:default", "", thID, 2)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	resLoaded, err := svc.ProviderHooksList(ctx, "", sess.ID, nil, "")
	if err != nil {
		t.Fatalf("loaded session ProviderHooksList against real codex: %v", err)
	}
	if len(resLoaded.Data) != 1 || len(resLoaded.Data[0].Hooks) == 0 {
		t.Fatalf("expected user hook for loaded session, got %+v", resLoaded)
	}
	hookKey := resLoaded.Data[0].Hooks[0].Key

	// 4. Trust & toggle enabled via real codex app-server on loaded thread.
	resTrusted, err := svc.ProviderHooksTrust(ctx, "", sess.ID, nil, "", nil, true)
	if err != nil {
		t.Fatalf("ProviderHooksTrust against real codex: %v", err)
	}
	if len(resTrusted.Data) != 1 || len(resTrusted.Data[0].Hooks) == 0 || resTrusted.Data[0].Hooks[0].TrustStatus != agentproto.HookTrustTrusted {
		t.Fatalf("expected trusted hook after ProviderHooksTrust, got %+v", resTrusted)
	}
	resDisabled, err := svc.ProviderHooksSetEnabled(ctx, "", sess.ID, nil, "", hookKey, false)
	if err != nil {
		t.Fatalf("ProviderHooksSetEnabled against real codex: %v", err)
	}
	if len(resDisabled.Data) != 1 || len(resDisabled.Data[0].Hooks) == 0 || resDisabled.Data[0].Hooks[0].Enabled {
		t.Fatalf("expected disabled hook after ProviderHooksSetEnabled(false), got %+v", resDisabled)
	}
}

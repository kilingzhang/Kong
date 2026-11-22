//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

func TestClaudeRPCEndpointsAndStatusBroadcast(t *testing.T) {
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}
	stateDir := t.TempDir()
	claudeCfgDir := t.TempDir()
	repoDir := t.TempDir()

	fakeBin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo '2.1.329 (Claude Code)'; exit 0; fi\necho '{\"structured_output\":{\"branch_name\":\"fix/rpc-branch\"},\"is_error\":false}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Seed a native transcript for claude.session.sync_external.
	nativeID := "22222222-3333-4444-8555-666666666666"
	projSlug := filepath.Join(claudeCfgDir, "projects", "-rpc-demo")
	if err := os.MkdirAll(projSlug, 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := `{"type":"user","uuid":"u1","sessionId":"` + nativeID + `","cwd":"` + filepath.ToSlash(repoDir) + `","message":{"role":"user","content":"RPC import test"}}` + "\n" +
		`{"type":"assistant","uuid":"a1","sessionId":"` + nativeID + `","message":{"role":"assistant","content":[{"type":"text","text":"Imported ok."}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(projSlug, nativeID+".jsonl"), []byte(transcript), 0o644); err != nil {
		t.Fatal(err)
	}

	resolved, err := ResolveConfig(Config{
		StateDir: stateDir,
		ClaudeProbe: func(_ context.Context, binPath, cfgDir string, _ []string) (agentsvc.ClaudeCapabilitiesProbe, error) {
			return agentsvc.ClaudeCapabilitiesProbe{
				Version:          "2.1.329",
				SubscriptionType: "pro",
				Email:            "rpc@example.com",
				SlashCommands:    []string{"/compact", "/review"},
				Models: []agentsvc.ModelOption{
					{
						ID:                     "claude-sonnet-4-6",
						Model:                  "claude-sonnet-4-6",
						DisplayName:            "Claude Sonnet 4.6",
						IsDefault:              true,
						DefaultReasoningEffort: "medium",
						SupportedEfforts:       []string{"low", "medium", "high"},
						ServiceTiers:           []string{"standard", "fast"},
					},
				},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.agent.Close() })
	t.Cleanup(func() { _ = srv.terms.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Register a mock control peer to capture claude_status_changed broadcast frames.
	peer := &controlConn{outCh: make(chan []byte, 32)}
	srv.mu.Lock()
	srv.clients["test-peer"] = &clientState{ID: "test-peer", ActiveConn: peer}
	srv.mu.Unlock()
	t.Cleanup(func() {
		srv.mu.Lock()
		delete(srv.clients, "test-peer")
		srv.mu.Unlock()
	})

	call := func(method string, params any) json.RawMessage {
		t.Helper()
		var rawParams json.RawMessage
		if params != nil {
			b, err := json.Marshal(params)
			if err != nil {
				t.Fatalf("marshal %s: %v", method, err)
			}
			rawParams = b
		}
		res, apiErr := srv.dispatchClaudeMethod(ctx, peer, method, rawParams)
		if apiErr != nil {
			t.Fatalf("RPC %s failed: %+v", method, apiErr)
		}
		return res
	}

	// Point external Claude CLI binary at fakeBin.
	_, err = srv.agent.ConfigureExternalCLIBinary(ctx, agentsvc.EngineClaude, agentsvc.CodexBinaryConfig{
		Mode:             agentsvc.BinaryModeCustom,
		CustomBinaryPath: fakeBin,
	})
	if err != nil {
		t.Fatalf("ConfigureExternalCLIBinary: %v", err)
	}

	// 1. claude.configure
	cfgRaw := call("claude.configure", map[string]any{"config_dir": claudeCfgDir})
	var cfgSt agentsvc.ClaudeStatus
	if err := json.Unmarshal(cfgRaw, &cfgSt); err != nil {
		t.Fatalf("unmarshal claude.configure: %v", err)
	}
	if cfgSt.Config.ConfigDir != claudeCfgDir {
		t.Fatalf("expected config_dir %q, got %q", claudeCfgDir, cfgSt.Config.ConfigDir)
	}

	// 2. claude.refresh
	refRaw := call("claude.refresh", map[string]any{"force": true})
	var refSt agentsvc.ClaudeStatus
	if err := json.Unmarshal(refRaw, &refSt); err != nil {
		t.Fatalf("unmarshal claude.refresh: %v", err)
	}
	if !refSt.Installed || !refSt.Account.SignedIn || !strings.Contains(refSt.PlanLabel, "Pro") {
		t.Fatalf("unexpected claude.refresh result: %+v", refSt)
	}

	// 3. claude.status returns cached status.
	stRaw := call("claude.status", nil)
	var st agentsvc.ClaudeStatus
	if err := json.Unmarshal(stRaw, &st); err != nil {
		t.Fatalf("unmarshal claude.status: %v", err)
	}
	if len(st.Models) == 0 || st.Models[0].Model != "claude-sonnet-4-6" {
		t.Fatalf("unexpected claude.status models: %+v", st.Models)
	}

	// 4. claude.models.refresh
	modRaw := call("claude.models.refresh", nil)
	var modSt agentsvc.ClaudeStatus
	if err := json.Unmarshal(modRaw, &modSt); err != nil {
		t.Fatalf("unmarshal claude.models.refresh: %v", err)
	}
	if len(modSt.Models) == 0 {
		t.Fatalf("expected models from claude.models.refresh")
	}

	// 5. claude.session.sync_external
	proj, _, err := srv.agent.AddProject("RPC Demo", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	syncRaw := call("claude.session.sync_external", map[string]any{"project_id": proj.ID})
	var syncRes struct {
		Imported int                    `json:"imported"`
		Index    agentsvc.IndexSnapshot `json:"index"`
	}
	if err := json.Unmarshal(syncRaw, &syncRes); err != nil {
		t.Fatalf("unmarshal sync_external: %v", err)
	}
	if syncRes.Imported != 1 {
		t.Fatalf("unexpected sync_external response: %+v", syncRes)
	}

	// 6. Multi-instance RPCs (claude.instances.upsert / select / remove) & claude.text.generate.
	workDir := filepath.Join(t.TempDir(), "claude-work-rpc")
	upRaw := call("claude.instances.upsert", map[string]any{
		"name":       "Work",
		"config_dir": workDir,
	})
	var upSt agentsvc.ClaudeStatus
	if err := json.Unmarshal(upRaw, &upSt); err != nil {
		t.Fatalf("unmarshal claude.instances.upsert: %v", err)
	}
	if upSt.Config.ActiveInstanceID != "work" || len(upSt.Config.Instances) != 2 {
		t.Fatalf("unexpected upsert result: %+v", upSt.Config)
	}
	selRaw := call("claude.instances.select", map[string]any{"id": agentsvc.DefaultClaudeInstanceID})
	var selSt agentsvc.ClaudeStatus
	if err := json.Unmarshal(selRaw, &selSt); err != nil || selSt.Config.ActiveInstanceID != agentsvc.DefaultClaudeInstanceID {
		t.Fatalf("unexpected select result: %+v err=%v", selSt.Config, err)
	}
	remRaw := call("claude.instances.remove", map[string]any{"id": "work"})
	var remSt agentsvc.ClaudeStatus
	if err := json.Unmarshal(remRaw, &remSt); err != nil || len(remSt.Config.Instances) != 1 {
		t.Fatalf("unexpected remove result: %+v err=%v", remSt.Config, err)
	}

	genRaw := call("claude.text.generate", map[string]any{
		"kind":                "branch",
		"cwd":                 repoDir,
		"prompt":              "Fix RPC branch naming",
		"include_json_schema": true,
	})
	var genRes agentsvc.ClaudeTextGenResult
	if err := json.Unmarshal(genRaw, &genRes); err != nil || genRes.BranchName != "fix/rpc-branch" {
		t.Fatalf("unexpected claude.text.generate result: %+v err=%v", genRes, err)
	}

	// 7. Verify claude_status_changed broadcast arrived on peer.
	sawBroadcast := false
	deadline := time.After(2 * time.Second)
	for !sawBroadcast {
		select {
		case frame := <-peer.outCh:
			if strings.Contains(string(frame), `"claude_status_changed"`) {
				sawBroadcast = true
			}
		case <-deadline:
			t.Fatal("expected claude_status_changed event broadcast on control peer")
		}
	}
}

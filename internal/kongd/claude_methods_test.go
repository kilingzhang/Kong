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
		res, apiErr := srv.dispatchProviderMethod(ctx, peer, method, rawParams)
		if apiErr != nil {
			t.Fatalf("RPC %s failed: %+v", method, apiErr)
		}
		return res
	}
	decodeClaude := func(raw json.RawMessage, label string) agentsvc.ClaudeStatus {
		t.Helper()
		var snap agentsvc.ProviderStatusSnapshot
		if err := json.Unmarshal(raw, &snap); err != nil {
			t.Fatalf("unmarshal %s: %v", label, err)
		}
		st, ok := agentsvc.DecodeProviderStatusDetail[agentsvc.ClaudeStatus](snap)
		if !ok {
			t.Fatalf("missing claude detail in %s: %+v", label, snap)
		}
		return st
	}

	// Point external Claude CLI binary at fakeBin.
	_, err = srv.agent.ConfigureExternalCLIBinary(ctx, agentsvc.EngineClaude, agentsvc.CodexBinaryConfig{
		Mode:             agentsvc.BinaryModeCustom,
		CustomBinaryPath: fakeBin,
	})
	if err != nil {
		t.Fatalf("ConfigureExternalCLIBinary: %v", err)
	}

	// 1. provider.configure
	cfgRaw := call("provider.configure", map[string]any{
		"driver": agentsvc.EngineClaude,
		"config": map[string]any{"config_dir": claudeCfgDir},
	})
	cfgSt := decodeClaude(cfgRaw, "provider.configure")
	if cfgSt.Config.ConfigDir != claudeCfgDir {
		t.Fatalf("expected config_dir %q, got %q", claudeCfgDir, cfgSt.Config.ConfigDir)
	}

	// 2. provider.refresh
	refRaw := call("provider.refresh", map[string]any{"driver": agentsvc.EngineClaude, "force": true})
	refSt := decodeClaude(refRaw, "provider.refresh")
	if !refSt.Installed || !refSt.Account.SignedIn || !strings.Contains(refSt.PlanLabel, "Pro") {
		t.Fatalf("unexpected provider.refresh result: %+v", refSt)
	}

	// 3. provider.status returns cached status.
	stRaw := call("provider.status", map[string]any{"driver": agentsvc.EngineClaude})
	st := decodeClaude(stRaw, "provider.status")
	if len(st.Models) == 0 || st.Models[0].Model != "claude-sonnet-4-6" {
		t.Fatalf("unexpected provider.status models: %+v", st.Models)
	}

	// 4. provider.refresh (refresh_models)
	modRaw := call("provider.refresh", map[string]any{"driver": agentsvc.EngineClaude, "refresh_models": true})
	modSt := decodeClaude(modRaw, "provider.refresh(models)")
	if len(modSt.Models) == 0 {
		t.Fatalf("expected models from provider.refresh")
	}

	// 5. provider.external_sessions.sync
	proj, _, err := srv.agent.AddProject("RPC Demo", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	syncRaw := call("provider.external_sessions.sync", map[string]any{
		"driver":     agentsvc.EngineClaude,
		"project_id": proj.ID,
	})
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

	// 6. Multi-instance RPCs (provider.instances.upsert / select / remove) & provider.text.generate.
	workDir := filepath.Join(t.TempDir(), "claude-work-rpc")
	upRaw := call("provider.instances.upsert", map[string]any{
		"driver": agentsvc.EngineClaude,
		"instance": map[string]any{
			"name":       "Work",
			"config_dir": workDir,
		},
	})
	upSt := decodeClaude(upRaw, "provider.instances.upsert")
	if upSt.Config.ActiveInstanceID != "work" || len(upSt.Config.Instances) != 2 {
		t.Fatalf("unexpected upsert result: %+v", upSt.Config)
	}
	selRaw := call("provider.instances.select", map[string]any{"driver": agentsvc.EngineClaude, "id": agentsvc.DefaultClaudeInstanceID})
	selSt := decodeClaude(selRaw, "provider.instances.select")
	if selSt.Config.ActiveInstanceID != agentsvc.DefaultClaudeInstanceID {
		t.Fatalf("unexpected select result: %+v", selSt.Config)
	}
	remRaw := call("provider.instances.remove", map[string]any{"driver": agentsvc.EngineClaude, "id": "work"})
	remSt := decodeClaude(remRaw, "provider.instances.remove")
	if len(remSt.Config.Instances) != 1 {
		t.Fatalf("unexpected remove result: %+v", remSt.Config)
	}

	genRaw := call("provider.text.generate", map[string]any{
		"driver":              agentsvc.EngineClaude,
		"kind":                "branch",
		"cwd":                 repoDir,
		"prompt":              "Fix RPC branch naming",
		"include_json_schema": true,
	})
	var genRes agentsvc.ClaudeTextGenResult
	if err := json.Unmarshal(genRaw, &genRes); err != nil || genRes.BranchName != "fix/rpc-branch" {
		t.Fatalf("unexpected provider.text.generate result: %+v err=%v", genRes, err)
	}

	// 7. Verify provider_status_changed broadcast arrived on peer.
	sawBroadcast := false
	deadline := time.After(2 * time.Second)
	for !sawBroadcast {
		select {
		case frame := <-peer.outCh:
			if strings.Contains(string(frame), `"provider_status_changed"`) {
				sawBroadcast = true
			}
		case <-deadline:
			t.Fatal("expected provider_status_changed event broadcast on control peer")
		}
	}

	// 8. provider.runtime_mode_limits reports supported modes & per-directory auto mode restrictions.
	limProjDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(limProjDir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(limProjDir, ".claude", "settings.json"), []byte(`{"disableAutoMode":"disable"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	limRaw := call("provider.runtime_mode_limits", map[string]any{
		"driver": agentsvc.EngineClaude,
		"cwd":    limProjDir,
	})
	var limRes agentsvc.RuntimeModeLimitsResponse
	if err := json.Unmarshal(limRaw, &limRes); err != nil {
		t.Fatalf("unmarshal provider.runtime_mode_limits: %v", err)
	}
	if len(limRes.SupportedModes) != 4 || len(limRes.Limits) != 1 || limRes.Limits[0].Mode != agentsvc.RuntimeModeAuto || limRes.Limits[0].Source != agentsvc.RuntimeModeLimitProjectSettings {
		t.Fatalf("unexpected provider.runtime_mode_limits response: %+v", limRes)
	}
}
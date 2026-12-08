//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"log"
	"os"
	"path/filepath"
	"testing"

	"kong/internal/daemonctl"
)

func TestExternalImportListAndSelectiveSyncRPC(t *testing.T) {
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}
	stateDir := t.TempDir()
	claudeCfgDir := t.TempDir()
	repoDir := t.TempDir()

	projSlug := filepath.Join(claudeCfgDir, "projects", "-rpc-select")
	if err := os.MkdirAll(projSlug, 0o755); err != nil {
		t.Fatal(err)
	}
	idA := "aaaaaaaa-1111-4111-8111-111111111111"
	idB := "bbbbbbbb-2222-4222-8222-222222222222"
	for _, item := range []struct {
		id, prompt string
	}{
		{idA, "Keep this one"},
		{idB, "Skip this one"},
	} {
		body := `{"type":"user","uuid":"u1","sessionId":"` + item.id + `","cwd":"` + filepath.ToSlash(repoDir) + `","message":{"role":"user","content":"` + item.prompt + `"}}` + "\n" +
			`{"type":"assistant","uuid":"a1","sessionId":"` + item.id + `","message":{"role":"assistant","content":[{"type":"text","text":"OK"}]}}` + "\n"
		if err := os.WriteFile(filepath.Join(projSlug, item.id+".jsonl"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir})
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.agent.Close() })
	t.Cleanup(func() { _ = srv.terms.Close() })

	ctx := context.Background()
	cfgRaw, _ := json.Marshal(agentproto.ClaudeConfig{ConfigDir: claudeCfgDir})
	if _, err := srv.agent.ProviderConfigure(ctx, agentproto.EngineClaude, cfgRaw); err != nil {
		t.Fatalf("ConfigureClaude: %v", err)
	}
	proj, _, err := srv.agent.AddProject("RPC Select", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	peer := newTestConn("test-peer", kongproto.Principal{}, nil).cl
	call := func(method string, payload any) json.RawMessage {
		t.Helper()
		raw, _ := json.Marshal(payload)
		res, apiErr := srv.dispatchProviderMethod(ctx, peer, method, raw)
		if apiErr != nil {
			t.Fatalf("%s failed: %+v", method, apiErr)
		}
		return res
	}

	listRaw := call("provider.external_sessions.list", map[string]any{"driver": agentproto.EngineClaude, "project_id": proj.ID})
	var listRes struct {
		Threads []agentproto.ExternalThreadCandidate `json:"threads"`
	}
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatalf("unmarshal list_external: %v", err)
	}
	if len(listRes.Threads) != 2 {
		t.Fatalf("expected 2 listed Claude threads, got %+v", listRes.Threads)
	}

	syncRaw := call("provider.external_sessions.sync", map[string]any{
		"driver":     agentproto.EngineClaude,
		"project_id": proj.ID,
		"thread_ids": []string{idA},
	})
	var syncRes struct {
		Imported int                      `json:"imported"`
		Index    agentproto.IndexSnapshot `json:"index"`
	}
	if err := json.Unmarshal(syncRaw, &syncRes); err != nil {
		t.Fatalf("unmarshal sync_external: %v", err)
	}
	if syncRes.Imported != 1 {
		t.Fatalf("expected 1 imported thread, got %+v", syncRes)
	}
	if len(syncRes.Index.Sessions) != 1 || syncRes.Index.Sessions[0].ActiveNativeThreadID() != idA {
		t.Fatalf("expected only %s imported, got %+v", idA, syncRes.Index.Sessions)
	}
}

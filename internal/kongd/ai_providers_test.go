package kongd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestNodeConfigAIProvidersSecretsRPCsAndTranslationBinding(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var authHeader atomic.Value
	authHeader.Store("")
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader.Store(r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer sk-provider-1" &&
			r.Header.Get("Authorization") != "Bearer sk-draft-override" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]string{{"id": "magpie-qwen"}, {"id": "deepseek-v3"}},
			})
		case "/v1/chat/completions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "magpie-qwen",
				"choices": []map[string]any{
					{"message": map[string]string{"role": "assistant", "content": `{"text":"Hello from bound provider."}`}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer gw.Close()

	var sysHits atomic.Int32
	sysSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sysHits.Add(1)
		if r.Header.Get("Authorization") != "Bearer sys-secret-1" {
			http.Error(w, "bad token", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"answers": map[string]any{
				"health_check": map[string]any{"type": "noul", "noul": 0.9},
			},
		})
	}))
	defer sysSrv.Close()

	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dir,
			SocketPath: filepath.Join(dir, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
		},
	})
	if err != nil {
		t.Fatalf("connect local control: %v", err)
	}
	defer cli.Close(context.Background())

	// 1. Save two providers + SystemOne with write-only secrets.
	nc := srv.RedactedNodeConfig()
	nc.AI = kongproto.NodeAIConfig{
		DefaultProviderID: "magpie",
		Providers: []kongproto.AIProviderConfig{
			{
				ID:              "magpie",
				Name:            "Local Magpie",
				Protocol:        kongproto.AIProtocolOpenAICompatible,
				Enabled:         true,
				BaseURL:         gw.URL + "/v1",
				DefaultModel:    "magpie-qwen",
				AllowMeshBorrow: true,
				APIKey:          "sk-provider-1",
			},
			{
				ID:       "backup",
				Name:     "Backup",
				Protocol: kongproto.AIProtocolOpenAICompatible,
				Enabled:  false,
				BaseURL:  gw.URL + "/v1",
				APIKey:   "sk-provider-2",
			},
		},
		SystemOne: kongproto.SystemOneConfig{
			Enabled:   true,
			Endpoint:  sysSrv.URL,
			Model:     "typesafe/jev-latest",
			TimeoutMs: 1200,
			Token:     "sys-secret-1",
		},
	}
	var saved kongproto.NodeConfig
	if _, err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: nc}, &saved); err != nil {
		t.Fatalf("config.node.set AI providers: %v", err)
	}
	if len(saved.AI.Providers) != 2 || !saved.AI.Providers[0].HasAPIKey || saved.AI.Providers[0].APIKey != "" {
		t.Fatalf("unexpected redacted saved provider state: %+v", saved.AI.Providers)
	}
	if !saved.AI.SystemOne.Enabled || !saved.AI.SystemOne.HasToken || saved.AI.SystemOne.Token != "" {
		t.Fatalf("unexpected redacted SystemOne state: %+v", saved.AI.SystemOne)
	}
	if srv.AIProviderAPIKey("magpie") != "sk-provider-1" || srv.AIProviderAPIKey("backup") != "sk-provider-2" || srv.SystemOneToken() != "sys-secret-1" {
		t.Fatal("expected secrets stored in 0600 store")
	}

	// Verify SystemOne registry injection into agentsvc works when explicitly enabled.
	if eval, sysCfg, ok := srv.aiProviders.SystemOne(); !ok || eval == nil || sysCfg.Endpoint != sysSrv.URL {
		t.Fatalf("expected SystemOne registered on kongd.Server, ok=%v cfg=%+v", ok, sysCfg)
	}

	// 2. Test ai.provider.models & ai.provider.test using saved credentials + draft override.
	var modelsOut kongrpc.AIProviderModelsOutput
	if _, err := cli.Call(ctx, "ai.provider.models", kongrpc.AIProviderModelsInput{ProviderID: "magpie"}, &modelsOut); err != nil {
		t.Fatalf("ai.provider.models saved: %v", err)
	}
	if len(modelsOut.Models) != 2 || modelsOut.Models[0] != "magpie-qwen" {
		t.Fatalf("unexpected ai.provider.models: %+v", modelsOut)
	}

	var testOut kongrpc.AIProviderTestOutput
	if _, err := cli.Call(ctx, "ai.provider.test", kongrpc.AIProviderTestInput{ProviderID: "magpie"}, &testOut); err != nil || !testOut.OK {
		t.Fatalf("ai.provider.test saved failed: err=%v out=%+v", err, testOut)
	}
	var draftTestOut kongrpc.AIProviderTestOutput
	if _, err := cli.Call(ctx, "ai.provider.test", kongrpc.AIProviderTestInput{
		Protocol: kongproto.AIProtocolOpenAICompatible,
		BaseURL:  gw.URL + "/v1",
		APIKey:   "sk-draft-override",
	}, &draftTestOut); err != nil || !draftTestOut.OK {
		t.Fatalf("ai.provider.test draft failed: err=%v out=%+v", err, draftTestOut)
	}

	// 3. Test ai.systemone.test RPC.
	var sysTest kongrpc.SystemOneTestOutput
	if _, err := cli.Call(ctx, "ai.systemone.test", kongrpc.SystemOneTestInput{}, &sysTest); err != nil || !sysTest.OK || sysHits.Load() != 1 {
		t.Fatalf("ai.systemone.test failed: err=%v out=%+v hits=%d", err, sysTest, sysHits.Load())
	}

	// 4. Bind Phrase Translate to "default" AI Provider without setting Translation.BaseURL/APIKey/Enabled.
	boundNC := srv.RedactedNodeConfig()
	boundNC.Translation.Enabled = false
	boundNC.Translation.BaseURL = "http://127.0.0.1:9/unused"
	boundNC.Translation.AllowMeshBorrow = true
	boundNC.Translation.ProviderID = kongproto.TranslationProviderDefault
	boundNC.Translation.Plugin.Configured = true
	boundNC.Translation.Plugin.Enabled = true
	if _, err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: boundNC}, nil); err != nil {
		t.Fatalf("bind translation to default provider: %v", err)
	}

	var trOut kongrpc.MeshTranslateInvokeOutput
	if _, err := cli.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:   "to_english",
		Text: "请修复这个缓存问题",
	}, &trOut); err != nil {
		t.Fatalf("bound translation invoke failed: %v", err)
	}
	if trOut.Translated != "Hello from bound provider." || authHeader.Load() != "Bearer sk-provider-1" {
		t.Fatalf("unexpected bound translation result=%+v auth=%v", trOut, authHeader.Load())
	}

	// 5. Invalid URL must return 400.
	badNC := srv.RedactedNodeConfig()
	badNC.AI.Providers[0].BaseURL = "ftp://invalid.example/v1"
	if _, err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: badNC}, nil); err == nil {
		t.Fatal("expected invalid provider BaseURL to be rejected")
	}

	// 6. Older client zero NodeAIConfig must preserve saved AI configuration.
	olderNC := srv.RedactedNodeConfig()
	olderNC.AI = kongproto.NodeAIConfig{}
	var afterOlder kongproto.NodeConfig
	if _, err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: olderNC}, &afterOlder); err != nil {
		t.Fatalf("older client update failed: %v", err)
	}
	if len(afterOlder.AI.Providers) != 2 || !afterOlder.AI.SystemOne.Enabled {
		t.Fatalf("older client wiped AI configuration: %+v", afterOlder.AI)
	}

	// 7. Deleting backup provider prunes orphaned API key; clearing SystemOne token clears secret.
	pruneNC := srv.RedactedNodeConfig()
	pruneNC.AI.Providers = pruneNC.AI.Providers[:1]
	pruneNC.AI.Providers[0].ClearAPIKey = true
	pruneNC.AI.SystemOne.ClearToken = true
	var afterPrune kongproto.NodeConfig
	if _, err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: pruneNC}, &afterPrune); err != nil {
		t.Fatalf("prune & clear secrets failed: %v", err)
	}
	if afterPrune.AI.Providers[0].HasAPIKey || afterPrune.AI.SystemOne.HasToken {
		t.Fatalf("expected cleared secrets, got %+v", afterPrune.AI)
	}
	if srv.AIProviderAPIKey("magpie") != "" || srv.AIProviderAPIKey("backup") != "" || srv.SystemOneToken() != "" {
		t.Fatal("expected provider/backup/systemone secrets cleared from store")
	}
}

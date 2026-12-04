package kongd

import (
	"context"
	"os"
	"testing"

	"kong/internal/daemonctl"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
)

// TestLegacyMeshTranslationAdoptsIntoNodeConfigOnce verifies that a device's
// last locally stored MeshProfile translation settings move into its own
// NodeConfig exactly once, and never overwrite a later per-device choice.
func TestLegacyMeshTranslationAdoptsIntoNodeConfigOnce(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "kong-trlegacy-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	db, err := kongdb.OpenStateDir(dir)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	legacy := map[string]any{
		"origin_host_id":     "host:legacy",
		"updated_at_unix_ms": 1234,
		"translation": map[string]any{
			"enabled":           true,
			"default_enabled":   false,
			"source_lang":       "ja",
			"target_lang":       "zh-CN",
			"reading_mode":      "chinese",
			"learning_enabled":  true,
			"learning_expanded": true,
			"agent_overrides":   map[string]bool{"claude": true, "codex": false},
			"session_overrides": map[string]bool{"sess-1": false},
		},
	}
	if err := db.PutConfigJSON(meshProfileConfigKey, 7, "host:legacy", 1234, legacy); err != nil {
		t.Fatalf("seed legacy mesh profile: %v", err)
	}
	_ = db.Close()

	srv, stop := startTestServerAtDir(t, dir, daemonctl.Config{})
	cfg := srv.RedactedNodeConfig()
	if !cfg.Translation.Plugin.Configured {
		t.Fatalf("expected legacy translation adoption to mark plugin configured: %+v", cfg.Translation.Plugin)
	}
	if !cfg.Translation.Plugin.Enabled || cfg.Translation.Plugin.DefaultEnabled ||
		cfg.Translation.Plugin.SourceLang != "ja" || cfg.Translation.Plugin.TargetLang != "zh-CN" ||
		cfg.Translation.Plugin.ReadingMode != "chinese" || !cfg.Translation.Plugin.LearningEnabled ||
		!cfg.Translation.Plugin.LearningExpanded ||
		!cfg.Translation.Plugin.AgentOverrides["claude"] || cfg.Translation.Plugin.AgentOverrides["codex"] ||
		cfg.Translation.Plugin.SessionOverrides["sess-1"] {
		t.Fatalf("unexpected adopted translation plugin settings: %+v", cfg.Translation.Plugin)
	}

	cfg.Translation.Plugin.Enabled = false
	if _, apiErr := srv.updateNodeConfig(context.Background(), cfg); apiErr != nil {
		t.Fatalf("disable plugin after adoption: %v", apiErr)
	}
	stop()

	srv2, _ := startTestServerAtDir(t, dir, daemonctl.Config{})
	cfg2 := srv2.RedactedNodeConfig()
	if cfg2.Translation.Plugin.Enabled {
		t.Fatal("legacy adoption overwrote the later per-device disable")
	}
	if !cfg2.Translation.Plugin.Configured || cfg2.Translation.Plugin.ReadingMode != "chinese" {
		t.Fatalf("expected later device choice preserved, got %+v", cfg2.Translation.Plugin)
	}
}

// TestNodeConfigUpdateKeepsPluginForOlderClients verifies that a NodeConfig
// written by a client that predates the per-device Phrase Translate section
// cannot reset settings this device already stores.
func TestNodeConfigUpdateKeepsPluginForOlderClients(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "kong-trcompat-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	srv, _ := startTestServerAtDir(t, dir, daemonctl.Config{})
	cfg := srv.RedactedNodeConfig()
	cfg.Translation.Plugin = kongproto.NodeTranslationPluginConfig{
		Configured:     true,
		Enabled:        true,
		DefaultEnabled: true,
		SourceLang:     "zh-CN",
		TargetLang:     "ja",
		ReadingMode:    "chinese",
		AgentOverrides: map[string]bool{"codex": false},
	}
	if _, apiErr := srv.updateNodeConfig(context.Background(), cfg); apiErr != nil {
		t.Fatalf("save device plugin settings: %v", apiErr)
	}

	older := srv.RedactedNodeConfig()
	older.Translation.Plugin = kongproto.NodeTranslationPluginConfig{}
	got, apiErr := srv.updateNodeConfig(context.Background(), older)
	if apiErr != nil {
		t.Fatalf("older-client update: %v", apiErr)
	}
	if !got.Translation.Plugin.Configured || !got.Translation.Plugin.Enabled ||
		got.Translation.Plugin.TargetLang != "ja" || got.Translation.Plugin.ReadingMode != "chinese" {
		t.Fatalf("older-client update reset device plugin settings: %+v", got.Translation.Plugin)
	}
	if codexOn, ok := got.Translation.Plugin.AgentOverrides["codex"]; !ok || codexOn {
		t.Fatalf("older-client update reset agent overrides: %+v", got.Translation.Plugin.AgentOverrides)
	}
}

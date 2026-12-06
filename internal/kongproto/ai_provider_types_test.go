package kongproto

import "testing"

func TestResolveAIProvider(t *testing.T) {
	t.Parallel()

	ai := NodeAIConfig{
		DefaultProviderID: "magpie",
		Providers: []AIProviderConfig{
			{ID: "backup", Name: "Backup", Enabled: true, BaseURL: "https://backup.example/v1"},
			{ID: "magpie", Name: "Local Magpie", Enabled: true, BaseURL: "http://127.0.0.1:3425/v1", HasAPIKey: true},
		},
	}

	if _, ok := ResolveAIProvider(ai, ""); ok {
		t.Fatal("empty ref must not resolve")
	}
	gotDef, ok := ResolveAIProvider(ai, TranslationProviderDefault)
	if !ok || gotDef.ID != "magpie" {
		t.Fatalf("default ref = (%+v, %v), want magpie", gotDef, ok)
	}
	gotExplicit, ok := ResolveAIProvider(ai, "backup")
	if !ok || gotExplicit.ID != "backup" {
		t.Fatalf("explicit ref = (%+v, %v), want backup", gotExplicit, ok)
	}
	if _, ok := ResolveAIProvider(ai, "unknown"); ok {
		t.Fatal("unknown ref must not resolve")
	}

	// Stale DefaultProviderID falls back to first enabled, then first configured.
	ai.DefaultProviderID = "deleted"
	ai.Providers[0].Enabled = false
	gotFallback, ok := ResolveAIProvider(ai, TranslationProviderDefault)
	if !ok || gotFallback.ID != "magpie" {
		t.Fatalf("stale default fallback = (%+v, %v), want first enabled magpie", gotFallback, ok)
	}
	ai.Providers[1].Enabled = false
	gotFirst, ok := ResolveAIProvider(ai, TranslationProviderDefault)
	if !ok || gotFirst.ID != "backup" {
		t.Fatalf("all-disabled fallback = (%+v, %v), want first provider backup", gotFirst, ok)
	}
}

func TestResolveTranslationBackend(t *testing.T) {
	t.Parallel()

	nc := DefaultNodeConfig(ServerSettings{})
	nc.Translation.Enabled = true
	nc.Translation.Model = "custom-model"
	nc.Translation.HasAPIKey = true

	// 1. Custom mode.
	custom := ResolveTranslationBackend(nc)
	if custom.UsingProvider || !custom.Enabled || !custom.AllowMeshBorrow || !custom.HasAPIKey {
		t.Fatalf("unexpected custom backend: %+v", custom)
	}
	if custom.BaseURL != DefaultTranslateBaseURL || custom.Model != "custom-model" {
		t.Fatalf("unexpected custom URL/model: %+v", custom)
	}

	// 2. Bound to default provider (model override + default model fallback).
	nc.AI = NodeAIConfig{
		DefaultProviderID: "magpie",
		Providers: []AIProviderConfig{
			{
				ID:              "magpie",
				Name:            "Magpie",
				Protocol:        AIProtocolOpenAICompatible,
				Enabled:         true,
				BaseURL:         "http://127.0.0.1:3425/v1/",
				DefaultModel:    "gpt-4o-mini",
				AllowMeshBorrow: true,
				HasAPIKey:       true,
			},
		},
	}
	nc.Translation.Enabled = false
	nc.Translation.ProviderID = TranslationProviderDefault
	nc.Translation.Model = ""
	boundDef := ResolveTranslationBackend(nc)
	if !boundDef.UsingProvider || !boundDef.Enabled || !boundDef.AllowMeshBorrow || !boundDef.HasAPIKey {
		t.Fatalf("expected enabled bound default provider: %+v", boundDef)
	}
	if boundDef.ProviderID != "magpie" || boundDef.BaseURL != "http://127.0.0.1:3425/v1" || boundDef.Model != "gpt-4o-mini" {
		t.Fatalf("unexpected bound provider fields: %+v", boundDef)
	}

	// Translation-level model override takes precedence over provider DefaultModel.
	nc.Translation.Model = "deepseek-chat"
	if got := ResolveTranslationBackend(nc); got.Model != "deepseek-chat" {
		t.Fatalf("expected translation model override, got %+v", got)
	}

	// 3. Bound provider disabled -> Enabled and AllowMeshBorrow both false.
	nc.AI.Providers[0].Enabled = false
	disabled := ResolveTranslationBackend(nc)
	if !disabled.UsingProvider || disabled.Enabled || disabled.AllowMeshBorrow || disabled.MissingProvider {
		t.Fatalf("expected disabled bound state: %+v", disabled)
	}

	// 4. Missing explicit provider -> MissingProvider true.
	nc.Translation.ProviderID = "nonexistent"
	missing := ResolveTranslationBackend(nc)
	if !missing.UsingProvider || !missing.MissingProvider || missing.Enabled || missing.AllowMeshBorrow {
		t.Fatalf("expected missing bound state: %+v", missing)
	}
}

func TestCloneAndStripNodeConfigSecrets(t *testing.T) {
	t.Parallel()

	orig := DefaultNodeConfig(ServerSettings{
		AuthKey:    "auth-secret",
		IrohRelays: []CustomIrohRelay{{ID: "r1", URL: "https://relay.example"}},
	})
	orig.Integrations.FavoriteModels = []string{"gpt-5"}
	orig.Translation.APIKey = "tr-key"
	orig.Translation.ClearAPIKey = true
	orig.Translation.Plugin.AgentOverrides = map[string]bool{"codex": true}
	orig.Translation.Plugin.SessionOverrides = map[string]bool{"s1": false}
	orig.AI = NodeAIConfig{
		DefaultProviderID: "p1",
		Providers: []AIProviderConfig{
			{ID: "p1", Name: "P1", BaseURL: "https://p1.example/v1", APIKey: "sk-1", ClearAPIKey: true},
		},
		SystemOne: SystemOneConfig{
			Token:      "sys-tok",
			ClearToken: true,
		},
	}

	cp := CloneNodeConfig(orig)
	cp.AI.Providers[0].Name = "Mutated"
	cp.Integrations.FavoriteModels[0] = "other"
	cp.Network.IrohRelays[0].Name = "OtherRelay"
	cp.Translation.Plugin.AgentOverrides["codex"] = false
	cp.Translation.Plugin.SessionOverrides["s1"] = true

	if orig.AI.Providers[0].Name != "P1" || orig.Integrations.FavoriteModels[0] != "gpt-5" ||
		orig.Network.IrohRelays[0].Name != "" || !orig.Translation.Plugin.AgentOverrides["codex"] ||
		orig.Translation.Plugin.SessionOverrides["s1"] {
		t.Fatalf("CloneNodeConfig aliased source fields: %+v", orig)
	}

	StripNodeConfigSecrets(&cp)
	if cp.Network.AuthKey != "" || cp.Translation.APIKey != "" || cp.Translation.ClearAPIKey ||
		cp.AI.Providers[0].APIKey != "" || cp.AI.Providers[0].ClearAPIKey ||
		cp.AI.SystemOne.Token != "" || cp.AI.SystemOne.ClearToken {
		t.Fatalf("StripNodeConfigSecrets left secret fields populated: %+v", cp)
	}
}

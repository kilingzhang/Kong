package main

import (
	"encoding/json"
	"kong/internal/client/prefs"
	"os"
	"path/filepath"
	"testing"

	"kong/internal/configmeta"
)

func TestConfigMetadataCoversEveryPreference(t *testing.T) {
	metas, order := prefs.DefaultConfigMetaRegistry.All()
	if len(order) != len(metas) {
		t.Fatalf("metadata order %d does not match map %d", len(order), len(metas))
	}
	for _, key := range configmeta.LeafPaths(prefs.Preferences{}) {
		meta, ok := metas[key]
		if !ok {
			t.Fatalf("missing metadata for preference %q", key)
		}
		if meta.Category == "" || meta.Title == "" || meta.Summary == "" ||
			meta.Type == "" || meta.Apply == "" || meta.Risk == "" {
			t.Fatalf("incomplete metadata for %q: %+v", key, meta)
		}
	}
	critical := []string{
		"interface.language",
		"interface.motion",
		"interface.glassPanes",
		"terminal.shellMode",
		"updates.automation",
		"developer.enabled",
	}
	for _, key := range critical {
		if !metas[key].Explicit {
			t.Fatalf("critical preference %q should have explicit metadata", key)
		}
	}
}

func TestConfigCategoriesFollowSettingsIA(t *testing.T) {
	cases := []struct {
		key      string
		category string
	}{
		{"developer.enabled", "logs"},
		{"developer.promptSuggestions", "labs"},
		{"developer.metalHUD", "labs"},
		{"developer.metalHUDLayout", "labs"},
		{"developer.metalHUDScale", "labs"},
		{"updates.automation", "advanced"},
		{"composer.projects", "advanced"},
		{"interface.language", "interface"},
	}
	for _, tc := range cases {
		meta, ok := prefs.DefaultConfigMetaRegistry.Describe(tc.key)
		if !ok {
			t.Fatalf("missing metadata for %q", tc.key)
		}
		if meta.Category != tc.category {
			t.Fatalf("%s category = %q, want %q", tc.key, meta.Category, tc.category)
		}
	}
}

func TestConfigCompactIndexStaysSmall(t *testing.T) {
	raw, err := json.Marshal(prefs.DefaultConfigMetaRegistry.CompactIndex())
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 1536 {
		t.Fatalf("compact config index is %d bytes, want <= 1536:\n%s", len(raw), raw)
	}
}

func TestConfigSearchDescribeAndGet(t *testing.T) {
	results := prefs.DefaultConfigMetaRegistry.Search("language", 10)
	found := false
	for _, meta := range results {
		if meta.Key == "interface.language" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("config search for language did not return interface.language: %+v", results)
	}

	meta, ok := prefs.DefaultConfigMetaRegistry.Describe("interface.language")
	if !ok || meta.Risk != configmeta.RiskSafe || meta.Apply != configmeta.ApplyLive {
		t.Fatalf("unexpected metadata for interface.language: ok=%v meta=%+v", ok, meta)
	}
	if _, ok := prefs.DefaultConfigMetaRegistry.Describe("does.not.exist"); ok {
		t.Fatal("unknown config key should not resolve")
	}

	prefs := prefs.Default()
	value, ok := configmeta.ValueByKey(&prefs, "interface.language")
	if !ok {
		t.Fatal("expected interface.language value")
	}
	if value != "" {
		t.Fatalf("default language = %v, want empty follow-system value", value)
	}
}

func TestConfigCategoryLoadsOneSection(t *testing.T) {
	entries := prefs.DefaultConfigMetaRegistry.Category("interface")
	if len(entries) == 0 {
		t.Fatal("expected interface metadata entries")
	}
	for _, meta := range entries {
		if meta.Category != "interface" {
			t.Fatalf("category loader leaked %q from %q", meta.Category, meta.Key)
		}
	}
	if got := prefs.DefaultConfigMetaRegistry.Category("does-not-exist"); len(got) != 0 {
		t.Fatalf("unknown category returned %d entries", len(got))
	}
}

func TestConfigRelatedResolvesDependencies(t *testing.T) {
	related, ok := prefs.DefaultConfigMetaRegistry.Related("interface.glassPanes")
	if !ok {
		t.Fatal("expected metadata for interface.glassPanes")
	}
	deps, ok := related["dependsOn"].([]configmeta.SettingMeta)
	if !ok || len(deps) == 0 {
		t.Fatalf("expected resolved dependencies, got %+v", related["dependsOn"])
	}
	if deps[0].Key != "interface.material" {
		t.Fatalf("unexpected dependency: %+v", deps)
	}
}

func TestConfigMetadataJSON(t *testing.T) {
	raw, err := prefs.DefaultConfigMetaRegistry.MetadataJSON()
	if err != nil {
		t.Fatal(err)
	}
	var list []configmeta.SettingMeta
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 {
		t.Fatal("expected metadata snapshot entries")
	}
}

func TestWriteConfigMetaSnapshot(t *testing.T) {
	stateDir := t.TempDir()
	if err := prefs.DefaultConfigMetaRegistry.WriteSnapshot(stateDir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(stateDir, "creation", "config-meta.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		V        int                      `json:"v"`
		Compact  map[string]any           `json:"compact"`
		Settings []configmeta.SettingMeta `json:"settings"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.V != 1 || len(snapshot.Settings) == 0 || snapshot.Compact == nil {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
}

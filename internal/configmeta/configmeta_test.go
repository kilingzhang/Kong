package configmeta

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type samplePrefs struct {
	Version   int `json:"version"`
	Interface struct {
		Language   string `json:"language"`
		Material   string `json:"material"`
		GlassPanes bool   `json:"glassPanes"`
		Motion     string `json:"motion"`
	} `json:"interface"`
	Developer struct {
		Enabled        bool    `json:"enabled"`
		MetalHUD       bool    `json:"metalHUD"`
		MetalHUDLayout string  `json:"metalHUDLayout"`
		MetalHUDScale  float64 `json:"metalHUDScale"`
	} `json:"developer"`
}

func newSampleRegistry() *Registry {
	return NewRegistry(func() any {
		var p samplePrefs
		p.Version = 1
		p.Interface.Material = "glass"
		p.Interface.GlassPanes = true
		p.Interface.Motion = "natural"
		p.Developer.MetalHUDLayout = "standard"
		p.Developer.MetalHUDScale = 0.5
		return &p
	})
}

func TestRegistryCompactSearchDescribeRelatedAndSnapshot(t *testing.T) {
	reg := newSampleRegistry()

	raw, err := json.Marshal(reg.CompactIndex())
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 1536 {
		t.Fatalf("compact config index is %d bytes, want <= 1536", len(raw))
	}

	results := reg.Search("language", 10)
	found := false
	for _, meta := range results {
		if meta.Key == "interface.language" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("search for language did not return interface.language: %+v", results)
	}

	meta, ok := reg.Describe("interface.language")
	if !ok || meta.Risk != RiskSafe || meta.Apply != ApplyLive {
		t.Fatalf("unexpected metadata: ok=%v meta=%+v", ok, meta)
	}
	if _, ok := reg.Describe("does.not.exist"); ok {
		t.Fatal("unknown key should not resolve")
	}

	if entries := reg.Category("interface"); len(entries) == 0 {
		t.Fatal("expected interface metadata entries")
	}
	if entries := reg.Category("does-not-exist"); len(entries) != 0 {
		t.Fatalf("unknown category returned %d entries", len(entries))
	}

	related, ok := reg.Related("interface.glassPanes")
	if !ok {
		t.Fatal("expected metadata for interface.glassPanes")
	}
	deps, ok := related["dependsOn"].([]SettingMeta)
	if !ok || len(deps) == 0 || deps[0].Key != "interface.material" {
		t.Fatalf("unexpected dependency: %+v", related["dependsOn"])
	}

	var p samplePrefs
	p.Interface.Material = "classic"
	if v, ok := ValueByKey(&p, "interface.material"); !ok || v != "classic" {
		t.Fatalf("ValueByKey = (%v, %v), want classic", v, ok)
	}

	stateDir := t.TempDir()
	if err := reg.WriteSnapshot(stateDir); err != nil {
		t.Fatal(err)
	}
	snapRaw, err := os.ReadFile(filepath.Join(stateDir, "creation", "config-meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var snap struct {
		V        int           `json:"v"`
		Settings []SettingMeta `json:"settings"`
	}
	if err := json.Unmarshal(snapRaw, &snap); err != nil || snap.V != 1 || len(snap.Settings) == 0 {
		t.Fatalf("unexpected snapshot: err=%v snap=%+v", err, snap)
	}
}

package main

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

func configTestParse(t *testing.T, text, path string) *configPreviewData {
	t.Helper()
	d := parseConfigPreview(text, path)
	if d.Err != "" {
		t.Fatal(d.Err)
	}
	return d
}

func configTestApp() *app { return &app{} }

func TestConfigRenderHeadless(t *testing.T) {
	t.Setenv("CI", "true")
	a := configTestApp()
	d := configTestParse(t, `{"name":"Kong","token":"config-private","nested":{"value":1}}`, "a.json")
	state := &configUIState{}
	tx := locales.In("en")
	tt := testpreview.NewTester(t, func(c *ui.Context) { a.renderConfigPreviewView(c, kit.Colors(false), tx, "test", "a.json", d, state) }, 800, 500)
	tt.Frame()
	if !tt.HasText("••••••") || tt.HasText("config-private") || !tt.HasText(tx.FilePreviewStatusKeys(4)) || !tt.HasText("value") {
		t.Fatalf("texts = %v", tt.Texts())
	}
	click(t, tt, tx.FilePreviewConfigReveal())
	tt.Frame()
	if !state.Reveal || !tt.HasText("config-private") {
		t.Fatalf("reveal = %v", tt.Texts())
	}
	click(t, tt, tx.FilePreviewConfigHide())
	tt.Frame()
	if tt.HasText("config-private") {
		t.Fatal("hide failed")
	}
	click(t, tt, "nested")
	tt.Frame()
	if slices.Contains(tt.Texts(), "value") {
		t.Fatalf("container did not collapse: expanded=%v texts=%v", state.Expanded, tt.Texts())
	}
	click(t, tt, "nested")
	tt.Frame()
	if !slices.Contains(tt.Texts(), "value") {
		t.Fatal("container did not expand")
	}
}

func envTestData() *envPreviewData {
	return parseEnvPreview("# heading\nAPI_TOKEN=env-private # comment-private\nNAME=Kong")
}

func TestEnvRenderHeadlessMasking(t *testing.T) {
	t.Setenv("CI", "true")
	a := configTestApp()
	d := envTestData()
	state := &envUIState{}
	tx := locales.In("en")
	tt := testpreview.NewTester(t, func(c *ui.Context) { a.renderEnvPreviewView(c, kit.Colors(false), tx, "test", d, state, true) }, 900, 500)
	tt.Frame()
	if !tt.HasText("••••••") || tt.HasText("env-private") || tt.HasText("# comment-private") || !tt.HasText("# heading") || !tt.HasText(tx.FilePreviewStatusKeys(2)) || !tt.HasText(tx.FilePreviewEnvTracked()) {
		t.Fatalf("texts = %v", tt.Texts())
	}
	state.Reveal[1] = true
	tt.Frame()
	if !tt.HasText("env-private") || !tt.HasText("# comment-private") {
		t.Fatalf("reveal = %v", tt.Texts())
	}
	state.RevealAll = false
	clear(state.Reveal)
	tt.Frame()
	if tt.HasText("env-private") {
		t.Fatal("mask failed")
	}
}

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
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

func TestConfigJSONCOrderAndSensitivity(t *testing.T) {
	d := configTestParse(t, `{// comment
 "z": 12345678901234567890, "api_key":"private", "a":[true,null,{"password":"hidden"}],
 }`, "settings.jsonc")
	if d.Format != "JSON" || len(d.Root) != 3 || d.Root[0].Key != "z" || d.Root[2].Key != "a" || d.Root[0].Value != "12345678901234567890" || !d.HasSensitive || d.KeyCount != 7 {
		t.Fatalf("data = %+v", d)
	}
	if !d.Root[1].Sensitive || !d.Root[2].Children[2].Children[0].Sensitive {
		t.Fatal("missing sensitive flags")
	}
	if d.Root[2].Children[1].Kind != "null" {
		t.Fatal("null kind")
	}
	long := strings.Repeat("界", 200)
	d = configTestParse(t, `{"value":"`+long+`"}`, "a.json")
	if d.Root[0].Value != long || len([]rune(configDisplayValue(long))) != 161 {
		t.Fatal("scalar storage or shortening")
	}
	if parseConfigPreview(`{} {}`, "a.json").Err == "" {
		t.Fatal("accepted trailing document")
	}
}

func TestConfigYAMLOrderAliasesAndTypes(t *testing.T) {
	d := configTestParse(t, "z: 2\na: &value\n  token: secret\ncopy: *value\nwhen: 2026-11-16\n", "a.yaml")
	if d.Format != "YAML" || d.Root[0].Key != "z" || d.Root[1].Key != "a" || d.Root[3].Kind != "date" || !d.Root[2].Children[0].Sensitive {
		t.Fatalf("data = %+v", d)
	}
	if parseConfigPreview("a: &a [*a]", "a.yaml").Err == "" {
		t.Fatal("accepted cyclic alias")
	}
	if parseConfigPreview("a: 1\n---\nb: 2", "a.yaml").Err == "" {
		t.Fatal("accepted multiple documents")
	}
}

func TestConfigTOML(t *testing.T) {
	d := configTestParse(t, "z = 3\na = true\nwhen = 2026-11-16T12:00:00Z\n[auth]\nvalue = 'secret'\n", "a.toml")
	if d.Format != "TOML" || d.Root[0].Key != "a" || d.Root[1].Key != "auth" || !d.Root[1].Children[0].Sensitive || d.Root[2].Kind != "date" {
		t.Fatalf("data = %+v", d)
	}
}

const configTestXML = `<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>name</key><string>Kong</string><key>items</key><array><integer>42</integer><real>1.5</real><true/><false/><date>2026-11-16T00:00:00Z</date><data>YWJj</data></array><key>password</key><string>secret</string></dict></plist>`

func TestConfigXMLPlist(t *testing.T) {
	d := configTestParse(t, configTestXML, "a.plist")
	if d.Format != "PLIST" || d.KeyCount != 9 || d.Root[0].Value != "Kong" || !d.Root[2].Sensitive {
		t.Fatalf("data = %+v", d)
	}
	for i, kind := range []string{"number", "number", "bool", "bool", "date", "data"} {
		if d.Root[1].Children[i].Kind != kind {
			t.Fatalf("item %d = %+v", i, d.Root[1].Children[i])
		}
	}
	path := filepath.Join(t.TempDir(), "a.plist")
	if err := os.WriteFile(path, []byte(configTestXML), 0600); err != nil {
		t.Fatal(err)
	}
	if got := loadPlistPreview(path); got.Err != "" || got.KeyCount != 9 {
		t.Fatalf("load = %+v", got)
	}
	if parseConfigPreview(`<plist><dict><key>missing</key></dict></plist>`, "a.plist").Err == "" {
		t.Fatal("accepted missing value")
	}
}

func TestConfigBinaryPlist(t *testing.T) {
	if _, err := os.Stat("/usr/bin/plutil"); err != nil {
		t.Skip("plutil unavailable")
	}
	path := filepath.Join(t.TempDir(), "binary.plist")
	if err := os.WriteFile(path, []byte(configTestXML), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/plutil", "-convert", "binary1", "--", path).CombinedOutput(); err != nil {
		t.Fatalf("plutil: %v: %s", err, out)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(before), "bplist00") {
		t.Fatal("fixture not binary")
	}
	d := loadPlistPreview(path)
	if d.Err != "" || d.KeyCount != 9 {
		t.Fatalf("load = %+v", d)
	}
	found := false
	for _, node := range d.Root {
		if node.Key == "name" && node.Value == "Kong" {
			found = true
		}
	}
	if !found {
		t.Fatal("binary plist lost name value")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("loader modified plist")
	}
}

func TestEnvParsingValuesAndComments(t *testing.T) {
	d := parseEnvPreview("# heading\n\nexport API_KEY=\"abc#def\" # private note\nNAME='Kong app'\nPORT=8080 # public note\nTEXT=\"line\\nnext\"\nURL=https://example.test/#fragment")
	if d.KeyCount != 5 || len(d.Entries) != 7 || !d.Entries[0].IsComment || !d.Entries[1].IsComment {
		t.Fatalf("data = %+v", d)
	}
	if e := d.Entries[2]; !e.Sensitive || e.Value != "abc#def" || e.Comment != "# private note" {
		t.Fatalf("entry = %+v", e)
	}
	if d.Entries[3].Value != "Kong app" || d.Entries[4].Comment != "# public note" || d.Entries[5].Value != "line\nnext" || d.Entries[6].Value != "https://example.test/#fragment" {
		t.Fatalf("entries = %+v", d.Entries)
	}
}

func configTestApp() *app { return &app{} }

func TestConfigRenderHeadless(t *testing.T) {
	t.Setenv("CI", "true")
	a := configTestApp()
	d := configTestParse(t, `{"name":"Kong","token":"config-private","nested":{"value":1}}`, "a.json")
	state := &configUIState{}
	tx := locales.In("en")
	tt := testpreview.NewTester(t, func(c *ui.Context) { a.renderConfigPreviewView(c, uiColors(false), tx, "test", "a.json", d, state) }, 800, 500)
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
	tt := testpreview.NewTester(t, func(c *ui.Context) { a.renderEnvPreviewView(c, uiColors(false), tx, "test", d, state, true) }, 900, 500)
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

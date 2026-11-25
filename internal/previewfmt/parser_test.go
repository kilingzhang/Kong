package previewfmt

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

func configTestParse(t *testing.T, text, path string) *ConfigData {
	t.Helper()
	d := ParseConfig(text, path)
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
	if d.Root[0].Value != long || len([]rune(ConfigDisplayValue(long))) != 161 {
		t.Fatal("scalar storage or shortening")
	}
	if ParseConfig(`{} {}`, "a.json").Err == "" {
		t.Fatal("accepted trailing document")
	}
}

func TestConfigYAMLOrderAliasesAndTypes(t *testing.T) {
	d := configTestParse(t, "z: 2\na: &value\n  token: secret\ncopy: *value\nwhen: 2026-11-16\n", "a.yaml")
	if d.Format != "YAML" || d.Root[0].Key != "z" || d.Root[1].Key != "a" || d.Root[3].Kind != "date" || !d.Root[2].Children[0].Sensitive {
		t.Fatalf("data = %+v", d)
	}
	if ParseConfig("a: &a [*a]", "a.yaml").Err == "" {
		t.Fatal("accepted cyclic alias")
	}
	if ParseConfig("a: 1\n---\nb: 2", "a.yaml").Err == "" {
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
	if got := LoadPlist(path); got.Err != "" || got.KeyCount != 9 {
		t.Fatalf("load = %+v", got)
	}
	if ParseConfig(`<plist><dict><key>missing</key></dict></plist>`, "a.plist").Err == "" {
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
	d := LoadPlist(path)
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
		t.Fatalf("missing name node: %+v", d.Root)
	}
}

func TestEnvParsingValuesAndComments(t *testing.T) {
	d := ParseEnv("# heading\n\nexport API_KEY=\"abc#def\" # private note\nNAME='Kong app'\nPORT=8080 # public note\nTEXT=\"line\\nnext\"\nURL=https://example.test/#fragment")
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

func TestJSONLClaudeCodexAndLimits(t *testing.T) {
	data := ParseJSONL(`{"type":"user","timestamp":"2026-11-16T12:34:56Z","message":{"role":"user","content":"Read the file"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Opening it"},{"type":"tool_use","name":"Read","input":{"path":"main.go"}}],"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":3}}}
{"type":"system","message":{"content":"Ready"}}`)
	if len(data.Events) != 3 {
		t.Fatalf("events: %+v", data)
	}
	if ev := data.Events[0]; ev.Kind != "user" || ev.Text != "Read the file" || ev.Time != "12:34:56" || ev.Index != 1 {
		t.Fatalf("user: %+v", ev)
	}
	if ev := data.Events[1]; ev.Kind != "tool" || ev.Title != "Read" || !strings.Contains(ev.Text, "Opening it") || !strings.Contains(ev.Text, "main.go") || ev.Tokens != 18 {
		t.Fatalf("tool: %+v", ev)
	}
	if data.Events[2].Kind != "system" {
		t.Fatalf("system: %+v", data.Events[2])
	}

	codex := ParseJSONL(`{"type":"response_item","timestamp":1700000000000,"payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Done"}]}}
{"type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"pwd\"}"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":20,"output_tokens":8,"cached_input_tokens":4}}}}
{"type":"event_msg","payload":{"type":"user_message","message":"Continue"}}`)
	if len(codex.Events) != 4 || codex.Events[0].Kind != "assistant" || codex.Events[1].Title != "exec_command" || codex.Events[2].Tokens != 32 || codex.Events[3].Text != "Continue" {
		t.Fatalf("codex: %+v", codex.Events)
	}

	if got := ParseJSONL(strings.Repeat("{}\n", 2000)); got.Truncated || len(got.Events) != 2000 {
		t.Fatalf("exact limit: %+v", got)
	}
	if got := ParseJSONL(strings.Repeat("invalid\n", 2000) + "{}\n"); !got.Truncated || len(got.Events) != 0 {
		t.Fatalf("non-empty limit: %+v", got)
	}
	if got := ParseJSONL(`{"content":"` + strings.Repeat("x", 70*1024) + `"}`); len(got.Events) != 1 {
		t.Fatal("large valid record skipped")
	}
}

func notebookTestJSON(t *testing.T, value any) string {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func notebookTestImage(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

func TestNotebookParseCellsOutputsAndLimits(t *testing.T) {
	text := notebookTestJSON(t, map[string]any{
		"nbformat": 4, "metadata": map[string]any{"kernelspec": map[string]any{"language": "python", "display_name": "Python 3"}},
		"cells": []any{
			map[string]any{"cell_type": "markdown", "source": []string{"# Analysis\n", "Hello"}},
			map[string]any{"cell_type": "code", "source": "print(42)", "outputs": []any{
				map[string]any{"output_type": "stream", "text": []string{"4", "2\n"}},
				map[string]any{"output_type": "execute_result", "data": map[string]any{"text/plain": []string{"42"}}},
				map[string]any{"output_type": "display_data", "data": map[string]any{"image/png": notebookTestImage(t)}},
				map[string]any{"output_type": "error", "ename": "ValueError", "evalue": "bad", "traceback": []string{"Traceback", "ValueError: bad"}},
				map[string]any{"output_type": "display_data", "data": map[string]any{"text/html": "<b>inert</b>"}},
			}},
			map[string]any{"cell_type": "raw", "source": "Raw content"},
		},
	})
	data := ParseNotebook(text)
	if data == nil || len(data.Cells) != 3 || data.Language != "python" || data.Title != "Python 3" || data.Truncated {
		t.Fatalf("notebook: %+v", data)
	}
	outputs := data.Cells[1].Outputs
	if len(outputs) != 5 || outputs[0].Text != "42\n" || outputs[1].Text != "42" || outputs[2].Image == nil || !outputs[3].Error {
		t.Fatalf("outputs: %+v", outputs)
	}
	if w, h := ui.ImageSize(outputs[2].Image); w != 2 || h != 2 {
		t.Fatalf("image: %v × %v", w, h)
	}
	for _, s := range []string{"invalid", "null", `{"nbformat":3,"cells":[]}`} {
		if ParseNotebook(s) != nil {
			t.Fatalf("accepted %q", s)
		}
	}
	data = ParseNotebook(notebookTestJSON(t, map[string]any{"nbformat": 4, "cells": []any{map[string]any{"cell_type": "raw", "source": strings.Repeat("中", 30000)}}}))
	if !data.Truncated || len(data.Cells[0].Source) > NotebookMaxText || !utf8.ValidString(data.Cells[0].Source) {
		t.Fatal("text limit broke UTF-8 or exceeded budget")
	}
}

func sqliteTestDB(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat("/usr/bin/sqlite3"); err != nil {
		t.Skip("/usr/bin/sqlite3 unavailable")
	}
	path := filepath.Join(t.TempDir(), "preview.db")
	script := `CREATE TABLE "a empty" (id INTEGER, label TEXT);
CREATE TABLE "b weird""name" (id INTEGER PRIMARY KEY, label TEXT, missing TEXT, blank TEXT);
INSERT INTO "b weird""name" VALUES (1, 'Ada', NULL, '');
WITH RECURSIVE n(x) AS (VALUES(2) UNION ALL SELECT x+1 FROM n WHERE x<30) INSERT INTO "b weird""name" SELECT x, 'row', NULL, '' FROM n;
CREATE TABLE "c final" (value TEXT);
INSERT INTO "c final" VALUES ('last');`
	if out, err := exec.Command("/usr/bin/sqlite3", path, script).CombinedOutput(); err != nil {
		t.Fatalf("create DB: %v: %s", err, out)
	}
	return path
}

func TestSQLiteLoadPreviewErrorsAndLimits(t *testing.T) {
	path := sqliteTestDB(t)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data := LoadSQLite(context.Background(), path, nil)
	if data.Err != "" || len(data.Tables) != 3 {
		t.Fatalf("tables = %+v", data)
	}
	if table := data.Tables[1]; table.Name != `b weird"name` || table.RowCount != 30 || len(table.Rows) != 20 {
		t.Fatalf("table = %+v", table)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("read-only load changed database bytes")
	}
	if got := SQLiteCell(strings.Repeat("界", 500)); utf8.RuneCountInString(got) != 400 {
		t.Fatalf("cell length = %d", utf8.RuneCountInString(got))
	}
	if SQLiteDisplay("") != `""` || SQLiteDisplay("a\nb") != `a\nb` {
		t.Fatal("cell escaping failed")
	}

	var script strings.Builder
	for i := 0; i < 15; i++ {
		fmt.Fprintf(&script, "CREATE TABLE extra_%d (id INTEGER);\n", i)
	}
	if out, err := exec.Command("/usr/bin/sqlite3", path, script.String()).CombinedOutput(); err != nil {
		t.Fatalf("create tables: %v: %s", err, out)
	}
	if limited := LoadSQLite(context.Background(), path, nil); limited.Err != "" || len(limited.Tables) != 12 {
		t.Fatalf("limited database = %+v", limited)
	}
}

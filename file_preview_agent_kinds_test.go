package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
	"kong/locales"
)

func agentKindsWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAgentPreviewKindsHeadless(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	open := func(path string) *filePreviewPane {
		a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: path})
		tt.Frame()
		blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
		if blk == nil {
			t.Fatal("missing preview block")
		}
		return a.paneMaps.filePreviews[blk.ID]
	}

	jsonlPath := filepath.Join(proj.RootPath, "trail.jsonl")
	agentKindsWrite(t, jsonlPath, strings.Join([]string{
		`{"type":"user","message":{"role":"user","content":"Fix the bug"},"timestamp":"2026-01-01T10:00:00Z"}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Checking"},{"type":"tool_use","name":"Read","input":{"path":"main.go"}}]},"timestamp":"2026-01-01T10:00:01Z"}`,
		`{"type":"system","message":{"role":"system","content":"done"},"usage":{"input_tokens":120,"output_tokens":30}}`,
	}, "\n"))
	fp := open(jsonlPath)
	if fp.kind != fileKindJSONL || fp.richView.jsonlData == nil || len(fp.richView.jsonlData.Events) != 3 {
		t.Fatalf("JSONL state = kind %d data %+v", fp.kind, fp.richView.jsonlData)
	}
	if !tt.HasText("Fix the bug") || !tt.HasText("Read") || !tt.HasText("JSONL") {
		t.Fatalf("JSONL view texts = %v", tt.Texts())
	}

	notebookPath := filepath.Join(proj.RootPath, "demo.ipynb")
	agentKindsWrite(t, notebookPath, `{"nbformat":4,"nbformat_minor":5,"metadata":{"kernelspec":{"language":"python","display_name":"Python 3"}},"cells":[{"cell_type":"markdown","source":["# Notebook title\n","Some prose."]},{"cell_type":"code","source":["print(2 + 2)"],"outputs":[{"output_type":"stream","name":"stdout","text":["4\n"]}]}]}`)
	fp = open(notebookPath)
	if fp.kind != fileKindNotebook || fp.richView.notebookData == nil || len(fp.richView.notebookData.Cells) != 2 {
		t.Fatalf("notebook state = kind %d data %+v", fp.kind, fp.richView.notebookData)
	}
	if !tt.HasText("Notebook title") || !tt.HasText("print(2 + 2)") || !tt.HasText("IPYNB") {
		t.Fatalf("notebook view texts = %v", tt.Texts())
	}

	patchPath := filepath.Join(proj.RootPath, "changes.patch")
	agentKindsWrite(t, patchPath, "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1,2 +1,3 @@\n package main\n+// hello\n \ndiff --git a/new.txt b/new.txt\nnew file mode 100644\n--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1 @@\n+fresh\n")
	fp = open(patchPath)
	if fp.kind != fileKindPatch || fp.richView.patchData == nil || len(fp.richView.patchData.Files) != 2 {
		t.Fatalf("patch state = kind %d data %+v", fp.kind, fp.richView.patchData)
	}
	if !tt.HasText("main.go") || !tt.HasText("new.txt") {
		t.Fatalf("patch view texts = %v", tt.Texts())
	}

	dbPath := filepath.Join(proj.RootPath, "data.db")
	cmd := exec.Command("/usr/bin/sqlite3", dbPath, "CREATE TABLE users(id integer primary key, name text); INSERT INTO users(name) VALUES('Ada'),('Cara');")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create sqlite: %v (%s)", err, out)
	}
	fp = open(dbPath)
	if fp.kind != fileKindSQLite || fp.richView.sqliteData == nil || len(fp.richView.sqliteData.Tables) != 1 {
		t.Fatalf("sqlite state = kind %d data %+v", fp.kind, fp.richView.sqliteData)
	}
	if !tt.HasText("users") || !tt.HasText("SQLITE") {
		t.Fatalf("sqlite view texts = %v", tt.Texts())
	}

	configPath := filepath.Join(proj.RootPath, "mcp.json")
	agentKindsWrite(t, configPath, `{"mcpServers":{"kong":{"command":"node","args":["server.js"]}},"apiKey":"supersecret"}`)
	fp = open(configPath)
	if fp.kind != fileKindConfig || fp.richView.configData == nil || !fp.richView.configData.HasSensitive {
		t.Fatalf("config state = kind %d data %+v", fp.kind, fp.richView.configData)
	}
	if tt.HasText("supersecret") {
		t.Fatalf("config secret shown before reveal: %v", tt.Texts())
	}
	if !tt.HasText("JSON") || !tt.HasText("mcpServers") {
		t.Fatalf("config view texts = %v", tt.Texts())
	}
	click(t, tt, a.msg().FilePreviewConfigReveal())
	tt.Frame()
	if !tt.HasText("supersecret") {
		t.Fatalf("config secret not revealed: %v", tt.Texts())
	}

	envPath := filepath.Join(proj.RootPath, ".env")
	agentKindsWrite(t, envPath, "NODE_ENV=production\nOPENAI_API_KEY=sk-secret\n# comment\n")
	fp = open(envPath)
	if fp.kind != fileKindEnv || fp.richView.envData == nil || fp.richView.envData.KeyCount != 2 {
		t.Fatalf("env state = kind %d data %+v", fp.kind, fp.richView.envData)
	}
	if tt.HasText("sk-secret") {
		t.Fatalf("env secret shown before reveal: %v", tt.Texts())
	}
	if !tt.HasText("ENV") || !tt.HasText(a.msg().FilePreviewEnvUntracked()) {
		t.Fatalf("env view texts = %v", tt.Texts())
	}
	click(t, tt, a.msg().FilePreviewConfigReveal())
	tt.Frame()
	if !tt.HasText("sk-secret") {
		t.Fatalf("env secret not revealed: %v", tt.Texts())
	}

	plistPath := filepath.Join(proj.RootPath, "Info.plist")
	agentKindsWrite(t, plistPath, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>CFBundleName</key><string>Kong</string><key>Build</key><integer>42</integer></dict></plist>`)
	fp = open(plistPath)
	if fp.kind != fileKindConfig || fp.richView.configData == nil || fp.richView.configData.Format == "" {
		t.Fatalf("plist state = kind %d data %+v", fp.kind, fp.richView.configData)
	}
	if !tt.HasText("CFBundleName") || !tt.HasText("Kong") {
		t.Fatalf("plist view texts = %v", tt.Texts())
	}

	// Structured previews keep a source mode, except binary SQLite and env.
	for _, path := range []string{jsonlPath, notebookPath, patchPath, configPath} {
		fp = open(path)
		if !fp.supportsPreviewMode() {
			t.Fatalf("%s should support preview and source modes", filepath.Base(path))
		}
		click(t, tt, a.msg().FilePreviewModeSource())
		tt.Frame()
		if fp.previewModeActive() || fp.edState.Buffer == nil {
			t.Fatalf("%s source mode did not activate", filepath.Base(path))
		}
		click(t, tt, a.msg().FilePreviewModeRendered())
		tt.Frame()
		if !fp.previewModeActive() {
			t.Fatalf("%s preview mode did not restore", filepath.Base(path))
		}
	}
	fp = open(dbPath)
	if fp.supportsPreviewMode() {
		t.Fatal("SQLite should not offer a source mode")
	}
	fp = open(envPath)
	if fp.supportsPreviewMode() {
		t.Fatal("ENV should not offer a source mode")
	}

	// Token estimate and copy-as-context are available on text previews.
	if !strings.Contains(strings.Join(tt.Texts(), " "), "tokens") {
		t.Fatalf("token footer missing: %v", tt.Texts())
	}
}

func TestAgentPreviewKindsSnapshots(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	save := func(name string, tt *testpreview.Tester) {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "zh-Hans")
	tt := testpreview.NewTester(t, a.view, 1280, 820)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID
	open := func(path string) {
		a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: path})
		tt.Frame()
	}

	jsonlPath := filepath.Join(proj.RootPath, "trail.jsonl")
	agentKindsWrite(t, jsonlPath, strings.Join([]string{
		`{"type":"user","message":{"role":"user","content":"检查一下登录流程为什么会偶发失败"},"timestamp":"2026-01-01T10:00:00Z"}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"先看会话恢复与鉴权调用。"},{"type":"tool_use","name":"Read","input":{"path":"internal/auth/session.go"}}]},"timestamp":"2026-01-01T10:00:01Z","usage":{"input_tokens":1200,"output_tokens":180}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./internal/auth"}}]},"timestamp":"2026-01-01T10:00:04Z"}`,
		`{"type":"system","message":{"role":"system","content":"修复完成，测试通过。"},"timestamp":"2026-01-01T10:00:09Z"}`,
	}, "\n"))
	open(jsonlPath)
	save("agent-jsonl-light", tt)
	jsonlBlk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if fp := a.paneMaps.filePreviews[jsonlBlk.ID]; fp != nil && fp.richView.jsonlData != nil && len(fp.richView.jsonlData.Events) > 1 {
		fp.richView.jsonlUI.Expanded[fp.richView.jsonlData.Events[1].Index] = true
		tt.Frame()
		save("agent-jsonl-expanded-light", tt)
	}

	notebookPath := filepath.Join(proj.RootPath, "analysis.ipynb")
	var chartBuf bytes.Buffer
	chart := image.NewRGBA(image.Rect(0, 0, 240, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 240; x++ {
			chart.SetRGBA(x, y, color.RGBA{R: uint8(60 + x/3), G: uint8(90 + y/4), B: uint8(150 + x/8), A: 255})
		}
	}
	if err := png.Encode(&chartBuf, chart); err != nil {
		t.Fatal(err)
	}
	chartB64 := base64.StdEncoding.EncodeToString(chartBuf.Bytes())
	notebookJSON := fmt.Sprintf(`{"nbformat":4,"nbformat_minor":5,"metadata":{"kernelspec":{"language":"python","display_name":"Python 3"}},"cells":[{"cell_type":"markdown","source":["# 登录失败分析\n","统计最近一周的失败分布。"]},{"cell_type":"code","source":["import pandas as pd\n","df = pd.read_csv('failures.csv')\n","df.groupby('reason').size()"],"outputs":[{"output_type":"execute_result","data":{"text/plain":["timeout    12\n","token       4\n","dtype: int64"]}}]},{"cell_type":"code","source":["plot_failures(df)"],"outputs":[{"output_type":"display_data","data":{"image/png":%q}}]}]}`, chartB64)
	agentKindsWrite(t, notebookPath, notebookJSON)
	open(notebookPath)
	save("agent-notebook-light", tt)

	patchPath := filepath.Join(proj.RootPath, "fix.patch")
	agentKindsWrite(t, patchPath, "diff --git a/internal/auth/session.go b/internal/auth/session.go\n--- a/internal/auth/session.go\n+++ b/internal/auth/session.go\n@@ -12,7 +12,8 @@ func Restore(id string) error {\n \tif id == \"\" {\n-\t\treturn errEmptyID\n+\t\treturn fmt.Errorf(\"session: empty id\")\n \t}\n+\tdefer trace.Span(id)()\n \treturn load(id)\ndiff --git a/internal/auth/session_test.go b/internal/auth/session_test.go\n--- a/internal/auth/session_test.go\n+++ b/internal/auth/session_test.go\n@@ -30,3 +30,4 @@ func TestRestore(t *testing.T) {\n \tif err == nil {\n \t\tt.Fatal(\"want error\")\n \t}\n+\tt.Log(\"ok\")\n")
	open(patchPath)
	save("agent-patch-light", tt)

	dbPath := filepath.Join(proj.RootPath, "failures.db")
	cmd := exec.Command("/usr/bin/sqlite3", dbPath, "CREATE TABLE failures(id integer primary key, reason text, count integer); INSERT INTO failures(reason,count) VALUES('timeout',12),('token',4),('network',2);")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create sqlite: %v (%s)", err, out)
	}
	open(dbPath)
	save("agent-sqlite-light", tt)

	configPath := filepath.Join(proj.RootPath, "mcp.json")
	agentKindsWrite(t, configPath, `{"mcpServers":{"kong":{"command":"node","args":["server.js"],"env":{"API_KEY":"sk-live-secret"}}},"theme":"dark","version":"1.0.0"}`)
	open(configPath)
	save("agent-config-light", tt)
	configBlk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if fp := a.paneMaps.filePreviews[configBlk.ID]; fp != nil && fp.richView.configData != nil {
		fp.richView.configUI = configUIState{Expanded: map[string]bool{}}
		expandConfigNodes(fp.richView.configData.Root, "", 0, fp.richView.configUI.Expanded)
		tt.Frame()
		save("agent-config-expanded-light", tt)
		fp.richView.configUI.Reveal = true
		tt.Frame()
		save("agent-config-revealed-light", tt)
	}

	envPath := filepath.Join(proj.RootPath, ".env")
	agentKindsWrite(t, envPath, "NODE_ENV=production\nOPENAI_API_KEY=sk-live-secret\nDATABASE_URL=postgres://localhost/kong\n# local overrides\n")
	open(envPath)
	save("agent-env-light", tt)

	plistPath := filepath.Join(proj.RootPath, "entitlements.plist")
	agentKindsWrite(t, plistPath, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>com.apple.security.app-sandbox</key><true/><key>com.apple.security.network.client</key><true/></dict></plist>`)
	open(plistPath)
	save("agent-plist-light", tt)

	gitDir := filepath.Join(proj.RootPath, "git-sample")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitTestRepo(t, gitDir)
	gitNote := filepath.Join(gitDir, "note.md")
	agentKindsWrite(t, gitNote, "# Session notes\n\nFirst version.\n")
	gitRun := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", gitDir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	gitRun("add", "note.md")
	gitRun("commit", "-m", "Add session notes")
	agentKindsWrite(t, gitNote, "# Session notes\n\nFirst version.\n\nSecond version.\n")
	open(gitNote)
	gitBlk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if fp := a.paneMaps.filePreviews[gitBlk.ID]; fp == nil || fp.git.Status != "M" {
		t.Fatalf("git state = %+v", fp)
	}
	save("agent-git-chip-light", tt)

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	open(jsonlPath)
	save("agent-jsonl-dark", tt)
	open(notebookPath)
	save("agent-notebook-dark", tt)
	open(patchPath)
	save("agent-patch-dark", tt)
	open(dbPath)
	save("agent-sqlite-dark", tt)
	open(configPath)
	save("agent-config-dark", tt)
	open(envPath)
	save("agent-env-dark", tt)
	open(plistPath)
	save("agent-plist-dark", tt)
	open(gitNote)
	save("agent-git-chip-dark", tt)
}

func expandConfigNodes(nodes []configNode, parent string, depth int, expanded map[string]bool) {
	for i, n := range nodes {
		path := parent + "/" + strconv.Itoa(i) + ":" + n.Key
		expanded[path] = true
		expandConfigNodes(n.Children, path, depth+1, expanded)
	}
}

func TestJSONLParserToolResultError(t *testing.T) {
	line := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./internal/auth"}},{"type":"tool_result","content":"FAIL: TestRestore","is_error":true}]},"timestamp":"2026-01-01T10:00:04Z"}`
	d := parseJSONLPreview(line)
	if d == nil || len(d.Events) != 1 {
		t.Fatalf("events = %+v", d)
	}
	if d.Events[0].Kind != "error" {
		t.Fatalf("kind = %q event = %+v", d.Events[0].Kind, d.Events[0])
	}
}

func TestAgentPreviewPluralLabels(t *testing.T) {
	en := locales.In("en")
	if got := en.FilePreviewStatusTables(1); got != "1 table" {
		t.Fatalf("one table = %q", got)
	}
	if got := en.FilePreviewStatusTables(2); got != "2 tables" {
		t.Fatalf("two tables = %q", got)
	}
	if got := en.FilePreviewJSONLEvents(1); got != "1 event" {
		t.Fatalf("one event = %q", got)
	}
	if got := en.FilePreviewAgentContextSummary(1, "2.3k"); got != "1 file · ~2.3k tokens" {
		t.Fatalf("one file summary = %q", got)
	}
}

//go:build !ios && !android

package agentinspect

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/creation"
	"kong/internal/kongdb"
)

func TestConfigSnapshotAndPreferenceValues(t *testing.T) {
	stateDir := t.TempDir()
	root := filepath.Join(stateDir, "creation")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	snapshot := `{
  "v": 1,
  "generated_at": "2026-11-17T00:00:00Z",
  "compact": {"v": 1, "categories": []},
  "settings": [
    {"key": "interface.language", "category": "interface", "title": "Language", "summary": "Interface language.", "type": "enum", "apply": "live", "risk": "safe", "reversible": true, "keywords": ["locale"]},
    {"key": "developer.enabled", "category": "logs", "title": "Diagnostic logging", "summary": "Collect diagnostics.", "type": "bool", "apply": "live", "risk": "sensitive", "reversible": true}
  ]
}`
	if err := os.WriteFile(filepath.Join(root, "config-meta.json"), []byte(snapshot), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.PutConfigJSON("mesh_profile", 1, "host-1", 1000, map[string]any{
		"interface": map[string]any{"language": "zh-Hans"},
		"developer": map[string]any{"enabled": true},
	}); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()

	loaded, err := loadConfigSnapshot(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	setting, ok := findConfigSetting(loaded, "developer.enabled")
	if !ok || setting.Category != "logs" {
		t.Fatalf("unexpected setting: %+v ok=%v", setting, ok)
	}
	values, err := loadPreferenceValues(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if values["interface.language"] != "zh-Hans" || values["developer.enabled"] != true {
		t.Fatalf("unexpected flattened values: %+v", values)
	}
}

func TestConfigSnapshotMissingIsExplained(t *testing.T) {
	_, err := loadConfigSnapshot(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "launch Kong once") {
		t.Fatalf("expected a launch hint, got %v", err)
	}
}

func TestLogTailGzipAndRedaction(t *testing.T) {
	stateDir := t.TempDir()
	diagnostics := filepath.Join(stateDir, "diagnostics")
	if err := os.MkdirAll(diagnostics, 0700); err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(diagnostics, "client.log")
	lines := []string{
		`{"ts":"2026-11-17T00:00:00Z","event":"started"}`,
		fmt.Sprintf(`{"ts":"2026-11-17T00:00:01Z","event":"error","error":"failed to read %s with token=abcdef"}`, filepath.Join(home, "Kong")),
	}
	if err := os.WriteFile(active, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	rotated := filepath.Join(diagnostics, "client.log-1.log.gz")
	f, err := os.Create(rotated)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	if _, err := gz.Write([]byte(`{"event":"rotated"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	got := tailSource(stateDir, "client", 10)
	if len(got) != 3 || !strings.Contains(strings.Join(got, "\n"), "rotated") {
		t.Fatalf("unexpected tail: %v", got)
	}
	redacted := redactedLines(got)
	joined := strings.Join(redacted, "\n")
	if strings.Contains(joined, "/Users/example") || strings.Contains(joined, "abcdef") {
		t.Fatalf("tail leaked sensitive text: %s", joined)
	}
	if !strings.Contains(joined, "~/Kong") {
		t.Fatalf("expected home path shortened: %s", joined)
	}
}

func TestLogFilesAndListMetadata(t *testing.T) {
	stateDir := t.TempDir()
	for _, dir := range []string{"diagnostics", "diagnostics/builds", "servers"} {
		if err := os.MkdirAll(filepath.Join(stateDir, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{
		"diagnostics/client.log",
		"diagnostics/builds/b-1.log",
		"servers/abc.log",
	} {
		if err := os.WriteFile(filepath.Join(stateDir, path), []byte("line\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	files := logFilesForSource(stateDir, "all")
	if len(files) != 3 {
		t.Fatalf("expected 3 log files, got %+v", files)
	}
	summaries := logFileSummaries(stateDir, files)
	for _, summary := range summaries {
		if strings.HasPrefix(summary["file"].(string), "/") {
			t.Fatalf("log summary leaked an absolute path: %+v", summary)
		}
	}
}

func TestStoreDecodeAndFilter(t *testing.T) {
	stateDir := t.TempDir()
	db, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.SaveAgentStore(kongdb.AgentStoreState{
		Meta: kongdb.AgentStoreMeta{Revision: 7},
		Projects: []kongdb.ProjectRow{
			{ID: "p1", Name: "Kong", RootPath: "/Users/example/Kong", DataJSON: `{"id":"p1","name":"Kong","root_path":"/Users/example/Kong","created_at":1,"updated_at":2}`, UpdatedAtMs: 2},
		},
		Sessions: []kongdb.SessionRow{
			{ID: "s1", ProjectID: "p1", Provider: "claude", Status: "idle", DataJSON: `{"id":"s1","project_id":"p1","title":"Fix the login","user_selection":{"driver":"claude","model":"claude-sonnet-4-6","effort":"high"},"runtime_mode":"workspace-write","provider_threads":[{"ref":"pt-1","driver":"claude","thread_id":"thr-v2-1"}],"active_thread_ref":"pt-1","status":"idle","updated_at":2}`, UpdatedAtMs: 2},
			{ID: "s2", ProjectID: "p1", Provider: "codex", Status: "archived", Archived: true, DataJSON: `{"id":"s2","project_id":"p1","title":"Archived","status":"archived","archived_at":3,"updated_at":3}`, UpdatedAtMs: 3},
		},
		UpdatedAtMs: 3,
	}); err != nil {
		t.Fatal(err)
	}
	var decoded storeSession
	rawV2 := `{"id":"s1","project_id":"p1","user_selection":{"driver":"claude","model":"claude-sonnet-4-6","effort":"high"},"runtime_mode":"workspace-write","provider_threads":[{"ref":"pt-1","driver":"claude","thread_id":"thr-v2-1"}],"active_thread_ref":"pt-1"}`
	if err := json.Unmarshal([]byte(rawV2), &decoded); err != nil {
		t.Fatal(err)
	}
	normalizeDecodedSession(&decoded, "claude")
	if decoded.ThreadID != "thr-v2-1" || decoded.Model != "claude-sonnet-4-6" || decoded.ReasoningEffort != "high" || decoded.SandboxMode != "workspace-write" || decoded.Engine != "claude" {
		t.Fatalf("Schema v2 session fields not normalized: %+v", decoded)
	}
	if err := runStore([]string{"--state-dir", stateDir, "--kind", "sessions", "--engine", "claude"}); err != nil {
		t.Fatalf("runStore: %v", err)
	}
}

func TestRedactValueHandlesStructs(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	redacted := redactValue(creation.ResolvedToolchain{Dir: filepath.Join(home, "Kong", "toolchain"), Ready: true})
	m, ok := redacted.(map[string]any)
	if !ok {
		t.Fatalf("expected a JSON-shaped map, got %T", redacted)
	}
	if dir, _ := m["dir"].(string); strings.Contains(dir, home) {
		t.Fatalf("toolchain path leaked: %+v", m)
	}
}

func TestErrorLogEntryIgnoresTestFailures(t *testing.T) {
	if _, ok := errorLogEntry("server", "--- FAIL: TestThing/error0.99 (0.00s)"); ok {
		t.Fatal("test failure line should not be treated as an app error")
	}
	if entry, ok := errorLogEntry("client", `{"ts":"2026-11-17T00:00:00Z","event":"error","error":"failed to connect"}`); !ok || entry["error"] != "failed to connect" {
		t.Fatalf("expected structured error entry, got %+v ok=%v", entry, ok)
	}
	if _, ok := errorLogEntry("server", "panic: runtime error: index out of range"); !ok {
		t.Fatal("panic line should be an error")
	}
}

func TestRunRejectsUnknownSubject(t *testing.T) {
	err := Run(context.Background(), []string{"not-a-subject"})
	if !errors.Is(err, ErrUsage) {
		t.Fatalf("Run unknown subject = %v, want ErrUsage", err)
	}
}

func TestReadJSONBoundedRejectsOversize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.json")
	if err := os.WriteFile(path, []byte(`{"a":"`+strings.Repeat("x", 64)+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	var dst map[string]any
	if err := readJSONBounded(path, 16, &dst); err == nil {
		t.Fatal("expected an oversize error")
	}
}

func TestConfigCategoryHonorsLimit(t *testing.T) {
	stateDir := t.TempDir()
	root := filepath.Join(stateDir, "creation")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	snapshot := `{
  "v": 1,
  "generated_at": "2026-11-17T00:00:00Z",
  "compact": {"v": 1, "categories": []},
  "settings": [
    {"key": "interface.language", "category": "interface", "title": "Language", "summary": "Interface language.", "type": "enum", "apply": "live", "risk": "safe", "reversible": true},
    {"key": "interface.theme", "category": "interface", "title": "Theme", "summary": "Interface theme.", "type": "enum", "apply": "live", "risk": "safe", "reversible": true},
    {"key": "interface.density", "category": "interface", "title": "Density", "summary": "Interface density.", "type": "enum", "apply": "live", "risk": "safe", "reversible": true}
  ]
}`
	if err := os.WriteFile(filepath.Join(root, "config-meta.json"), []byte(snapshot), 0600); err != nil {
		t.Fatal(err)
	}

	out, err := captureStdout(t, func() error {
		return runConfig([]string{"--state-dir", stateDir, "--category", "interface", "--limit", "2"})
	})
	if err != nil {
		t.Fatalf("runConfig category: %v", err)
	}
	var got struct {
		Count    int             `json:"count"`
		Total    int             `json:"total"`
		Limit    int             `json:"limit"`
		Settings []configSetting `json:"settings"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal category output: %v\nraw=%s", err, out)
	}
	if got.Count != 2 || got.Total != 3 || got.Limit != 2 || len(got.Settings) != 2 {
		t.Fatalf("category limit not applied: count=%d total=%d limit=%d settings=%d", got.Count, got.Total, got.Limit, len(got.Settings))
	}
}

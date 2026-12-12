package mcpapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnapshotRoundTrip(t *testing.T) {
	dir := t.TempDir()
	snap := Snapshot{
		Server: "weather", Tool: "get_weather", ResourceURI: "ui://weather/dashboard",
		Title: "Weather", CSP: &CSP{ConnectDomains: []string{"https://api.weather.test"}},
		Permissions: &Permissions{ClipboardWrite: true},
		ToolInput:   json.RawMessage(`{"city":"Oslo"}`),
		ToolResult:  json.RawMessage(`{"content":[{"type":"text","text":"Sunny"}]}`),
		HTML:        "<!doctype html><html><body>sun</body></html>",
	}
	if err := WriteSnapshot(dir, "session-1", "item-1", snap); err != nil {
		t.Fatalf("WriteSnapshot: %v", err)
	}
	htmlPath, metaPath := SnapshotPaths(dir, "session-1", "item-1")
	for _, path := range []string{htmlPath, metaPath} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %v, want 0600", path, info.Mode().Perm())
		}
		if !strings.HasPrefix(path, filepath.Join(dir, "mcpapps")) {
			t.Fatalf("%s should live under the state directory", path)
		}
	}
	dirInfo, err := os.Stat(filepath.Dir(htmlPath))
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("snapshot directory mode = %v, %v", dirInfo, err)
	}

	got, ok := ReadSnapshot(dir, "session-1", "item-1")
	if !ok {
		t.Fatal("ReadSnapshot found nothing")
	}
	if got.Server != snap.Server || got.Tool != snap.Tool || got.ResourceURI != snap.ResourceURI {
		t.Fatalf("round trip lost identity: %+v", got)
	}
	if got.HTML != snap.HTML || string(got.ToolInput) != string(snap.ToolInput) || string(got.ToolResult) != string(snap.ToolResult) {
		t.Fatalf("round trip lost content: %+v", got)
	}
	if got.CSP == nil || len(got.CSP.ConnectDomains) != 1 || got.Permissions == nil || !got.Permissions.ClipboardWrite {
		t.Fatalf("round trip lost declarations: %+v", got)
	}
}

func TestSnapshotsAreSessionAndItemScoped(t *testing.T) {
	dir := t.TempDir()
	base := Snapshot{Server: "s", Tool: "t", ResourceURI: "ui://x/y", HTML: "<p>one</p>"}
	if err := WriteSnapshot(dir, "session-1", "item-1", base); err != nil {
		t.Fatal(err)
	}
	other := base
	other.HTML = "<p>two</p>"
	if err := WriteSnapshot(dir, "session-2", "item-1", other); err != nil {
		t.Fatal(err)
	}
	if got, ok := ReadSnapshot(dir, "session-1", "item-1"); !ok || got.HTML != "<p>one</p>" {
		t.Fatalf("session-1 item = %+v, %v", got, ok)
	}
	if got, ok := ReadSnapshot(dir, "session-2", "item-1"); !ok || got.HTML != "<p>two</p>" {
		t.Fatalf("session-2 item = %+v, %v", got, ok)
	}
	if _, ok := ReadSnapshot(dir, "session-3", "item-1"); ok {
		t.Fatal("an unwritten snapshot should report false")
	}
	RemoveSessionSnapshots(dir, "session-1")
	if _, ok := ReadSnapshot(dir, "session-1", "item-1"); ok {
		t.Fatal("session snapshots should be removed")
	}
	if _, ok := ReadSnapshot(dir, "session-2", "item-1"); !ok {
		t.Fatal("removing one session must keep another")
	}
}

func TestWriteSnapshotRejectsInvalidDocuments(t *testing.T) {
	dir := t.TempDir()
	cases := []Snapshot{
		{HTML: ""},
		{HTML: strings.Repeat("x", MaxHTMLBytes+1)},
	}
	for _, snap := range cases {
		if err := WriteSnapshot(dir, "session", "item", snap); err == nil {
			t.Fatalf("expected an error for an invalid document of %d bytes", len(snap.HTML))
		}
	}
	if err := WriteSnapshot("", "session", "item", Snapshot{HTML: "<p>x</p>"}); err == nil {
		t.Fatal("expected an error without a state directory")
	}
}

func TestDocumentHTMLInjectionOrder(t *testing.T) {
	snap := Snapshot{
		HTML: "<!doctype html><html><head><title>app</title></head><body>app</body></html>",
		CSP:  &CSP{ConnectDomains: []string{"https://api.test"}},
	}
	got := snap.DocumentHTML("proof-1")
	cspAt := strings.Index(got, "Content-Security-Policy")
	contentAt := strings.Index(got, "<title>app</title>")
	for name, at := range map[string]int{
		"cookie":    strings.Index(got, "document.cookie"),
		"theme":     strings.Index(got, "color-scheme"),
		"bootstrap": strings.Index(got, "kong-mcp-app-document-check"),
	} {
		if at < 0 || at < cspAt || at > contentAt {
			t.Fatalf("%s bootstrap at %d, want between the CSP (%d) and the app content (%d):\n%s", name, at, cspAt, contentAt, got)
		}
	}
	if strings.Count(got, "<!doctype html>") != 1 {
		t.Fatalf("document should keep one doctype:\n%s", got)
	}
}

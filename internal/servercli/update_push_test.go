//go:build !ios && !android

package servercli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractPlistXMLString(t *testing.T) {
	xmlDoc := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key>
	<string>app.kong</string>
	<key>KongSourceSHA256</key>
	<string>1d18a4a5a1cbe820b36414f18628974b3cb4779d84bfa8dba85c214c6349269d</string>
</dict>
</plist>`
	got := extractPlistXMLString(xmlDoc, "KongSourceSHA256")
	if got != "1d18a4a5a1cbe820b36414f18628974b3cb4779d84bfa8dba85c214c6349269d" {
		t.Fatalf("got %q", got)
	}
	if missing := extractPlistXMLString(xmlDoc, "NonExistent"); missing != "" {
		t.Fatalf("expected empty for missing key, got %q", missing)
	}
}

func TestPackAndSplitMeshBundleArchive(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "Kong.app")
	domain := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	writeFakeApp(t, app, "app.kong", domain)

	arch, err := packMeshBundleArchive(app, "0.2.19", "srcsha123", domain)
	if err != nil {
		t.Fatalf("packMeshBundleArchive: %v", err)
	}
	if len(arch.Data) == 0 {
		t.Fatal("expected non-empty archive")
	}
	parts := splitArchiveParts(arch.Data, 128)
	if len(parts) < 2 {
		t.Fatalf("expected multiple parts, got %d", len(parts))
	}
	var joined bytes.Buffer
	for _, p := range parts {
		joined.Write(p)
	}
	sum := sha256.Sum256(joined.Bytes())
	if hex.EncodeToString(sum[:]) != arch.SHA256 {
		t.Fatalf("reassembled sha mismatch")
	}
}

func TestBuildRemoteMeshInstallScriptQuotesPaths(t *testing.T) {
	script := buildRemoteMeshInstallScript(remoteMeshInstallParams{
		Parts:          []string{"/Users/dev/Library/Application Support/Kong/uploads/p0", "/Users/dev/Library/Application Support/Kong/uploads/p1"},
		ExpectedSHA256: "deadbeef",
		BundleBase:     "Kong.app",
		TargetApp:      "/Applications/Kong.app",
		StateDir:       "/Users/dev/Library/Application Support/Kong",
		ResultPath:     "/tmp/res.json",
		ErrPath:        "/tmp/err.log",
	})
	if !strings.Contains(script, "'/Users/dev/Library/Application Support/Kong/uploads/p0'") {
		t.Fatalf("expected quoted space-containing path in script:\n%s", script)
	}
	if !strings.Contains(script, "trap cleanup EXIT") {
		t.Fatalf("expected cleanup trap in script")
	}
	if !strings.Contains(script, "update install") {
		t.Fatalf("expected update install invocation in script")
	}
	// The push waited already, and the run of this script has two minutes.
	if !strings.Contains(script, " --now ") {
		t.Fatalf("the install on the other computer must not wait again:\n%s", script)
	}
}

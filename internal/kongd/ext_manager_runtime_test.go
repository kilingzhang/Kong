//go:build !ios && !android

package kongd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
)

func TestMaterializeExtensionRuntimeRemovesRetiredShims(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	stateDir := t.TempDir()
	binDir := filepath.Join(stateDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := extShimMarkerPrefix + "artideck"
	preexisting := map[string]string{
		"retired-command":       marker + "\nretired command\n",
		"adeck":                 marker + "\noutdated launcher\n",
		"__kong_artideck_hook":  marker + "\noutdated helper\n",
		"other":                 extShimMarkerPrefix + "other\nforeign plugin\n",
		"retired-command-notes": "#!/bin/sh\necho user owned\n",
	}
	for name, body := range preexisting {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	manager := &ExtensionManager{cfg: daemonctl.Config{StateDir: stateDir}}
	rec := kongrpc.ExtensionRecord{ID: "artideck", GrantedPermissions: []string{kongrpc.ExtPermCLIPath}}
	mf := kongrpc.ExtensionManifest{ID: "artideck", CLI: []kongrpc.ExtensionCLISpec{{
		Name: "artideck", Aliases: []string{"adeck"}, Path: "kong/artideck-wrapper.sh",
	}}}
	if err := manager.materializeExtensionRuntimeLocked("artideck", rec, mf); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(binDir, "retired-command")); !os.IsNotExist(err) {
		t.Fatalf("retired shim still exists, err = %v", err)
	}
	for _, name := range []string{"artideck", "adeck"} {
		raw, err := os.ReadFile(filepath.Join(binDir, name))
		if err != nil || !strings.Contains(string(raw), "KONG_EXT_ID='artideck'") {
			t.Fatalf("declared shim %q was not rewritten, err = %v", name, err)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(binDir, extArtideckHookHelperName)); err != nil || !strings.Contains(string(raw), marker) {
		t.Fatalf("hook helper must be kept, err = %v", err)
	}
	for _, name := range []string{"other", "retired-command-notes"} {
		raw, err := os.ReadFile(filepath.Join(binDir, name))
		if err != nil || string(raw) != preexisting[name] {
			t.Fatalf("%s must be left untouched, err = %v, body = %q", name, err, raw)
		}
	}
}

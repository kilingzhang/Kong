package antigravity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

func TestPrepareAntigravitySpawnSpecSyncsUserMCPConfigOAuthTokensAndPlugins(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	userGemini := filepath.Join(homeDir, ".gemini")
	userMCP := filepath.Join(userGemini, "config", "mcp_config.json")
	userTokens := filepath.Join(userGemini, "antigravity", "mcp_oauth_tokens.json")
	userConfig := filepath.Join(userGemini, "config", "config.json")
	for _, dir := range []string{filepath.Dir(userMCP), filepath.Dir(userTokens)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}

	wantMCP := `{"mcpServers":{"tripo":{"serverUrl":"https://msapi.tripo3d.ai/mcp"}}}`
	if err := os.WriteFile(userMCP, []byte(wantMCP), 0600); err != nil {
		t.Fatal(err)
	}
	wantTokens := `{"https://msapi.tripo3d.ai/mcp":{"client_id":"cid","token":{"access_token":"tok-1","expiry":"2026-12-17T12:00:00Z"}}}`
	if err := os.WriteFile(userTokens, []byte(wantTokens), 0600); err != nil {
		t.Fatal(err)
	}
	userConfigJSON := `{
  "plugins": {
    "tripo-studio-mcp": {"enabled": true},
    "swarm": {"enabled": false}
  },
  "sidecars": {"shouldNotSync": true},
  "userSettings": {"themeMode": "dark"}
}`
	if err := os.WriteFile(userConfig, []byte(userConfigJSON), 0600); err != nil {
		t.Fatal(err)
	}

	stateDir := t.TempDir()
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:       stateDir,
		Version:        "test",
		PurePATHOnly:   false,
		KongCLIHomeDir: homeDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	drv := NewDriver(Options{Service: svc})
	t.Cleanup(func() { _ = drv.Close() })

	// Pre-create a zero-byte mcp_config.json (as agy does when profile existed without link)
	// and a Kong-local plugin toggle to verify replacement and merge preservation.
	profileDir := filepath.Join(stateDir, "providers", "antigravity", "default")
	profileConfigDir := filepath.Join(profileDir, "config")
	if err := os.MkdirAll(profileConfigDir, 0700); err != nil {
		t.Fatal(err)
	}
	dstMCP := filepath.Join(profileConfigDir, "mcp_config.json")
	if err := os.WriteFile(dstMCP, nil, 0600); err != nil {
		t.Fatal(err)
	}
	dstConfig := filepath.Join(profileConfigDir, "config.json")
	if err := os.WriteFile(dstConfig, []byte(`{"plugins":{"kong-local":{"enabled":true},"swarm":{"enabled":true}}}`), 0600); err != nil {
		t.Fatal(err)
	}

	_, cleanupNormal, err := drv.prepareAntigravitySpawnSpecWithSlot("agy", nil, persistedAntigravityAuth{}, t.TempDir(), false, "antigravity-acp")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupNormal()

	gotMCP, err := os.ReadFile(dstMCP)
	if err != nil || string(gotMCP) != wantMCP {
		t.Fatalf("unexpected synced mcp_config.json: %q err=%v", string(gotMCP), err)
	}
	baseTokensPath := filepath.Join(profileDir, "antigravity-acp", "mcp_oauth_tokens.json")
	gotTokens, err := os.ReadFile(baseTokensPath)
	if err != nil || string(gotTokens) != wantTokens {
		t.Fatalf("unexpected synced base mcp_oauth_tokens.json: %q err=%v", string(gotTokens), err)
	}

	rawProfileCfg, err := os.ReadFile(dstConfig)
	if err != nil {
		t.Fatal(err)
	}
	var parsedCfg map[string]any
	if err := json.Unmarshal(rawProfileCfg, &parsedCfg); err != nil {
		t.Fatal(err)
	}
	if _, leaked := parsedCfg["sidecars"]; leaked {
		t.Fatalf("unexpected sidecars leaked into profile config.json: %s", string(rawProfileCfg))
	}
	if _, leaked := parsedCfg["userSettings"]; leaked {
		t.Fatalf("unexpected userSettings leaked into profile config.json: %s", string(rawProfileCfg))
	}
	pluginsMap, _ := parsedCfg["plugins"].(map[string]any)
	tripoEntry, _ := pluginsMap["tripo-studio-mcp"].(map[string]any)
	swarmEntry, _ := pluginsMap["swarm"].(map[string]any)
	localEntry, _ := pluginsMap["kong-local"].(map[string]any)
	if tripoEntry["enabled"] != true || swarmEntry["enabled"] != false || localEntry["enabled"] != true {
		t.Fatalf("unexpected merged plugins map: %+v", pluginsMap)
	}

	// Restricted slot must also receive mcp_oauth_tokens.json.
	_, cleanupRestricted, err := drv.prepareAntigravitySpawnSpecWithSlot("agy", nil, persistedAntigravityAuth{}, t.TempDir(), true, "antigravity-acp-restricted")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupRestricted()

	restrictedTokensPath := filepath.Join(profileDir, "antigravity-acp-restricted", "mcp_oauth_tokens.json")
	gotRestrictedTokens, err := os.ReadFile(restrictedTokensPath)
	if err != nil || string(gotRestrictedTokens) != wantTokens {
		t.Fatalf("unexpected restricted mcp_oauth_tokens.json: %q err=%v", string(gotRestrictedTokens), err)
	}

	// Helper profile must stay isolated from user MCP/OAuth/plugins.
	helperSpec, cleanupHelper, err := drv.prepareAntigravityHelperSpawnSpec("agy", nil, persistedAntigravityAuth{}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupHelper()

	helperRoot := antigravityHelperProfileDir(profileDir)
	for _, isolatedPath := range []string{
		filepath.Join(helperRoot, "config", "mcp_config.json"),
		filepath.Join(helperRoot, "config", "config.json"),
		filepath.Join(helperSpec.ACPDir, "mcp_oauth_tokens.json"),
	} {
		if _, statErr := os.Lstat(isolatedPath); !os.IsNotExist(statErr) {
			t.Fatalf("expected helper path %s to stay absent, lstat err=%v", isolatedPath, statErr)
		}
	}

	// Deleting user mcp_config.json removes any dangling symlink on next reconcile.
	if runtime.GOOS != "windows" {
		if err := os.Remove(userMCP); err != nil {
			t.Fatal(err)
		}
		_, cleanupAfterDelete, err := drv.prepareAntigravitySpawnSpecWithSlot("agy", nil, persistedAntigravityAuth{}, t.TempDir(), false, "antigravity-acp")
		if err != nil {
			t.Fatal(err)
		}
		defer cleanupAfterDelete()
		if _, err := os.Lstat(dstMCP); !os.IsNotExist(err) {
			t.Fatalf("expected dangling symlink %s to be removed, err=%v", dstMCP, err)
		}
	}
}

func TestSyncAntigravityMCPOAuthTokensMergesByExpiryAndModTime(t *testing.T) {
	dir := t.TempDir()
	srcFile := filepath.Join(dir, "src_tokens.json")
	dstFile := filepath.Join(dir, "dst_tokens.json")

	// Simulate an existing regular dstFile (e.g. agy broke symlink via atomic rename on refresh)
	// holding a newer tripo token than srcFile, while srcFile holds a newly authed github server.
	srcInitial := `{
  "https://msapi.tripo3d.ai/mcp": {"client_id":"c1","token":{"access_token":"old-tripo","expiry":"2026-12-17T06:00:00Z"}},
  "https://mcp.github.com/mcp": {"client_id":"c2","token":{"access_token":"new-gh","expiry":"2026-12-17T08:00:00Z"}}
}`
	dstInitial := `{
  "https://msapi.tripo3d.ai/mcp": {"client_id":"c1","token":{"access_token":"newer-tripo","expiry":"2026-12-17T12:00:00Z"}}
}`
	if err := os.WriteFile(srcFile, []byte(srcInitial), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstFile, []byte(dstInitial), 0600); err != nil {
		t.Fatal(err)
	}

	syncAntigravityMCPOAuthTokens(srcFile, dstFile)

	var merged map[string]mcpOAuthTokenEnvelope
	raw, err := os.ReadFile(dstFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &merged); err != nil {
		t.Fatal(err)
	}
	if got := merged["https://msapi.tripo3d.ai/mcp"].Token.AccessToken; got != "newer-tripo" {
		t.Fatalf("expected dst newer tripo token to be preserved, got %q", got)
	}
	if got := merged["https://mcp.github.com/mcp"].Token.AccessToken; got != "new-gh" {
		t.Fatalf("expected new github token to be added, got %q", got)
	}

	// Now src refreshes tripo with a later expiry -> merged dst must adopt it.
	srcRefreshed := `{
  "https://msapi.tripo3d.ai/mcp": {"client_id":"c1","token":{"access_token":"refreshed-tripo","expiry":"2026-12-17T18:00:00Z"}},
  "https://mcp.github.com/mcp": {"client_id":"c2","token":{"access_token":"new-gh","expiry":"2026-12-17T08:00:00Z"}}
}`
	if err := os.WriteFile(srcFile, []byte(srcRefreshed), 0600); err != nil {
		t.Fatal(err)
	}
	syncAntigravityMCPOAuthTokens(srcFile, dstFile)

	raw, err = os.ReadFile(dstFile)
	if err != nil {
		t.Fatal(err)
	}
	merged = nil
	if err := json.Unmarshal(raw, &merged); err != nil {
		t.Fatal(err)
	}
	if got := merged["https://msapi.tripo3d.ai/mcp"].Token.AccessToken; got != "refreshed-tripo" {
		t.Fatalf("expected refreshed tripo token to win, got %q", got)
	}

	// When expiry is absent on both sides, newer ModTime wins and older src does not overwrite.
	srcNoExp := `{"https://noexp.example/mcp":{"client_id":"c3","token":{"access_token":"src-noexp"}}}`
	dstNoExp := `{"https://noexp.example/mcp":{"client_id":"c3","token":{"access_token":"dst-noexp"}}}`
	if err := os.WriteFile(srcFile, []byte(srcNoExp), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstFile, []byte(dstNoExp), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_ = os.Chtimes(srcFile, now.Add(-time.Hour), now.Add(-time.Hour))
	_ = os.Chtimes(dstFile, now, now)
	syncAntigravityMCPOAuthTokens(srcFile, dstFile)

	raw, _ = os.ReadFile(dstFile)
	merged = nil
	_ = json.Unmarshal(raw, &merged)
	if got := merged["https://noexp.example/mcp"].Token.AccessToken; got != "dst-noexp" {
		t.Fatalf("expected older src without expiry not to overwrite dst, got %q", got)
	}

	_ = os.Chtimes(srcFile, now.Add(time.Hour), now.Add(time.Hour))
	syncAntigravityMCPOAuthTokens(srcFile, dstFile)
	raw, _ = os.ReadFile(dstFile)
	merged = nil
	_ = json.Unmarshal(raw, &merged)
	if got := merged["https://noexp.example/mcp"].Token.AccessToken; got != "src-noexp" {
		t.Fatalf("expected newer ModTime src without expiry to update dst, got %q", got)
	}
}

func TestSyncAntigravityPluginEnablementPreservesKongKeysAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.json")
	dst := filepath.Join(dir, "dst.json")

	if err := os.WriteFile(src, []byte(`{"plugins":{"tripo-studio-mcp":{"enabled":false}},"sidecars":{"x":1}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte(`{"plugins":{"tripo-studio-mcp":{"enabled":true},"kong-only":{"enabled":true}}}`), 0600); err != nil {
		t.Fatal(err)
	}

	syncAntigravityPluginEnablement(src, dst)

	raw, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	plugins, _ := parsed["plugins"].(map[string]any)
	tripo, _ := plugins["tripo-studio-mcp"].(map[string]any)
	kongOnly, _ := plugins["kong-only"].(map[string]any)
	if tripo["enabled"] != false || kongOnly["enabled"] != true {
		t.Fatalf("unexpected plugins after sync: %+v", plugins)
	}
	if _, ok := parsed["sidecars"]; ok {
		t.Fatalf("sidecars must not be synced: %s", string(raw))
	}

	// Second call with identical plugins (even with whitespace change) must not rewrite dst.
	past := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	if err := os.Chtimes(dst, past, past); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("{\n  \"plugins\": {\n    \"tripo-studio-mcp\": { \"enabled\": false }\n  }\n}"), 0600); err != nil {
		t.Fatal(err)
	}
	syncAntigravityPluginEnablement(src, dst)
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatalf("expected idempotent sync to skip rewrite, got mtime %v want %v", info.ModTime(), past)
	}
}

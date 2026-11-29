//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestArtideckViewTicketRestoresLegacyPreview(t *testing.T) {
	ctx := t.Context()
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	if _, _, found := srv.extMgr.ProbeNodeRuntime(ctx); !found {
		t.Skip("Node.js is required for the legacy Artideck launcher fixture")
	}
	project, _, err := srv.agent.AddProject("Artideck preview", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID,
		Engine:    agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.extMgr.mu.Lock()
	srv.extMgr.index.Items["artideck"] = kongrpc.ExtensionRecord{
		ID: "artideck", Source: "official_catalog", Enabled: true, State: kongrpc.ExtStateActive,
		GrantedPermissions: []string{kongrpc.ExtPermServiceLocalHTTP, kongrpc.ExtPermFSProjectDotDirPfx + ".ryugi", kongrpc.ExtPermNetworkNPMRegistry, kongrpc.ExtPermSessionReviewWake},
	}
	srv.extMgr.mu.Unlock()
	srv.extMgr.hasActive.Store(true)

	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" || r.URL.Query().Get("key") != "test-preview-key" {
			http.Error(w, "invalid hub status request", http.StatusForbidden)
			return
		}
		fmt.Fprint(w, `{"pid":1234}`)
	}))
	t.Cleanup(hub.Close)
	staleHub := httptest.NewServer(http.NotFoundHandler())
	staleURL := staleHub.URL
	staleHub.Close()

	serverInfo := filepath.Join(project.RootPath, ".ryugi", "artifacts", ".state", "server-info")
	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	infoJSON := func(hubURL string) string {
		return fmt.Sprintf(`{"url":%q}`, hubURL+"/?key=test-preview-key")
	}
	writeFile(serverInfo, infoJSON(staleURL))
	launcher := filepath.Join(srv.extMgr.currentBundleDir("artideck"), "skills", "artifacts", "app", "ryugi.cjs")
	watcher := filepath.Join(filepath.Dir(launcher), "cmd-comment-watch.cjs")
	watched := filepath.Join(project.RootPath, "watched-session")
	writeFile(watcher, fmt.Sprintf(`const fs = require('node:fs');
if (process.argv[2] === 'watch') fs.writeFileSync(%q, fs.readFileSync(0));
`, watched))
	starts := filepath.Join(project.RootPath, "start-count")
	writeFile(launcher, fmt.Sprintf(`
const fs = require('node:fs');
const args = process.argv.slice(2);
if (args.join(' ') !== 'start --background --no-open') process.exit(1);
fs.appendFileSync(%q, '1');
fs.writeFileSync(%q, %q);
`, starts, serverInfo, infoJSON(hub.URL)))

	issueTicket := func(projectRoot string) (kongrpc.PluginIssueViewTicketOutput, *kongproto.APIError) {
		t.Helper()
		request, err := json.Marshal(kongrpc.PluginIssueViewTicketInput{
			PluginID: "artideck", ProjectRoot: projectRoot, SessionID: session.ID,
			RouteKind: "hub", Subpath: "artboard/settings-page",
		})
		if err != nil {
			t.Fatal(err)
		}
		raw, apiErr := srv.dispatchMethod(ctx, nil, kongproto.Principal{Kind: "internal", Transport: "internal"}, "plugin.view_ticket", request)
		var result kongrpc.PluginIssueViewTicketOutput
		if apiErr == nil && json.Unmarshal(raw, &result) != nil {
			t.Fatalf("invalid ticket response %q", raw)
		}
		return result, apiErr
	}
	if _, err := issueTicket(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(starts); !os.IsNotExist(err) {
		t.Fatalf("unexpected startup for a root outside the session: %v", err)
	}

	for range 2 {
		out, err := issueTicket(project.RootPath)
		if err != nil || out.Ticket == "" || out.TargetPath != "/ext/artideck/hub/artboard/settings-page" {
			t.Fatalf("issue view ticket: %+v, %v", out, err)
		}
	}
	waitForCondition(t, 3*time.Second, "in-process Go hub watcher to register its owning session", func() bool {
		return srv.extMgr.HasSessionMonitor(session.ID)
	})
	if _, err := os.Stat(watched); !os.IsNotExist(err) {
		t.Fatalf("expected zero external cmd-comment-watch.cjs process spawns, but %s was written", watched)
	}
	if count, err := os.ReadFile(starts); err != nil || string(count) != "1" {
		t.Fatalf("launcher should replace stale server-info once, got %q (%v)", count, err)
	}

	writeFile(serverInfo, infoJSON(staleURL))
	writeFile(launcher, `process.exit(0);`)
	if out, err := issueTicket(project.RootPath); err == nil || err.Status != http.StatusServiceUnavailable || out.Ticket != "" {
		t.Fatalf("launcher without a reachable hub must fail, got %+v, %v", out, err)
	}
}

func TestArtideckManagedHubIgnoresExternalProjectServerInfoFlip(t *testing.T) {
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	projRoot := t.TempDir()
	managedDir := filepath.Join(srv.extMgr.pluginDataDir("artideck"), "server")
	if err := os.MkdirAll(managedDir, 0700); err != nil {
		t.Fatal(err)
	}
	externalInfo := filepath.Join(projRoot, ".ryugi", "artifacts", ".state", "server-info")
	if err := os.MkdirAll(filepath.Dir(externalInfo), 0700); err != nil {
		t.Fatal(err)
	}

	// Write external hub (e.g. ~/.ryugi 1.105.8 on 27319) into project server-info.
	if err := os.WriteFile(externalInfo, []byte(`{"url":"http://localhost:27319/","port":27319,"boardPort":27329}`), 0600); err != nil {
		t.Fatal(err)
	}
	// Write Kong's own managed hub (e.g. 1.105.2 on 27320) with a live PID and registered project.
	managedInfo := fmt.Sprintf(`{"url":"http://localhost:27320/","port":27320,"boardPort":27330,"pid":%d}`, os.Getpid())
	if err := os.WriteFile(filepath.Join(managedDir, "server-info"), []byte(managedInfo), 0600); err != nil {
		t.Fatal(err)
	}
	projectsJSON, _ := json.Marshal(map[string]any{
		"projects": []map[string]any{{"dir": projRoot}},
	})
	if err := os.WriteFile(filepath.Join(managedDir, "projects.json"), projectsJSON, 0600); err != nil {
		t.Fatal(err)
	}

	hubURL, boardURL, _, err := srv.extMgr.readArtideckServerInfo(projRoot)
	if err != nil {
		t.Fatalf("readArtideckServerInfo: %v", err)
	}
	if hubURL.Port() != "27320" || boardURL.Port() != "27330" {
		t.Fatalf("expected managed hub 27320/27330 even after external server-info flip, got %s/%s", hubURL.Port(), boardURL.Port())
	}

	// An unregistered project cleanly falls back to the project's own server-info.
	otherRoot := t.TempDir()
	otherInfo := filepath.Join(otherRoot, ".ryugi", "artifacts", ".state", "server-info")
	if err := os.MkdirAll(filepath.Dir(otherInfo), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherInfo, []byte(`{"url":"http://localhost:27319/","port":27319,"boardPort":27329}`), 0600); err != nil {
		t.Fatal(err)
	}
	hubURL, boardURL, _, err = srv.extMgr.readArtideckServerInfo(otherRoot)
	if err != nil {
		t.Fatalf("fallback readArtideckServerInfo: %v", err)
	}
	if hubURL.Port() != "27319" || boardURL.Port() != "27329" {
		t.Fatalf("expected fallback to project server-info 27319/27329, got %s/%s", hubURL.Port(), boardURL.Port())
	}

	// If managed hub PID is dead, fall back to project server-info.
	deadInfo := `{"url":"http://localhost:27320/","port":27320,"boardPort":27330,"pid":99999999}`
	if err := os.WriteFile(filepath.Join(managedDir, "server-info"), []byte(deadInfo), 0600); err != nil {
		t.Fatal(err)
	}
	hubURL, _, _, err = srv.extMgr.readArtideckServerInfo(projRoot)
	if err != nil {
		t.Fatalf("dead-managed fallback readArtideckServerInfo: %v", err)
	}
	if hubURL.Port() != "27319" {
		t.Fatalf("expected fallback to project server-info 27319 when managed PID is dead, got %s", hubURL.Port())
	}
}

func TestArtideckAgentIsolationEnvAndSelectionRewrite(t *testing.T) {
	stateDir := t.TempDir()
	srv, err := NewServer(daemonctl.Config{StateDir: stateDir, DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	// Disabled / uninstalled returns nil env.
	if env := srv.extMgr.ExtensionAgentEnv(); len(env) != 0 {
		t.Fatalf("expected empty ExtensionAgentEnv when Artideck is not installed, got %v", env)
	}

	// Simulate an already-installed legacy Artideck bundle without pinned cli.cjs,
	// plus a cached 1.105.2 runtime in Kong's extension data cache.
	ver := "1.105.3-kong.1"
	bundleDir := srv.extMgr.versionBundleDir("artideck", ver)
	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(bundleDir, "skills", "using-ryugi", "SKILL.md"), "# using-ryugi\n")
	writeFile(filepath.Join(bundleDir, "skills", "artifacts", "app", "ryugi.cjs"), "// launcher\n")
	writeFile(filepath.Join(bundleDir, "LICENSE"), "MIT\n")
	if _, err := ApplyArtideckOverlay(bundleDir, "1.105.3"); err != nil {
		t.Fatal(err)
	}
	if err := atomicSymlink(filepath.Join("versions", ver), srv.extMgr.currentBundleDir("artideck")); err != nil {
		t.Fatal(err)
	}
	cacheRoot := filepath.Join(srv.extMgr.pluginDataDir("artideck"), "cache", "ryugi", "artifacts")
	writeFile(filepath.Join(cacheRoot, "latest.json"), `{"version":"1.105.2","checkedAt":1}`)
	writeFile(filepath.Join(cacheRoot, "1.105.2", "node_modules", "ryugi-artifacts", "package.json"), `{"name":"ryugi-artifacts","version":"1.105.2"}`)
	writeFile(filepath.Join(cacheRoot, "1.105.2", "node_modules", "ryugi-artifacts", "dist", "cli.cjs"), "// cli\n")

	srv.extMgr.mu.Lock()
	srv.extMgr.index.Items["artideck"] = kongrpc.ExtensionRecord{
		ID:             "artideck",
		Name:           "Artideck",
		Source:         "official_catalog",
		CurrentVersion: ver,
		Enabled:        true,
		State:          kongrpc.ExtStateActive,
	}
	if err := srv.extMgr.saveIndexLocked(); err != nil {
		srv.extMgr.mu.Unlock()
		t.Fatal(err)
	}
	srv.extMgr.mu.Unlock()

	if err := srv.extMgr.ReconcileOnStartup(); err != nil {
		t.Fatalf("ReconcileOnStartup: %v", err)
	}
	if !fileExists(filepath.Join(bundleDir, "skills", "artifacts", "app", "cli.cjs")) {
		t.Fatal("expected ReconcileOnStartup to pin legacy Artideck cli.cjs so direct ryugi.cjs never hits ~/.cache")
	}

	env := srv.extMgr.ExtensionAgentEnv()
	if env["RYUGI_SERVER_HOME"] != filepath.Join(srv.extMgr.pluginDataDir("artideck"), "server") {
		t.Fatalf("unexpected RYUGI_SERVER_HOME: %v", env)
	}
	if env["RYUGI_HOSTS_CONFIG"] != filepath.Join(srv.extMgr.pluginDataDir("artideck"), "hosts.json") {
		t.Fatalf("unexpected RYUGI_HOSTS_CONFIG: %v", env)
	}
	if env["RYUGI_NO_UPDATE_CHECK"] != "1" {
		t.Fatalf("expected RYUGI_NO_UPDATE_CHECK=1, got %v", env)
	}
	if _, hasVer := env["RYUGI_ARTIFACTS_VERSION"]; hasVer {
		t.Fatalf("ExtensionAgentEnv must stay version-invariant across Artideck updates: %v", env)
	}
	if _, hasXDG := env["XDG_CACHE_HOME"]; hasXDG {
		t.Fatalf("ExtensionAgentEnv must not override global XDG_CACHE_HOME: %v", env)
	}

	launcher := filepath.Join(bundleDir, "skills", "artifacts", "app", "ryugi.cjs")
	rawPrompt := fmt.Sprintf(`List them with node "%s" comment list --project-dir "/repo"`, launcher)
	rewritten := rewriteArtideckLauncherCommand(rawPrompt, srv.extMgr.currentBundleDir("artideck"))
	wantPrompt := `List them with artideck comment list --project-dir "/repo"`
	if rewritten != wantPrompt {
		t.Fatalf("rewriteArtideckLauncherCommand = %q, want %q", rewritten, wantPrompt)
	}
}

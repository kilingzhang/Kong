//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

func TestRyugiViewTicketRestoresLegacyPreview(t *testing.T) {
	ctx := t.Context()
	srv, err := NewServer(Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	if _, _, found := srv.extMgr.ProbeNodeRuntime(ctx); !found {
		t.Skip("Node.js is required for the legacy Ryugi launcher fixture")
	}
	project, _, err := srv.agent.AddProject("Ryugi preview", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := srv.agent.CreateSessionWithOptions(agentsvc.CreateSessionOptions{
		ProjectID: project.ID,
		Engine:    agentsvc.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.extMgr.mu.Lock()
	srv.extMgr.index.Items["ryugi"] = ExtensionRecord{
		ID: "ryugi", Source: "official_catalog", Enabled: true, State: ExtStateActive,
		GrantedPermissions: []string{ExtPermServiceLocalHTTP, ExtPermFSProjectDotDirPfx + ".ryugi", ExtPermNetworkNPMRegistry, ExtPermSessionReviewWake},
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
	launcher := filepath.Join(srv.extMgr.currentBundleDir("ryugi"), "skills", "artifacts", "app", "ryugi.cjs")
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

	issueTicket := func(projectRoot string) (PluginIssueViewTicketOutput, *APIError) {
		t.Helper()
		request, err := json.Marshal(PluginIssueViewTicketInput{
			PluginID: "ryugi", ProjectRoot: projectRoot, SessionID: session.ID,
			RouteKind: "hub", Subpath: "artboard/settings-page",
		})
		if err != nil {
			t.Fatal(err)
		}
		raw, apiErr := srv.dispatchMethod(ctx, nil, Principal{Kind: "internal", Transport: "internal"}, "plugin.view_ticket", request)
		var result PluginIssueViewTicketOutput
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
		if err != nil || out.Ticket == "" || out.TargetPath != "/ext/ryugi/hub/artboard/settings-page" {
			t.Fatalf("issue view ticket: %+v, %v", out, err)
		}
	}
	waitForCondition(t, 3*time.Second, "JavaScript watcher to register its owning session", func() bool {
		raw, err := os.ReadFile(watched)
		var req struct{ Session, Project string }
		return err == nil && json.Unmarshal(raw, &req) == nil && req.Session == session.ID && req.Project == project.RootPath
	})
	if count, err := os.ReadFile(starts); err != nil || string(count) != "1" {
		t.Fatalf("launcher should replace stale server-info once, got %q (%v)", count, err)
	}

	writeFile(serverInfo, infoJSON(staleURL))
	writeFile(launcher, `process.exit(0);`)
	if out, err := issueTicket(project.RootPath); err == nil || err.Status != http.StatusServiceUnavailable || out.Ticket != "" {
		t.Fatalf("launcher without a reachable hub must fail, got %+v, %v", out, err)
	}
}

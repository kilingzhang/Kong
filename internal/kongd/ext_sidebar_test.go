//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func issueSidebarTicketForTest(t *testing.T, srv *Server, principal kongproto.Principal, in kongrpc.PluginIssueViewTicketInput) (kongrpc.PluginIssueViewTicketOutput, *kongproto.APIError) {
	t.Helper()
	request, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	raw, apiErr := srv.dispatchMethod(context.Background(), nil, principal, "plugin.view_ticket", request)
	if apiErr != nil {
		return kongrpc.PluginIssueViewTicketOutput{}, apiErr
	}
	var out kongrpc.PluginIssueViewTicketOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode ticket response: %v", err)
	}
	return out, nil
}

func TestExtensionSidebarActionUsesOwnUnixService(t *testing.T) {
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true, AllowAnonymous: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	const pluginID = "example.sidebar"
	const home = "/ext/" + pluginID + "/hub/"
	manifest := &kongrpc.ExtensionManifest{
		ID: pluginID,
		Service: &kongrpc.ExtensionServiceSpec{
			Mode:        "managed_unix",
			ProxyRoutes: map[string]string{"hub": home},
		},
		UI: &kongrpc.ExtensionUISpec{SidebarActions: []kongrpc.ExtensionSidebarAction{
			{ID: "home", Label: "Example", RouteKind: "hub", Subpath: "library/"},
		}},
	}
	m := srv.extMgr
	m.mu.Lock()
	m.index.Items[pluginID] = kongrpc.ExtensionRecord{ID: pluginID, Enabled: true, State: kongrpc.ExtStateActive, GrantedPermissions: []string{kongrpc.ExtPermServiceLocalHTTP}}
	m.manifests[pluginID] = manifest
	m.mu.Unlock()
	dir := m.pluginRuntimeSocketDir(pluginID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	listener, err := net.Listen("unix", filepath.Join(dir, "hub.sock"))
	if err != nil {
		t.Fatal(err)
	}
	backend := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/library/" || r.URL.RawQuery != "example=1" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Kong-Ext-Ticket") != "" {
			http.Error(w, "unexpected forwarded request", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, "The extension homepage")
	})}
	go func() { _ = backend.Serve(listener) }()
	t.Cleanup(func() { _ = backend.Close() })

	request := kongrpc.PluginIssueViewTicketInput{PluginID: pluginID, SidebarActionID: "home"}
	owner := kongproto.Principal{Kind: "internal", Transport: "internal"}
	ticket, apiErr := issueSidebarTicketForTest(t, srv, owner, request)
	if apiErr != nil || ticket.TargetPath != home+"library/" || ticket.ProjectRoot != "" || ticket.Ticket == "" {
		t.Fatalf("unexpected homepage ticket: %+v, %v", ticket, apiErr)
	}
	get := func(path, token string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path+"?example=1&project=other", nil)
		r.Header.Set("Authorization", "Bearer private")
		r.Header.Set("X-Kong-Ext-Ticket", token)
		w := httptest.NewRecorder()
		srv.handleExtHTTP(w, r)
		return w
	}
	if got := get(ticket.TargetPath, ticket.Ticket); got.Code != http.StatusOK || got.Body.String() != "The extension homepage" {
		t.Fatalf("unexpected proxy response: HTTP %d %s", got.Code, got.Body)
	}
	if got := get("/ext/artideck/hub/", ticket.Ticket); got.Code != http.StatusForbidden {
		t.Fatalf("cross-extension ticket succeeded: HTTP %d", got.Code)
	}
	artifact, err := m.IssueViewTicket(kongrpc.PluginIssueViewTicketInput{PluginID: pluginID}, owner)
	if err != nil {
		t.Fatal(err)
	}
	if got := get(ticket.TargetPath, artifact.Ticket); got.Code != http.StatusNotFound {
		t.Fatalf("unregistered view ticket reached the standalone service: HTTP %d", got.Code)
	}
	if _, err := issueSidebarTicketForTest(t, srv, kongproto.Principal{Kind: "anonymous"}, request); err == nil || err.Status != http.StatusForbidden {
		t.Fatalf("anonymous sidebar ticket was admitted: %v", err)
	}
	if _, err := issueSidebarTicketForTest(t, srv, kongproto.Principal{Kind: "paired", Transport: "p2p", Admission: kongproto.AdmissionPairedBearer}, request); err == nil || err.Status != http.StatusForbidden {
		t.Fatalf("remote sidebar ticket was admitted: %v", err)
	}
	request.Subpath = "override"
	if _, err := issueSidebarTicketForTest(t, srv, owner, request); err == nil || err.Status != http.StatusBadRequest {
		t.Fatalf("caller’s homepage override was accepted: %v", err)
	}
}

func TestArtideckSidebarActionStartsManagedHubWithoutProject(t *testing.T) {
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	m := srv.extMgr
	if _, _, found := m.ProbeNodeRuntime(context.Background()); !found {
		t.Skip("Node.js is required to run the Artideck launcher test fixture")
	}
	manifest := BuildArtideckOverlayManifest("1.105.3")
	if actions := manifest.UI.SidebarActions; len(actions) != 1 || actions[0] != artideckSidebarHomeAction {
		t.Fatalf("unexpected Artideck manifest actions: %+v", actions)
	}
	manifest.UI.SidebarActions = nil // Previously installed official bundle.
	m.mu.Lock()
	m.index.Items["artideck"] = kongrpc.ExtensionRecord{ID: "artideck", Source: "official_catalog", Enabled: true, State: kongrpc.ExtStateActive, GrantedPermissions: []string{kongrpc.ExtPermServiceLocalHTTP}}
	m.manifests["artideck"] = &manifest
	m.mu.Unlock()

	status, err := m.Status(context.Background(), "artideck")
	if err != nil || len(status.Manifest.UI.SidebarActions) != 1 || status.Manifest.UI.SidebarActions[0] != artideckSidebarHomeAction {
		t.Fatalf("legacy official manifest did not surface the home action: %+v %v", status.Manifest, err)
	}

	dataDir := m.pluginDataDir("artideck")
	projectsFile := filepath.Join(dataDir, "server", "projects.json")
	startCount := filepath.Join(dataDir, "start-count")
	var registerCalls atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "fixture-key" || r.Header.Get("X-Ryugi-Project") != "" {
			http.Error(w, "invalid hub scope", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/status":
			fmt.Fprint(w, `{"pid":1}`)
		case "/api/hub/projects":
			var body struct{ Dir string }
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil || filepath.Base(body.Dir) != "homepage-bootstrap" {
				http.Error(w, "invalid bootstrap project", http.StatusBadRequest)
				return
			}
			dir, err := filepath.EvalSymlinks(body.Dir)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if err := os.WriteFile(projectsFile, []byte(fmt.Sprintf(`{"projects":[{"dir":%q},{"dir":"/real/project"}]}`, dir)), 0600); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			registerCalls.Add(1)
			fmt.Fprint(w, `{"registered":true}`)
		case "/api/hub/artifacts":
			w.Header().Set("Content-Type", "application/json")
			raw, err := os.ReadFile(projectsFile)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(raw)
		case "/":
			fmt.Fprint(w, "Artideck home")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(hub.Close)

	appDir := filepath.Join(m.currentBundleDir("artideck"), "skills", "artifacts", "app")
	if err := os.MkdirAll(appDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "cli.cjs"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	launcher := fmt.Sprintf(`const fs = require('node:fs');
const path = require('node:path');
if (process.argv.slice(2).join(' ') !== 'start --background --no-open --host 127.0.0.1') process.exit(1);
if (process.env.KONG_SESSION_ID || path.basename(process.cwd()) !== 'homepage-bootstrap') process.exit(2);
fs.mkdirSync(process.env.RYUGI_SERVER_HOME, {recursive:true});
fs.appendFileSync(%q, '1');
fs.writeFileSync(path.join(process.env.RYUGI_SERVER_HOME, 'server-info'), %q);
fs.writeFileSync(path.join(process.env.RYUGI_SERVER_HOME, 'projects.json'), JSON.stringify({projects:[{dir:fs.realpathSync(process.cwd())},{dir:'/real/project'}]}));
`, startCount, fmt.Sprintf(`{"pid":%d,"url":%q}`, os.Getpid(), hub.URL+"/?key=fixture-key"))
	if err := os.WriteFile(filepath.Join(appDir, "ryugi.cjs"), []byte(launcher), 0600); err != nil {
		t.Fatal(err)
	}

	for i := range 3 {
		if i == 2 {
			if err := os.WriteFile(projectsFile, []byte(`{"projects":[]}`), 0600); err != nil {
				t.Fatal(err)
			}
		}
		ticket, apiErr := issueSidebarTicketForTest(t, srv, kongproto.Principal{Kind: "internal", Transport: "internal"}, kongrpc.PluginIssueViewTicketInput{
			PluginID: "artideck", SidebarActionID: "home",
		})
		if apiErr != nil || ticket.ProjectRoot != "" || ticket.TargetPath != "/ext/artideck/hub/" || ticket.Ticket == "" {
			t.Fatalf("unexpected Artideck home ticket: %+v, %v", ticket, apiErr)
		}
		r := httptest.NewRequest(http.MethodGet, ticket.TargetPath, nil)
		r.Header.Set("X-Kong-Ext-Ticket", ticket.Ticket)
		w := httptest.NewRecorder()
		srv.handleExtHTTP(w, r)
		if w.Code != http.StatusOK || w.Body.String() != "Artideck home" {
			t.Fatalf("unexpected Artideck home response: HTTP %d %s", w.Code, w.Body)
		}
		r = httptest.NewRequest(http.MethodGet, "/ext/artideck/hub/api/hub/artifacts", nil)
		r.Header.Set("X-Kong-Ext-Ticket", ticket.Ticket)
		w = httptest.NewRecorder()
		srv.handleExtHTTP(w, r)
		if w.Code != http.StatusOK || w.Body.String() != `{"projects":[{"dir":"/real/project"}]}` {
			t.Fatalf("bootstrap entry leaked or real projects were missing: HTTP %d %s", w.Code, w.Body)
		}
	}
	if registerCalls.Load() != 1 {
		t.Fatalf("bootstrap project was registered %d extra times, want 1 for the empty Hub", registerCalls.Load())
	}
	if raw, err := os.ReadFile(startCount); err != nil || string(raw) != "1" {
		t.Fatalf("launcher should run once, got %q (%v)", raw, err)
	}
}

func TestExtensionSidebarActionRejectsUnsafeSubpaths(t *testing.T) {
	manifest := BuildArtideckOverlayManifest("1.105.3")
	for _, subpath := range []string{"/", "//example.com/", "../files", "library/../files", "library/%2e%2e/", "https://example.com", "page?key=1", "page#fragment", "board\\canvas"} {
		t.Run(subpath, func(t *testing.T) {
			manifest.UI.SidebarActions[0].Subpath = subpath
			if err := manifest.Validate(); err == nil || !strings.Contains(err.Error(), "unsafe subpath") {
				t.Fatalf("sidebar action path %q was not rejected: %v", subpath, err)
			}
		})
	}
}

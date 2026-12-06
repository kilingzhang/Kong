//go:build !ios && !android

package kongd

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestArtideckViewTicketOpensOriginalAcrossProjects(t *testing.T) {
	t.Setenv("CLAUDE_USAGE_LIMITS_DISABLE", "1")
	t.Setenv("KONG_SESSION_ID", "inherited-session")
	ctx := t.Context()
	srv, _, stateDir := startPhase1TestServer(t, daemonctl.Config{DisableMCPHTTP: true})
	if _, _, available := srv.extMgr.ProbeNodeRuntime(ctx); !available {
		t.Skip("Node.js is required to test restoring a cold Artideck Hub")
	}
	addProject := func(name, root string) agentproto.Project {
		t.Helper()
		project, _, err := srv.agent.AddProject(name, root)
		if err != nil {
			t.Fatal(err)
		}
		return project
	}
	source, viewer := addProject("Source", t.TempDir()), addProject("Viewer", t.TempDir())
	session, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: viewer.ID, Engine: agentproto.EngineCodex})
	if err != nil {
		t.Fatal(err)
	}
	record := kongrpc.ExtensionRecord{
		ID: "artideck", Enabled: true, State: kongrpc.ExtStateActive,
		GrantedPermissions: []string{kongrpc.ExtPermServiceLocalHTTP, kongrpc.ExtPermFSProjectDotDirPfx + ".artideck", kongrpc.ExtPermSessionReviewWake},
	}
	srv.extMgr.mu.Lock()
	srv.extMgr.index.Items[record.ID] = record
	srv.extMgr.mu.Unlock()
	srv.extMgr.hasActive.Store(true)

	// The link uses the opaque identifier, not the source project or the disk slug.
	const opaqueID = "Ds8qK7xTf0"
	kind, id, ok := kongproto.ParseArtideckArtifactURL("http://localhost:27320/document/" + opaqueID)
	if !ok {
		t.Fatal("fixture is not a valid Artideck link")
	}
	subpath := kind + "/" + id
	write := func(root, path, content string) {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const canonical = "document/shared-plan"
	const diskDir = ".artideck/artifacts/" + canonical
	const doc, asset = "<document>Original plan</document>", "Original asset"
	write(source.RootPath, diskDir+"/.artifact-id", opaqueID+"\n")
	write(source.RootPath, diskDir+"/doc.xml", doc)
	write(source.RootPath, diskDir+"/asset.txt", asset)
	otherRoot := t.TempDir()
	// A project that Artideck has yet to open only stores the opaque-ID mapping here.
	write(otherRoot, ".artideck/artifacts/document/shared-plan/.artifact-id", opaqueID+"\n")

	var subscriptions atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			fmt.Fprint(w, `{"pid":1234}`)
			return
		case "/api/agent/subscribe":
			subscriptions.Add(1)
			fmt.Fprint(w, `{"subscribed":true}`)
			return
		}
		root, _ := url.QueryUnescape(r.Header.Get("X-Ryugi-Project"))
		if root != source.RootPath || r.URL.Query().Has("project") {
			http.NotFound(w, r)
			return
		}
		// The Artideck renderer reads content by canonical slug, even when the card ID is opaque.
		switch r.URL.Path {
		case "/" + canonical:
			http.ServeFile(w, r, filepath.Join(root, diskDir, "doc.xml"))
		case "/" + canonical + "/asset.txt":
			http.ServeFile(w, r, filepath.Join(root, diskDir, "asset.txt"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(hub.Close)
	const serverInfo = ".artideck/artifacts/.state/server-info"
	info := fmt.Sprintf(`{"url":%q}`, hub.URL+"/?key=fixture-key")
	write(viewer.RootPath, ".artideck/artifacts/.state/server-info", info) // The viewer's Hub has no copy of the document.
	write(srv.extMgr.currentBundleDir("artideck"), "skills/artifacts/app/cli.cjs", "// pinned test runtime")
	write(srv.extMgr.currentBundleDir("artideck"), "skills/artifacts/app/ryugi.cjs", fmt.Sprintf(`
const fs = require('node:fs');
if (process.env.KONG_PROJECT_ROOT !== %q || process.env.KONG_SESSION_ID !== undefined) process.exit(1);
fs.mkdirSync('.artideck/artifacts/.state', {recursive: true});
fs.writeFileSync(%q, %q);
`, source.RootPath, serverInfo, info))

	sock := filepath.Join(stateDir, "s.sock")
	endpoint := "unix://" + sock
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: stateDir, SocketPath: sock, Endpoint: endpoint}, Endpoint: endpoint,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(ctx)
	request := kongrpc.PluginIssueViewTicketInput{
		PluginID: "artideck", ProjectRoot: viewer.RootPath, SessionID: session.ID, RouteKind: "hub", Subpath: subpath,
	}
	issue := func(in kongrpc.PluginIssueViewTicketInput, wantRoot, wantRef string) kongrpc.PluginIssueViewTicketOutput {
		t.Helper()
		var out kongrpc.PluginIssueViewTicketOutput
		if _, err := cli.Call(ctx, "plugin.view_ticket", in, &out); err != nil {
			t.Fatal(err)
		}
		wantTarget := "/ext/artideck/hub/" + wantRef
		if out.Ticket == "" || out.ProjectRoot != wantRoot || out.TargetPath != wantTarget {
			t.Fatalf("preview selected %q at %q, want %q at %q", out.ProjectRoot, out.TargetPath, wantRoot, wantTarget)
		}
		return out
	}
	client, base := cli.HTTPClient(3 * time.Second)
	defer client.CloseIdleConnections()
	fetch := func(ticket kongrpc.PluginIssueViewTicketOutput, suffix, want string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+ticket.TargetPath+suffix+"?project="+url.QueryEscape(viewer.RootPath), nil)
		if err != nil {
			t.Fatal(err)
		}
		cli.PrepareExtensionHTTPRequest(req)
		req.Header.Set("X-Kong-Ext-Ticket", ticket.Ticket)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK || string(body) != want {
			t.Fatalf("preview %s: HTTP %d, body %q (%v), want %q", suffix, resp.StatusCode, body, err, want)
		}
	}

	first := issue(request, source.RootPath, canonical)
	fetch(first, "", doc)
	fetch(first, "/asset.txt", asset)
	addProject("Other source", otherRoot)
	// Renewals carry the returned source root, even if the reference is now ambiguous.
	renewal := request
	renewal.ProjectRoot = first.ProjectRoot
	fetch(issue(renewal, source.RootPath, canonical), "", doc)
	if got := subscriptions.Load(); got != 0 || srv.extMgr.HasSessionMonitor(session.ID) {
		t.Fatalf("viewing a shared document attached the viewer to reviews: %d subscriptions", got)
	}
	issue(request, viewer.RootPath, subpath) // A fresh ambiguous link must not pick either source.

	// An already running Hub must not bypass the source's per-project setting.
	disabled := false
	record.ProjectOverrides = map[string]kongrpc.ExtensionProjectOverride{source.ID: {Enabled: &disabled}}
	srv.extMgr.mu.Lock()
	srv.extMgr.index.Items[record.ID] = record
	srv.extMgr.mu.Unlock()
	if _, err := cli.Call(ctx, "plugin.view_ticket", renewal, nil); err == nil {
		t.Fatal("renewal issued a shared ticket for a disabled project")
	} else if apiErr, ok := err.(*kongproto.APIError); !ok || apiErr.Status != http.StatusForbidden {
		t.Fatalf("expected a source access refusal, got %v", err)
	}
}

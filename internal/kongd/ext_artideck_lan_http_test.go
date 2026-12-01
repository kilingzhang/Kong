//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"

	"github.com/coder/websocket"
)

const (
	artideckLANFixtureDocument = "/document/abcdefghijklmnopqrstu"
	artideckLANFixtureOther    = "/document/ABCDEFGHIJKLMNOPQRSTU"
	artideckLANFixtureBoard    = "/artboard/012345678901234567890"
	artideckLANFixtureContent  = "/c/abcdefghijklmnopqrstuvwxyz123456/document/shared/"
)

type artideckLANBrowserFixture struct {
	server              *Server
	binding             *artideckLANBinding
	client              *http.Client
	origin, boardOrigin string
	root, otherID       string
}

func newArtideckLANBrowserFixture(t *testing.T) artideckLANBrowserFixture {
	t.Helper()
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	root := filepath.Join(t.TempDir(), "Original Project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	project, _, err := srv.agent.AddProject("Original Project", root)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := srv.agent.AddProject("Other Project", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, otherRoot := artideckLANCanonicalRoot(project.RootPath), artideckLANCanonicalRoot(other.RootPath)
	board := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/c"+artideckLANFixtureBoard+"/index.html" || r.Header.Get("Cookie") != "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", "worker-src 'none'")
		fmt.Fprint(w, "Board body")
	}))
	t.Cleanup(board.Close)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveArtideckLANFixtureHub(w, r, root, otherRoot)
	}))
	t.Cleanup(hub.Close)

	m := srv.extMgr
	serverDir := filepath.Join(m.pluginDataDir("artideck"), "server")
	if err := os.MkdirAll(serverDir, 0700); err != nil {
		t.Fatal(err)
	}
	marker := fmt.Sprintf(`{"url":%q,"boardUrl":%q,"pid":%d}`, hub.URL+"/?key=hub-key", board.URL, os.Getpid())
	projects := fmt.Sprintf(`{"projects":[{"dir":%q},{"dir":%q}]}`, root, otherRoot)
	for name, value := range map[string]string{"server-info": marker, "projects.json": projects} {
		if err := os.WriteFile(filepath.Join(serverDir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}

	hubListener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hubListener.Close() })
	boardListener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = boardListener.Close() })
	subnet := netip.MustParsePrefix("127.0.0.0/8")
	network := kongrpc.ArtideckLANNetwork{ID: "lo0|127.0.0.1/8", IP: "127.0.0.1", Interface: "lo0", Subnet: subnet.String()}
	rec := artideckLANFixtureRecord()
	rec.ArtideckLAN = &kongrpc.ArtideckLANConfig{Enabled: true, Network: network.ID}
	m.mu.Lock()
	b := m.serveArtideckLAN(network, subnet, hubListener, boardListener)
	m.artideck.lan.binding = b
	m.index.Items[rec.ID] = rec
	m.mu.Unlock()
	t.Cleanup(func() {
		m.mu.Lock()
		m.closeArtideckLANLocked()
		m.mu.Unlock()
	})
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 4 * time.Second}
	return artideckLANBrowserFixture{srv, b, client, "http://" + b.hub.Addr, "http://" + b.board.Addr, root, other.ID}
}

func serveArtideckLANFixtureHub(w http.ResponseWriter, r *http.Request, root, otherRoot string) {
	q := r.URL.Query()
	if q.Get("key") != "hub-key" || q.Has(artideckLANGrantParam) || q.Has("project") ||
		r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" {
		http.Error(w, "wrong upstream request", http.StatusBadRequest)
		return
	}
	switch r.URL.Path {
	case "/api/status":
		fmt.Fprint(w, `{"pid":1}`)
	case "/api/hub/artifacts":
		writeJSON(w, http.StatusOK, map[string]any{"artifacts": []artideckLANArtifact{
			{Kind: "document", Slug: "shared", Path: artideckLANFixtureDocument, Root: root, Title: "Original document"},
			{Kind: "document", Slug: "shared", Path: artideckLANFixtureOther, Root: otherRoot, Title: "Other document"},
			{Kind: "artboard", Slug: "board", Path: artideckLANFixtureBoard, Root: root, Title: "Board"},
			{Kind: "document", Slug: "outside", Path: "/document/outside", Root: "/outside", Title: "Unregistered document"},
		}})
	case artideckLANFixtureDocument:
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Security-Policy", "script-src 'self'")
		w.Header().Set("Set-Cookie", "hub=private")
		fmt.Fprint(w, `<html><head></head><body>Document shell</body></html>`)
	case "/embed" + artideckLANFixtureDocument, "/embed" + artideckLANFixtureOther:
		ref := strings.TrimPrefix(r.URL.Path, "/embed")
		project := root
		if ref == artideckLANFixtureOther {
			project = otherRoot
		}
		if q.Get("at") != ref || r.Header.Get("X-Ryugi-Project") != artideckLANProjectHeader(project) {
			http.Error(w, "wrong frame scope", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, ref)
	case "/api/artifacts/document/shared", "/api/document/shared/state", "/api/document/shared/comments":
		header := r.Header.Get("X-Ryugi-Project")
		original := q.Get("at") == artideckLANFixtureDocument && header == artideckLANProjectHeader(root)
		other := q.Get("at") == artideckLANFixtureOther && header == artideckLANProjectHeader(otherRoot)
		if !original && !other {
			http.Error(w, "wrong project scope", http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"contentBase": artideckLANFixtureContent, "body": header})
	case "/api/artifacts/artboard/board":
		writeJSON(w, http.StatusOK, map[string]any{"boardPort": 27329, "boardPath": "/c" + artideckLANFixtureBoard + "/"})
	case artideckLANFixtureContent + "index.html":
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<script type="module" src="%sruntime/menu.js"></script>`, strings.TrimSuffix(artideckLANFixtureContent, "document/shared/"))
	case "/ws":
		serveArtideckLANFixtureSocket(w, r)
	default:
		http.NotFound(w, r)
	}
}

func serveArtideckLANFixtureSocket(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("at") != artideckLANFixtureDocument {
		http.NotFound(w, r)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	for _, msg := range []string{
		`{"type":"agent-status","artifact":"document/shared"}`,
		`{"type":"doc-comments","artifact":"document/elsewhere"}`,
		`{"type":"doc-comments","artifact":"document/shared"}`,
	} {
		if err := conn.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			return
		}
	}
	_, _, _ = conn.Read(ctx)
}

func (f artideckLANBrowserFixture) link(t *testing.T, in kongrpc.ArtideckLANLinkInput) string {
	t.Helper()
	payload, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	principal := kongproto.Principal{Kind: "internal", Transport: "internal"}
	raw, apiErr := f.server.dispatchMethod(t.Context(), nil, principal, "plugin.artideck_lan_link", payload)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	var link kongrpc.ArtideckLANLinkOutput
	if err := json.Unmarshal(raw, &link); err != nil || !strings.HasPrefix(link.URL, f.origin+"/") {
		t.Fatal("link did not use the selected Artideck address")
	}
	return link.URL
}

func (f artideckLANBrowserFixture) request(t *testing.T, method, target string, headers http.Header, want int) (string, http.Header) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if headers != nil {
		req.Header = headers
		req.Host = headers.Get("Host")
	}
	resp, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("%s %s: HTTP %d, want %d (%s, %v)", method, req.URL.Path, resp.StatusCode, want, body, err)
	}
	return string(body), resp.Header
}

func TestArtideckLANBrowserAuthorization(t *testing.T) {
	f := newArtideckLANBrowserFixture(t)
	_, apiErr := f.server.dispatchMethod(t.Context(), nil, kongproto.Principal{Kind: "anonymous"}, "plugin.artideck_lan_link", nil)
	if apiErr == nil || apiErr.Status != http.StatusForbidden {
		t.Fatalf("anonymous caller could issue a LAN link: %v", apiErr)
	}
	f.request(t, http.MethodGet, f.origin+"/", nil, http.StatusForbidden)
	f.request(t, http.MethodGet, f.boardOrigin+"/robots.txt", nil, http.StatusOK)
	f.request(t, http.MethodGet, f.boardOrigin+"/c"+artideckLANFixtureBoard+"/index.html", nil, http.StatusForbidden)

	link := f.link(t, kongrpc.ArtideckLANLinkInput{Subpath: artideckLANFixtureDocument, ViewQuery: "page=2&view=read&key=private"})
	f.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	f.request(t, http.MethodGet, link, http.Header{"Host": {"another-host"}}, http.StatusForbidden)
	f.request(t, http.MethodGet, link, http.Header{"Sec-Fetch-Dest": {"image"}}, http.StatusForbidden)
	_, headers := f.request(t, http.MethodGet, link, nil, http.StatusSeeOther)
	if headers.Get("Location") != artideckLANFixtureDocument+"?page=2&view=read" || !strings.Contains(headers.Get("Set-Cookie"), "HttpOnly") {
		t.Fatalf("grant redemption did not establish a clean browser session: location %q", headers.Get("Location"))
	}
	f.request(t, http.MethodGet, link, nil, http.StatusForbidden)
	f.client.CheckRedirect = nil

	req := httptest.NewRequest(http.MethodGet, f.origin+"/", nil)
	req.RemoteAddr = "192.0.2.1:8080"
	out := httptest.NewRecorder()
	f.server.extMgr.handleArtideckLAN(out, req, f.binding, false)
	if out.Code != http.StatusForbidden {
		t.Fatalf("off-subnet request returned HTTP %d", out.Code)
	}
	for _, path := range []string{"/api/control", "/api/hub/artifacts", "/api/agent/subscribe", "/api/preview-dev/status"} {
		f.request(t, http.MethodGet, f.origin+path, nil, http.StatusNotFound)
	}
}

func TestArtideckLANBrowserArtifactRoutes(t *testing.T) {
	f := newArtideckLANBrowserFixture(t)
	body, _ := f.request(t, http.MethodGet, f.link(t, kongrpc.ArtideckLANLinkInput{}), nil, http.StatusOK)
	if !strings.Contains(body, "Original document") || !strings.Contains(body, "Other document") || strings.Contains(body, "Unregistered document") {
		t.Fatal("library did not limit the list to registered projects")
	}
	if !strings.Contains(body, `id="q"`) || !strings.Contains(body, `class="badge"`) || !strings.Contains(body, artideckLANLibraryScriptPath) {
		t.Fatalf("library missing search bar, kind badges, or filter script: %s", body)
	}
	jsBody, _ := f.request(t, http.MethodGet, f.origin+artideckLANLibraryScriptPath, nil, http.StatusOK)
	if !strings.Contains(jsBody, "data-search") {
		t.Fatalf("library filter script missing expected logic: %q", jsBody)
	}
	body, headers := f.request(t, http.MethodGet, f.origin+artideckLANFixtureDocument, nil, http.StatusOK)
	if !strings.Contains(body, `<head><script src="/_kong_artideck.js"></script>`) || headers.Get("Set-Cookie") != "" {
		t.Fatal("document shell missed the HTTP compatibility script or leaked the Hub cookie")
	}
	state := "/api/document/shared/state?at="
	f.request(t, http.MethodGet, f.origin+"/embed/document/shared", nil, http.StatusNotFound)
	for _, ref := range []string{artideckLANFixtureDocument, artideckLANFixtureOther} {
		body, _ = f.request(t, http.MethodGet, f.origin+"/embed/document/shared?at="+ref, nil, http.StatusOK)
		if body != ref {
			t.Fatalf("duplicate slug opened frame %q, want %q", body, ref)
		}
		body, _ = f.request(t, http.MethodGet, f.origin+state+"/embed"+ref+"&project=outside&key=untrusted", http.Header{"Authorization": {"Bearer other"}}, http.StatusOK)
		if strings.Contains(body, strings.ReplaceAll(url.QueryEscape(f.root), "+", "%20")) != (ref == artideckLANFixtureDocument) {
			t.Fatal("duplicate slug opened the wrong workspace")
		}
	}
	comments := f.origin + "/api/document/shared/comments?at=" + artideckLANFixtureDocument
	f.request(t, http.MethodPost, comments, http.Header{"Origin": {"http://another-host"}}, http.StatusForbidden)
	f.request(t, http.MethodPost, comments, http.Header{"Origin": {f.origin}}, http.StatusOK)

	body, _ = f.request(t, http.MethodGet, f.origin+"/api/artifacts/document/shared?at="+artideckLANFixtureDocument, nil, http.StatusOK)
	var metadata struct{ ContentBase string }
	if err := json.Unmarshal([]byte(body), &metadata); err != nil || !strings.HasPrefix(metadata.ContentBase, artideckLANContentPath) {
		t.Fatal("missing sandbox content URL")
	}
	cookieFree := f
	cookieFree.client = &http.Client{Timeout: 4 * time.Second}
	body, headers = cookieFree.request(t, http.MethodGet, f.origin+metadata.ContentBase+"index.html", http.Header{"Origin": {"null"}}, http.StatusOK)
	if !strings.Contains(body, artideckLANContentPath) || headers.Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(strings.Join(headers.Values("Content-Security-Policy"), " "), "sandbox allow-scripts") {
		t.Fatal("opaque content lost scope, CORS, or sandbox policy")
	}
	cookieFree.request(t, http.MethodGet, f.origin+artideckLANFixtureContent+"index.html", nil, http.StatusForbidden)

	body, _ = f.request(t, http.MethodGet, f.origin+"/api/artifacts/artboard/board?at="+artideckLANFixtureBoard, nil, http.StatusOK)
	_, port, _ := net.SplitHostPort(f.binding.board.Addr)
	var boardMetadata struct{ BoardPort int }
	if err := json.Unmarshal([]byte(body), &boardMetadata); err != nil || strconv.Itoa(boardMetadata.BoardPort) != port {
		t.Fatal("artboard metadata did not publish the LAN board port")
	}
	_, headers = f.request(t, http.MethodGet, f.boardOrigin+"/c"+artideckLANFixtureBoard+"/index.html", http.Header{"Sec-Fetch-Site": {"same-site"}}, http.StatusOK)
	csp := strings.Join(headers.Values("Content-Security-Policy"), " ")
	if !strings.Contains(csp, "worker-src 'none'") || !strings.Contains(csp, "frame-ancestors "+f.origin) {
		t.Fatal("artboard content did not preserve separate origin rules")
	}

	m := f.server.extMgr
	m.mu.Lock()
	rec := m.index.Items["artideck"]
	disabled := false
	rec.ProjectOverrides = map[string]kongrpc.ExtensionProjectOverride{f.otherID: {Enabled: &disabled}}
	m.index.Items["artideck"] = rec
	m.mu.Unlock()
	f.request(t, http.MethodGet, f.origin+state+artideckLANFixtureOther, nil, http.StatusNotFound)
	body, _ = f.request(t, http.MethodGet, f.origin+"/", nil, http.StatusOK)
	if strings.Contains(body, "Other document") {
		t.Fatal("library showed an artifact after access to its project was disabled")
	}
}

func TestArtideckLANLiveConnectionClosesOnNetworkLoss(t *testing.T) {
	f := newArtideckLANBrowserFixture(t)
	f.request(t, http.MethodGet, f.link(t, kongrpc.ArtideckLANLinkInput{ProjectRoot: f.root, Subpath: "document/shared"}), nil, http.StatusOK)
	origin, err := url.Parse(f.origin)
	if err != nil {
		t.Fatal(err)
	}
	req := &http.Request{Header: http.Header{"Origin": {f.origin}}}
	for _, cookie := range f.client.Jar.Cookies(origin) {
		req.AddCookie(cookie)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	socket, _, err := websocket.Dial(ctx, "ws://"+origin.Host+"/ws?at=/embed"+artideckLANFixtureDocument, &websocket.DialOptions{HTTPHeader: req.Header})
	if err != nil {
		t.Fatal(err)
	}
	defer socket.CloseNow()
	_, event, err := socket.Read(ctx)
	if err != nil || string(event) != `{"type":"doc-comments","artifact":"document/shared"}` {
		t.Fatalf("unexpected relayed event %q (%v)", event, err)
	}
	m := f.server.extMgr
	m.mu.Lock()
	changed := m.reconcileArtideckLANLocked(m.index.Items["artideck"], nil)
	state := m.artideck.lan.status
	m.mu.Unlock()
	if !changed || state.State != kongrpc.ArtideckLANNoNetwork || state.URL != "" {
		t.Fatalf("network loss did not clear its published address: %+v", state)
	}
	if _, _, err := socket.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("stream did not end when the network was removed: %v", err)
	}
	for _, addr := range []string{f.binding.hub.Addr, f.binding.board.Addr} {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			conn.Close()
			t.Fatalf("old address %s still accepts connections", addr)
		}
	}
}

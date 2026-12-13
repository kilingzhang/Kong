package explorer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// docProbeHost notes what a pane holds when it goes to load its web view:
// RuntimeReady is the first thing ensureDocView asks for.
type docProbeHost struct {
	*fakeHost
	onDocLoad func()
}

func (h docProbeHost) RuntimeReady() bool {
	h.onDocLoad()
	return false
}

func TestHTMLPreviewLoadsWebViewWithTheTextJustRead(t *testing.T) {
	fp := newFilePreviewPane()
	var seen []string
	ex := New(docProbeHost{fakeHost: newFakeHost(), onDocLoad: func() { seen = append(seen, fp.textContent) }})

	fp.path = "/remote/one.html"
	fp.applyLoadResult(ex, classifyLoadedTextBytes(fp.path, 10, fp.modTime, []byte("<p>one</p>"), false))
	fp.path = "/remote/two.html"
	fp.applyLoadResult(ex, classifyLoadedTextBytes(fp.path, 10, fp.modTime, []byte("<p>two</p>"), false))

	if want := []string{"<p>one</p>", "<p>two</p>"}; !slices.Equal(seen, want) {
		t.Fatalf("web view loaded with %q, want %q", seen, want)
	}
}

func TestHTMLPreviewSelectsLocalDiskOrRemoteProxy(t *testing.T) {
	page := filepath.Join(t.TempDir(), "page.html")
	if err := os.WriteFile(page, []byte("<p>local</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	fp := newFilePreviewPane()
	fp.path = page

	local := newFakeHost()
	if proxy, isLocal := New(local).htmlPreviewFileProxy(fp); proxy == nil || !isLocal {
		t.Fatalf("local on-disk HTML: got (proxy!=nil:%v, isLocal:%v), want (true, true)", proxy != nil, isLocal)
	}

	// A phone, or a window on another host, may hold the same path: must proxy to that host, never read local disk.
	remote := newFakeHost()
	remote.usesGateway = true
	if proxy, isLocal := New(remote).htmlPreviewFileProxy(fp); proxy == nil || isLocal {
		t.Fatalf("remote HTML: got (proxy!=nil:%v, isLocal:%v), want (true, false)", proxy != nil, isLocal)
	}

	// Local virtual buffer without a file on disk falls back to inline LoadHTML.
	fp.path = filepath.Join(t.TempDir(), "missing.html")
	if proxy, isLocal := New(local).htmlPreviewFileProxy(fp); proxy != nil || isLocal {
		t.Fatalf("missing local HTML: got (proxy!=nil:%v, isLocal:%v), want (false, false)", proxy != nil, isLocal)
	}
}

func TestHTMLPreviewMountResolvesRelativeAssetsAndEnforcesMIME(t *testing.T) {
	reg := newHTMLPreviewRegistry()
	rootDir, entryRel, ok := resolveHTMLPreviewMount("/Users/dev/p1", "/Users/dev/p1/docs/01-guide/site-map/index.html")
	if !ok || rootDir != "/Users/dev/p1" || entryRel != "docs/01-guide/site-map/index.html" {
		t.Fatalf("resolveHTMLPreviewMount = (%q, %q, %v)", rootDir, entryRel, ok)
	}

	files := map[string]struct {
		ct   string
		body string
	}{
		"/Users/dev/p1/docs/01-guide/site-map/index.html": {ct: "application/octet-stream", body: "<link rel=stylesheet href=style.css>"},
		"/Users/dev/p1/docs/01-guide/site-map/style.css":  {ct: "text/plain", body: "body{color:red}"},
		"/Users/dev/p1/docs/01-guide/site-map/app.mjs":    {ct: "application/octet-stream", body: "export const ok = 1;"},
		"/Users/dev/p1/docs/assets/底图 1.png":               {ct: "application/octet-stream", body: "PNGDATA"},
	}

	var gotCondHeaders bool
	caller := new(int)
	m := reg.Mount("dev-remote", false, rootDir, entryRel, caller, func(_ context.Context, w http.ResponseWriter, r *http.Request, serverID, remotePath string) error {
		if serverID != "dev-remote" {
			t.Errorf("serverID = %q, want dev-remote", serverID)
		}
		if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
			gotCondHeaders = true
		}
		f, exists := files[remotePath]
		if !exists {
			http.NotFound(w, r)
			return nil
		}
		w.Header().Set("Content-Type", f.ct)
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(f.body))
		}
		return nil
	})
	defer m.Close()

	baseURL, err := url.Parse(m.URL())
	if err != nil {
		t.Fatalf("invalid mount URL %q: %v", m.URL(), err)
	}
	if baseURL.Scheme != htmlPreviewScheme || baseURL.Path != "/docs/01-guide/site-map/index.html" {
		t.Fatalf("unexpected base URL %q", m.URL())
	}

	for _, tc := range []struct {
		ref      string
		wantCT   string
		wantBody string
	}{
		{"./style.css?v=2", "text/css; charset=utf-8", "body{color:red}"},
		{"app.mjs", "text/javascript; charset=utf-8", "export const ok = 1;"},
		{"../../assets/%E5%BA%95%E5%9B%BE%201.png", "image/png", "PNGDATA"},
		{"./", "text/html; charset=utf-8", "<link rel=stylesheet href=style.css>"},
	} {
		rel, err := url.Parse(tc.ref)
		if err != nil {
			t.Fatalf("parse ref %q: %v", tc.ref, err)
		}
		target := baseURL.ResolveReference(rel).String()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("If-None-Match", `"stale"`)
		req.Header.Set("If-Modified-Since", "Mon, 01 Jan 2024 00:00:00 GMT")
		rec := httptest.NewRecorder()
		reg.serve(rec, req, caller)

		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", tc.ref, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != tc.wantCT {
			t.Fatalf("%s: Content-Type = %q, want %q", tc.ref, got, tc.wantCT)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s: Cache-Control = %q, want no-store", tc.ref, got)
		}
		if rec.Body.String() != tc.wantBody {
			t.Fatalf("%s: body = %q, want %q", tc.ref, rec.Body.String(), tc.wantBody)
		}
	}
	if gotCondHeaders {
		t.Fatal("conditional cache headers were forwarded to file proxy")
	}
}

func TestHTMLPreviewMountServesLocalDiskAcrossWorkspaceDirs(t *testing.T) {
	repo := t.TempDir()
	pageDir := filepath.Join(repo, "docs", "map")
	sharedDir := filepath.Join(repo, "docs", "shared")
	if err := os.MkdirAll(pageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(pageDir, "index.html")
	if err := os.WriteFile(indexPath, []byte(`<link rel="stylesheet" href="../shared/theme.css">`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedDir, "theme.css"), []byte(`body{background:#111}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pageDir, "data.json"), []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatal(err)
	}

	rootDir, entryRel, ok := resolveHTMLPreviewMount(repo, indexPath)
	if !ok {
		t.Fatal("resolveHTMLPreviewMount failed for local repo file")
	}
	reg := newHTMLPreviewRegistry()
	caller := new(int)
	m := reg.Mount("local", true, rootDir, entryRel, caller, serveLocalHTMLFile)
	defer m.Close()

	baseURL, err := url.Parse(m.URL())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		ref      string
		wantCode int
		wantCT   string
		wantBody string
	}{
		{"../shared/theme.css", http.StatusOK, "text/css; charset=utf-8", "body{background:#111}"},
		{"./data.json", http.StatusOK, "application/json; charset=utf-8", `{"ok":true}`},
		{"missing.css", http.StatusNotFound, "", ""},
	} {
		rel, _ := url.Parse(tc.ref)
		rec := httptest.NewRecorder()
		reg.serve(rec, httptest.NewRequest(http.MethodGet, baseURL.ResolveReference(rel).String(), nil), caller)
		if rec.Code != tc.wantCode {
			t.Fatalf("%s: status = %d, want %d", tc.ref, rec.Code, tc.wantCode)
		}
		if tc.wantCode == http.StatusOK {
			if got := rec.Header().Get("Content-Type"); got != tc.wantCT {
				t.Fatalf("%s: Content-Type = %q, want %q", tc.ref, got, tc.wantCT)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("%s: Cache-Control = %q, want no-store", tc.ref, got)
			}
			if rec.Body.String() != tc.wantBody {
				t.Fatalf("%s: body = %q, want %q", tc.ref, rec.Body.String(), tc.wantBody)
			}
		}
	}
}

func TestHTMLPreviewMountBlocksUnauthorizedCallersMethodsAndEscapes(t *testing.T) {
	reg := newHTMLPreviewRegistry()
	var fetched []string
	callerA := new(int)
	callerB := new(int)
	m := reg.Mount("dev-remote", false, "/Users/dev/p1", "docs/index.html", callerA, func(_ context.Context, w http.ResponseWriter, r *http.Request, _, remotePath string) error {
		fetched = append(fetched, remotePath)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
		return nil
	})

	// Unauthorized callers (nil or different page) are rejected.
	for _, caller := range []any{nil, callerB} {
		rec := httptest.NewRecorder()
		reg.serve(rec, httptest.NewRequest(http.MethodGet, m.URL(), nil), caller)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("unauthorized caller status = %d, want 404", rec.Code)
		}
	}

	// Non-GET/HEAD methods are rejected.
	rec := httptest.NewRecorder()
	reg.serve(rec, httptest.NewRequest(http.MethodPost, m.URL(), strings.NewReader("x")), callerA)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}

	// Path traversal stays strictly confined under rootDir; backslashes and null bytes are rejected.
	if got, ok := m.ResolveURLPath("/../../../../etc/passwd"); !ok || got != "/Users/dev/p1/etc/passwd" {
		t.Fatalf("traversal resolved to (%q, %v), must stay under /Users/dev/p1", got, ok)
	}
	if _, ok := m.ResolveURLPath("/docs/..\\secret"); ok {
		t.Fatal("backslash path should be rejected")
	}
	if _, ok := m.ResolveURLPath("/docs/a\x00b"); ok {
		t.Fatal("null-byte path should be rejected")
	}
	if len(fetched) != 0 {
		t.Fatalf("proxy should not have been called for rejected requests, got %v", fetched)
	}

	// Closing the mount stops serving it.
	m.Close()
	rec = httptest.NewRecorder()
	reg.serve(rec, httptest.NewRequest(http.MethodGet, m.URL(), nil), callerA)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("closed mount status = %d, want 404", rec.Code)
	}
}

func TestHTMLPreviewMountOutsideProjectRootAndWindowsPaths(t *testing.T) {
	// Outside project root falls back to the HTML file's parent directory.
	rootDir, entryRel, ok := resolveHTMLPreviewMount("/Users/dev/other", "/tmp/report/index.html")
	if !ok || rootDir != "/tmp/report" || entryRel != "index.html" {
		t.Fatalf("outside project root = (%q, %q, %v)", rootDir, entryRel, ok)
	}

	// Windows remote paths keep backslashes when mapping back to remote disk paths.
	winRoot, winEntry, ok := resolveHTMLPreviewMount(`C:\Users\dev\repo`, `C:\Users\dev\repo\docs\map\index.html`)
	if !ok || winRoot != `C:\Users\dev\repo` || winEntry != "docs/map/index.html" {
		t.Fatalf("windows mount = (%q, %q, %v)", winRoot, winEntry, ok)
	}
	reg := newHTMLPreviewRegistry()
	m := reg.Mount("win-node", false, winRoot, winEntry, new(int), func(context.Context, http.ResponseWriter, *http.Request, string, string) error {
		return nil
	})
	defer m.Close()
	if got, ok := m.ResolveURLPath("/docs/map/style.css"); !ok || got != `C:\Users\dev\repo\docs\map\style.css` {
		t.Fatalf("windows ResolveURLPath = (%q, %v)", got, ok)
	}
}

func TestHTMLPreviewNavigationRules(t *testing.T) {
	fh := newFakeHost()
	fh.usesGateway = true
	ex := New(fh)
	fh.ex = ex

	fp := newFilePreviewPane()
	fp.blockID = "fp-1"
	fp.serverID = "dev-remote"
	fp.projectRoot = "/Users/dev/p1"
	fp.path = "/Users/dev/p1/docs/01-guide/site-map/index.html"

	reg := newHTMLPreviewRegistry()
	m := reg.Mount(fp.serverID, false, fp.projectRoot, "docs/01-guide/site-map/index.html", new(int), func(context.Context, http.ResponseWriter, *http.Request, string, string) error {
		return nil
	})
	defer m.Close()
	fp.richView.docMount = m

	base, _ := url.Parse(m.URL())

	// Same-mount HTML and fragment navigation stay in the WebView.
	hashURL := base.ResolveReference(&url.URL{Fragment: "heart/8"})
	if !ex.handleHTMLPreviewNavigate(fp, hashURL, true) {
		t.Fatal("same-file hash navigation should stay in the WebView")
	}
	otherHTML := base.ResolveReference(&url.URL{Path: "other.html"})
	if !ex.handleHTMLPreviewNavigate(fp, otherHTML, true) {
		t.Fatal("relative HTML navigation should stay in the WebView")
	}

	// User-clicked non-HTML sibling link opens in Kong's Right Panel preview.
	mdURL := base.ResolveReference(&url.URL{Path: "../decisions.md"})
	if ex.handleHTMLPreviewNavigate(fp, mdURL, true) {
		t.Fatal("user-clicked Markdown link should open in Kong preview instead of raw WebView navigation")
	}
	if len(fh.openedRightPanel) != 1 || fh.openedRightPanel[0].Path != "/Users/dev/p1/docs/01-guide/decisions.md" || fh.openedRightPanel[0].ServerID != "dev-remote" {
		t.Fatalf("openedRightPanel = %+v, want decisions.md on dev-remote", fh.openedRightPanel)
	}

	// target="_blank" relative link also opens in Right Panel preview.
	ex.openHTMLPreviewRelativeFile(fp, mdURL)
	if len(fh.openedRightPanel) != 2 {
		t.Fatalf("expected target=_blank relative file to open in Right Panel, got %d opens", len(fh.openedRightPanel))
	}

	// Cross-mount token is blocked.
	foreign, _ := url.Parse("kong-file://0000000000000000/docs/01-guide/decisions.md")
	if ex.handleHTMLPreviewNavigate(fp, foreign, true) {
		t.Fatal("cross-mount kong-file URL must be blocked")
	}
	ex.openHTMLPreviewRelativeFile(fp, foreign)
	if len(fh.openedRightPanel) != 2 {
		t.Fatalf("cross-mount URL should not open in Right Panel, got %d opens", len(fh.openedRightPanel))
	}
}

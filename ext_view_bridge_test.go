package main

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
)

func TestExtViewBridgeForwardsAppAcceptLanguage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test")
	}

	ghSrv := startMockRyugiRegistryForUI(t, "1.102.9")
	t.Setenv("KONG_RYUGI_UPSTREAM_API_URL", ghSrv.URL)
	t.Setenv("KONG_RYUGI_NPM_REGISTRY_URL", ghSrv.URL)

	_, cli, _, cleanup := startIsolatedTestKongd(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var instOut kongd.PluginInstallOutput
	if _, err := cli.Call(ctx, "plugin.install", kongd.PluginInstallInput{
		ID:          "ryugi",
		Source:      "ryugi",
		AutoGrant:   true,
		SkipPrewarm: true,
	}, &instOut); err != nil {
		t.Fatalf("plugin.install: %v", err)
	}

	var mu sync.Mutex
	var gotHeaders []string
	hubBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotHeaders = append(gotHeaders, r.Header.Get("Accept-Language"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, "<html><body>ok</body></html>")
	}))
	defer hubBackend.Close()
	hubParsed, _ := url.Parse(hubBackend.URL)
	_, hubPortStr, _ := net.SplitHostPort(hubParsed.Host)

	projRoot := t.TempDir()
	stateFile := filepath.Join(projRoot, ".ryugi", "artifacts", ".state", "server-info")
	if err := os.MkdirAll(filepath.Dir(stateFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile, []byte(fmt.Sprintf(`{"url":%q,"port":%s}`, hubBackend.URL+"/?key=testkey", hubPortStr)), 0o644); err != nil {
		t.Fatal(err)
	}

	var ticketOut kongd.PluginIssueViewTicketOutput
	if _, err := cli.Call(ctx, "plugin.view_ticket", kongd.PluginIssueViewTicketInput{
		PluginID:    "ryugi",
		ProjectRoot: projRoot,
		RouteKind:   "hub",
		Subpath:     "document/locale-check",
	}, &ticketOut); err != nil {
		t.Fatalf("plugin.view_ticket: %v", err)
	}

	var bridge extViewBridge
	defer bridge.ClosePlugin("")
	bridge.SetLocale("zh-Hans")

	hubURLStr, err := bridge.ensureOriginURL(
		func(string) *kongd.Client { return cli },
		localServerID,
		kongd.PluginIssueViewTicketInput{PluginID: "ryugi", ProjectRoot: projRoot, RouteKind: "hub", Subpath: "document/locale-check"},
		ticketOut,
	)
	if err != nil {
		t.Fatalf("ensureOriginURL: %v", err)
	}

	fetch := func(reqAcceptLang string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, hubURLStr, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept-Language", reqAcceptLang)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("unexpected status %d", resp.StatusCode)
		}
	}

	// Client browser sends English, but Kong app locale is zh-Hans -> upstream receives zh-CN.
	fetch("en-US,en;q=0.9")
	// Switch Kong app locale to English -> upstream switches immediately to en-US even if browser sends zh-CN.
	bridge.SetLocale("en")
	fetch("zh-CN,zh;q=0.9")

	mu.Lock()
	defer mu.Unlock()
	if len(gotHeaders) != 2 {
		t.Fatalf("expected 2 requests, got %d (%v)", len(gotHeaders), gotHeaders)
	}
	if gotHeaders[0] != "zh-CN,zh;q=0.9,en;q=0.8" {
		t.Fatalf("first Accept-Language = %q, want zh-CN,zh;q=0.9,en;q=0.8", gotHeaders[0])
	}
	if gotHeaders[1] != "en-US,en;q=0.9" {
		t.Fatalf("second Accept-Language = %q, want en-US,en;q=0.9", gotHeaders[1])
	}
}

func TestExtensionPreviewFollowsAppLanguageSwitch(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	wl := a.ensureLayout()
	blk := wl.Blocks[wl.activeWindow().FocusedBlockID]
	blk.SessionID = "locale-session"

	card := agentsvc.ArtifactCardMeta{PluginID: "ryugi", Kind: "document", Slug: "spec", ProjectRoot: t.TempDir()}
	preview := a.extensionArtifactPreviewFor(blk.ID, localServerID, card)
	inlinePage := a.ensureInlineRyugiPreview(preview, a.inlineRyugiArtifactKey(preview))
	a.navigateRightPanelBrowser(inlinePage.surface, "http://127.0.0.1:41001/document/spec")

	mobileSurf := &rightPanelSurface{Kind: rpKindBrowser, ExtensionPreview: preview}
	a.extUI.mobilePreview = mobileSurf
	a.navigateRightPanelBrowser(mobileSurf, "http://127.0.0.1:41001/document/spec")

	plainSurf := &rightPanelSurface{ID: "plain", Kind: rpKindBrowser}
	a.rightPanels["rp-1"] = &rightPanelPane{surfaces: []*rightPanelSurface{plainSurf}}
	a.navigateRightPanelBrowser(plainSurf, "https://example.com")

	if inlinePage.surface.ExtensionLocale != "en-US" || mobileSurf.ExtensionLocale != "en-US" {
		t.Fatalf("initial ExtensionLocale = (%q, %q), want en-US", inlinePage.surface.ExtensionLocale, mobileSurf.ExtensionLocale)
	}
	if plainSurf.ExtensionLocale != "" {
		t.Fatalf("non-extension browser surface got ExtensionLocale=%q", plainSurf.ExtensionLocale)
	}

	a.setLanguage("zh-Hans")
	if got := a.extUI.bridge.AcceptLanguageHeader(); got != "zh-CN,zh;q=0.9,en;q=0.8" {
		t.Fatalf("bridge Accept-Language = %q, want zh-CN,zh;q=0.9,en;q=0.8", got)
	}
	if inlinePage.surface.ExtensionLocale != "zh-CN" || mobileSurf.ExtensionLocale != "zh-CN" {
		t.Fatalf("after zh-Hans switch ExtensionLocale = (%q, %q), want zh-CN", inlinePage.surface.ExtensionLocale, mobileSurf.ExtensionLocale)
	}
	if plainSurf.ExtensionLocale != "" {
		t.Fatalf("non-extension browser surface mutated on language switch: %q", plainSurf.ExtensionLocale)
	}

	// Editing a remote host's preferences must not flip local Ryugi preview language.
	a.settings.editingRemotePrefsID = "remote-1"
	a.settings.localLocaleOverride = "zh-Hans"
	a.setLanguage("en")
	if inlinePage.surface.ExtensionLocale != "zh-CN" || a.extUI.bridge.AcceptLanguageHeader() != "zh-CN,zh;q=0.9,en;q=0.8" {
		t.Fatalf("remote prefs edit changed local extension locale: surface=%q header=%q",
			inlinePage.surface.ExtensionLocale, a.extUI.bridge.AcceptLanguageHeader())
	}

	// Clearing remote edit mode and switching local language back to English updates immediately.
	a.settings.editingRemotePrefsID = ""
	a.settings.localLocaleOverride = ""
	a.setLanguage("en")
	if inlinePage.surface.ExtensionLocale != "en-US" || mobileSurf.ExtensionLocale != "en-US" || a.extUI.bridge.AcceptLanguageHeader() != "en-US,en;q=0.9" {
		t.Fatalf("after en switch: inline=%q mobile=%q header=%q",
			inlinePage.surface.ExtensionLocale, mobileSurf.ExtensionLocale, a.extUI.bridge.AcceptLanguageHeader())
	}
}

func TestMobileExtensionPreviewDoesNotDoubleSafeTop(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	a.extUI.mobilePreview = &rightPanelSurface{
		Kind:       rpKindBrowser,
		Title:      "document / test",
		BrowserErr: "preview placeholder",
	}

	const safeTop = float32(62)
	tt := ui.NewTesterWith(a.view, 440, 956, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
	})
	tt.SetScale(2)
	tt.SetInsets(safeTop, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	backBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().NavBack())
	if !ok {
		t.Fatalf("expected Back button in mobile extension preview, texts=%v", tt.Texts())
	}
	// Floating Back control sits directly below SafeTop=62 (at y=68) instead of
	// double-padding SafeTop to y=126 or wasting a full-width 48pt header bar.
	if topGap := backBtn.Bounds.Y - safeTop; topGap < 4 || topGap > 10 {
		t.Fatalf("mobile extension preview Back button misaligned with SafeTop: Back.Y=%.1f (safeTop=%.1f, gap=%.1f)",
			backBtn.Bounds.Y, safeTop, topGap)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().RpBrowserReload()); !ok {
		t.Fatalf("expected floating Reload button in mobile extension preview, texts=%v", tt.Texts())
	}
	if tt.HasText("document / test") {
		t.Fatalf("immersive mobile preview should not render redundant title bar text, texts=%v", tt.Texts())
	}
}

func TestExtViewBridgeGzipAndPooledTransport(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test")
	}

	ghSrv := startMockRyugiRegistryForUI(t, "1.102.9")
	t.Setenv("KONG_RYUGI_UPSTREAM_API_URL", ghSrv.URL)
	t.Setenv("KONG_RYUGI_NPM_REGISTRY_URL", ghSrv.URL)

	_, cli, _, cleanup := startIsolatedTestKongd(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var instOut kongd.PluginInstallOutput
	if _, err := cli.Call(ctx, "plugin.install", kongd.PluginInstallInput{
		ID:          "ryugi",
		Source:      "ryugi",
		AutoGrant:   true,
		SkipPrewarm: true,
	}, &instOut); err != nil {
		t.Fatalf("plugin.install: %v", err)
	}

	rawBundle := strings.Repeat("export const editorChunk = 'ryugi-document-editor';\n", 1000)
	hubBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		_, _ = io.WriteString(w, rawBundle)
	}))
	defer hubBackend.Close()
	hubParsed, _ := url.Parse(hubBackend.URL)
	_, hubPortStr, _ := net.SplitHostPort(hubParsed.Host)

	projRoot := t.TempDir()
	stateFile := filepath.Join(projRoot, ".ryugi", "artifacts", ".state", "server-info")
	if err := os.MkdirAll(filepath.Dir(stateFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile, []byte(fmt.Sprintf(`{"url":%q,"port":%s}`, hubBackend.URL+"/?key=testkey", hubPortStr)), 0o644); err != nil {
		t.Fatal(err)
	}

	var ticketOut kongd.PluginIssueViewTicketOutput
	if _, err := cli.Call(ctx, "plugin.view_ticket", kongd.PluginIssueViewTicketInput{
		PluginID:    "ryugi",
		ProjectRoot: projRoot,
		RouteKind:   "hub",
		Subpath:     "assets/editor.js",
	}, &ticketOut); err != nil {
		t.Fatalf("plugin.view_ticket: %v", err)
	}

	var bridge extViewBridge
	defer bridge.ClosePlugin("")
	jsURL, err := bridge.ensureOriginURL(
		func(string) *kongd.Client { return cli },
		localServerID,
		kongd.PluginIssueViewTicketInput{PluginID: "ryugi", ProjectRoot: projRoot, RouteKind: "hub", Subpath: "assets/editor.js"},
		ticketOut,
	)
	if err != nil {
		t.Fatalf("ensureOriginURL: %v", err)
	}

	bridgeKey := [3]string{localServerID, "ryugi", projRoot}
	if !bridge.HasInstance(bridgeKey) {
		t.Fatal("missing bridge instance")
	}
	tr1 := bridge.HTTPTransportForTest(bridgeKey, cli)
	tr2 := bridge.HTTPTransportForTest(bridgeKey, cli)
	if tr1 == nil || tr1 != tr2 || tr1.DisableKeepAlives {
		t.Fatalf("expected shared keep-alive transport per client, got tr1=%p tr2=%p disableKeepAlives=%v", tr1, tr2, tr1 != nil && tr1.DisableKeepAlives)
	}

	// Send Accept-Encoding: gzip explicitly (disable auto-decompression on test client)
	// to verify kongd gzips the large JS bundle and extViewBridge passes it through compressed.
	rawClient := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	req, err := http.NewRequest(http.MethodGet, jsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	resp, err := rawClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	compressed, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if len(compressed) >= len(rawBundle)/4 {
		t.Fatalf("expected strong gzip compression: compressed=%d raw=%d", len(compressed), len(rawBundle))
	}
	gr, err := gzip.NewReader(strings.NewReader(string(compressed)))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer gr.Close()
	decoded, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("gunzip read: %v", err)
	}
	if string(decoded) != rawBundle {
		t.Fatalf("decoded length=%d, want %d", len(decoded), len(rawBundle))
	}
}

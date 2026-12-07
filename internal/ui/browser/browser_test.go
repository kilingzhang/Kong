package browser

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

func TestLoadErrorMatchingAndRenderProcessGone(t *testing.T) {
	ctrl := New(newFakeHost())
	s := &PageSurface{BrowserURL: "https://example.com/docs"}

	for _, ignored := range []*mygo.LoadError{
		{URL: s.BrowserURL, Code: -999, Description: "cancelled"},
		{URL: s.BrowserURL, Code: 102, Description: "interrupted"},
		{URL: "https://example.com/other", Code: -1004},
	} {
		if matchesLoadError(s, ignored) {
			t.Fatalf("expected %+v to be ignored", ignored)
		}
	}
	for _, errURL := range []string{"", s.BrowserURL, s.BrowserURL + "/"} {
		if !matchesLoadError(s, &mygo.LoadError{URL: errURL, Code: -1004, Description: "Could not connect"}) {
			t.Fatalf("expected load error for URL %q to match", errURL)
		}
	}

	for want := 1; want <= 2; want++ {
		ctrl.handleRenderProcessGone(s, nil, "terminated")
		if s.BrowserCrashRecoveries != want || s.BrowserErr != "" {
			t.Fatalf("recovery %d: got recoveries=%d err=%q", want, s.BrowserCrashRecoveries, s.BrowserErr)
		}
	}
	ctrl.handleRenderProcessGone(s, nil, "terminated")
	if s.BrowserErr == "" {
		t.Fatal("expected a third crash to surface BrowserErr with retry UI")
	}
}

func TestWindowOpenPolicy(t *testing.T) {
	type wantOpen struct {
		url    string
		mobile bool
	}
	openCase := func(t *testing.T, name string, desktop bool, req mygo.WindowOpenRequest, want *wantOpen) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			fh := newFakeHost()
			fh.desktop = desktop
			ctrl := New(fh)
			s := &PageSurface{
				BrowserURL:           "http://localhost:3000/",
				BrowserNodeID:        "remote-node",
				BrowserAnchorBlockID: "blk-remote",
			}
			var baseMobile *PageSurface
			if !desktop {
				baseMobile = s
				ctrl.MobilePreview = s
			}
			if opts := ctrl.handleBrowserWindowOpen(s, req); opts != nil {
				t.Fatalf("expected nil WindowOptions, got %+v", opts)
			}
			pages := fh.openedBrowserPages
			if want == nil {
				if len(pages) != 0 || ctrl.MobilePreview != baseMobile {
					t.Fatalf("expected blocked popup, got desktopPages=%d mobile=%v", len(pages), ctrl.MobilePreview)
				}
				return
			}
			var got *PageSurface
			if want.mobile {
				if len(pages) != 0 || ctrl.MobilePreview == baseMobile ||
					len(ctrl.MobilePreviewBack) != 1 || ctrl.MobilePreviewBack[0] != baseMobile {
					t.Fatalf("expected new mobile page stacked, got pages=%d back=%v", len(pages), ctrl.MobilePreviewBack)
				}
				got = ctrl.MobilePreview
			} else {
				if len(pages) != 1 || pages[0].anchorBlockID != "blk-remote" {
					t.Fatalf("expected 1 desktop page anchored to blk-remote, got %+v", pages)
				}
				got = pages[0].page
			}
			if got.BrowserURL != want.url || got.BrowserNodeID != "remote-node" || got.BrowserAnchorBlockID != "blk-remote" {
				t.Fatalf("opened page = %+v, want url=%q", got, want.url)
			}
		})
	}

	openCase(t, "desktop_user_initiated", true,
		mygo.WindowOpenRequest{URL: "https://example.com/docs", UserInitiated: true},
		&wantOpen{url: "https://example.com/docs"})
	openCase(t, "desktop_uninitiated_blocked", true,
		mygo.WindowOpenRequest{URL: "https://example.com/popup", UserInitiated: false}, nil)
	openCase(t, "mobile_uninitiated_allowed", false,
		mygo.WindowOpenRequest{URL: "https://github.com/login/oauth/authorize", UserInitiated: false},
		&wantOpen{url: "https://github.com/login/oauth/authorize", mobile: true})
	for _, bad := range []string{"file:///etc/passwd", "javascript:alert(1)", "data:text/html,hi", "ssh://host", "https://"} {
		openCase(t, "rejects_"+bad, true, mygo.WindowOpenRequest{URL: bad, UserInitiated: true}, nil)
	}
}

func TestWillNavigatePolicy(t *testing.T) {
	s := &PageSurface{BrowserURL: "https://github.com/login/oauth/authorize", BrowserNodeID: "remote-node"}
	check := func(name, rawURL string, userInitiated, wantPrevented bool, wantBridges int) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			fh := newFakeHost()
			fh.hasActiveKongd = true
			ev := &mygo.NavigateEvent{URL: rawURL, UserInitiated: userInitiated}
			New(fh).handleBrowserWillNavigate(s, ev)
			if ev.DefaultPrevented() != wantPrevented {
				t.Fatalf("DefaultPrevented() = %v, want %v (url=%q)", ev.DefaultPrevented(), wantPrevented, rawURL)
			}
			if len(fh.openedBrowserPages) != 0 {
				t.Fatalf("expected no new pages, got %+v", fh.openedBrowserPages)
			}
			if len(fh.bridgedPorts) != wantBridges {
				t.Fatalf("bridgedPorts = %+v, want %d", fh.bridgedPorts, wantBridges)
			}
		})
	}

	check("cross_origin_http_allowed", "https://example.com/page", true, false, 0)
	const callback = "http://127.0.0.1:27319/api/cloud/callback?code=abc"
	check("oauth_callback_loopback_bridged", callback, false, true, 1)
	if s.BrowserURL != callback || s.BrowserDraft != callback || s.BrowserBridgedOrigin != "http://127.0.0.1:57319" {
		t.Fatalf("expected logical URL kept over bridged origin, got url=%q draft=%q origin=%q",
			s.BrowserURL, s.BrowserDraft, s.BrowserBridgedOrigin)
	}
	check("active_bridge_origin_not_rebridged", "http://127.0.0.1:57319/api/cloud/callback/done", false, false, 0)
	check("file_blocked", "file:///etc/passwd", true, true, 0)
	check("js_blocked", "javascript:alert(1)", true, true, 0)
	check("data_blocked", "data:text/html,x", true, true, 0)
}

func TestMobileBrowserStack(t *testing.T) {
	fh := newFakeHost()
	fh.desktop = false
	ctrl := New(fh)
	if !ctrl.Open("blk-1", "node-a", "https://example.com/first") {
		t.Fatal("expected first mobile Open to succeed")
	}
	first := ctrl.MobilePreview
	if !ctrl.Open("blk-1", "node-a", "https://github.com/login") {
		t.Fatal("expected second mobile Open to succeed")
	}
	if ctrl.MobilePreview == first || len(ctrl.MobilePreviewBack) != 1 || ctrl.MobilePreviewBack[0] != first {
		t.Fatalf("expected first page pushed back, top=%v back=%v", ctrl.MobilePreview, ctrl.MobilePreviewBack)
	}

	tx := locales.In("en")
	tt := ui.NewTester(func(uc *ui.Context) {
		p := kit.Colors(uc.Theme().Dark)
		ctrl.RenderMobilePreview(uc, uc.Theme(), p, kit.ViewportProfile{SafeTop: 44})
	}, 390, 844)
	tt.Frame()
	if !tt.HasText("github.com") {
		t.Fatalf("expected header to show the host, texts=%v", tt.Texts())
	}
	for _, label := range []string{tx.NavBack(), tx.RpBrowserReload(), tx.RpBrowserOpenExternal()} {
		if _, ok := tt.AccessByRole(ui.RoleButton, label); !ok {
			t.Fatalf("expected mobile browser control %q", label)
		}
	}

	ctrl.CloseMobilePreview()
	if ctrl.MobilePreview != first || len(ctrl.MobilePreviewBack) != 0 {
		t.Fatalf("expected close to restore the first page, top=%v back=%v", ctrl.MobilePreview, ctrl.MobilePreviewBack)
	}

	for range maxMobileBrowserBackStack + 3 {
		ctrl.Open("blk-1", "node-a", "https://example.com/more")
	}
	if len(ctrl.MobilePreviewBack) != maxMobileBrowserBackStack {
		t.Fatalf("back stack = %d, want capped at %d", len(ctrl.MobilePreviewBack), maxMobileBrowserBackStack)
	}
}

func TestOpenReusesTheTabAlreadyOnThePage(t *testing.T) {
	fh := newFakeHost()
	fh.desktop = true
	ctrl := New(fh)
	for _, tc := range []struct {
		server, url string
		pages       int
	}{
		{"node-a", "https://example.com", 1},
		{"node-a", "https://Example.com/", 1},
		{"node-a", "https://example.com/docs", 2},
		{"node-b", "https://example.com", 3},
		{"node-a", "https://example.com/docs", 3},
	} {
		if !ctrl.Open("blk-1", tc.server, tc.url) || len(fh.rpPages) != tc.pages {
			t.Fatalf("after %s on %s: %d pages, want %d", tc.url, tc.server, len(fh.rpPages), tc.pages)
		}
	}
}

func TestLoopbackBridgeSharedAcrossTabs(t *testing.T) {
	fh := newFakeHost()
	fh.hasActiveKongd = true
	ctrl := New(fh)
	tab1 := &PageSurface{BrowserNodeID: "node-1"}
	tab2 := &PageSurface{BrowserNodeID: "node-1"}
	fh.rpPages = []*PageSurface{tab1, tab2}

	if _, err := ctrl.ensureLoopbackBridge(tab1, "node-1", 3000, "/", "http://localhost:3000/"); err != nil {
		t.Fatalf("tab1 bridge failed: %v", err)
	}
	if _, err := ctrl.ensureLoopbackBridge(tab2, "node-1", 3000, "/next", "http://localhost:3000/next"); err != nil {
		t.Fatalf("tab2 bridge failed: %v", err)
	}

	ctrl.Destroy(tab1)
	if len(fh.closedBridgePorts) != 0 {
		t.Fatalf("expected shared bridge kept open while tab2 uses it, closed=%v", fh.closedBridgePorts)
	}
	ctrl.Destroy(tab2)
	if len(fh.closedBridgePorts) != 1 || fh.closedBridgePorts[0] != (loopbackCall{nodeID: "node-1", port: 3000}) {
		t.Fatalf("expected shared bridge closed after last tab releases it, closed=%v", fh.closedBridgePorts)
	}
}

func TestPanelBindsRemoteServerAndRendersTouchServerPills(t *testing.T) {
	ctrl := New(newFakeHost())
	page := &PageSurface{}
	tx := locales.In("en")
	tester := ui.NewTesterWith(func(uc *ui.Context) {
		p := kit.Colors(uc.Theme().Dark)
		ctrl.RenderPanel(uc, page, PanelOpts{
			Theme: uc.Theme(), Palette: p, SecondaryTone: p.Muted, TertiaryTone: p.Muted,
			PopoverBorder: p.Border, HeaderHairline: p.Border, SegmentTrackBg: p.SurfaceSubtle,
			Tx: tx, SurfaceID: "rp-b-remote", ServerID: "@mac-studio",
			AnchorBlockID: "chat-remote-1", HostLabel: "Mac Studio",
			DevServerPorts: []int{3000},
		})
	}, 402, 874, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}, Dark: false})
	tester.Frame()

	if page.BrowserNodeID != "@mac-studio" || page.BrowserAnchorBlockID != "chat-remote-1" {
		t.Fatalf("expected the panel to bind server and anchor, got %q %q", page.BrowserNodeID, page.BrowserAnchorBlockID)
	}
	pill, ok := tester.AccessByRole(ui.RoleButton, "Mac Studio · http://localhost:3000")
	if !ok {
		t.Fatalf("expected remote host-prefixed server pill; texts=%v", tester.Texts())
	}
	if pill.Bounds.H < 34 {
		t.Fatalf("expected >=34pt touch server pill height, got %.1f", pill.Bounds.H)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if f, err := os.Create(filepath.Join(dir, "browser-remote-pills-402.png")); err == nil {
				_ = png.Encode(f, tester.Image())
				_ = f.Close()
			}
		}
	}
}

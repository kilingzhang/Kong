package extensions

import (
	"context"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestActionWindowOptionsAndVersionReload(t *testing.T) {
	opts := ActionWindowOptions("artideck", kongrpc.ExtensionSidebarAction{ID: "home", Label: "Artideck"})
	if !opts.DisableFullScreen || opts.StateKey != "extension/artideck/home" || opts.Title != "Artideck" {
		t.Fatalf("unexpected ActionWindowOptions: %+v", opts)
	}

	fh := newFakeHost()
	updates := make(chan func(), 4)
	fh.postUIFn = func(fn func()) { updates <- fn }
	fh.callNodeFn = func(_ context.Context, _ string, method string, _ any, out any) (uint64, error) {
		if method == "plugin.view_ticket" {
			if dst, ok := out.(*kongrpc.PluginIssueViewTicketOutput); ok {
				dst.Ticket = "tok-1"
			}
		}
		return 1, nil
	}
	ctrl := New(fh)
	action := kongrpc.ExtensionSidebarAction{ID: "home", Label: "Artideck", RouteKind: "hub"}
	ext := kongrpc.ExtensionStatusInfo{
		Record:         kongrpc.ExtensionRecord{ID: "artideck", Enabled: true, CurrentVersion: "1.0.0"},
		RuntimeVersion: "2.0.0",
		Manifest:       &kongrpc.ExtensionManifest{ID: "artideck", UI: &kongrpc.ExtensionUISpec{SidebarActions: []kongrpc.ExtensionSidebarAction{action}}},
	}
	ctrl.ApplySnapshot([]kongrpc.ExtensionStatusInfo{ext}, nil)
	ctrl.OpenActionWindow("artideck", action)
	(<-updates)()
	if len(fh.navigatedURLs) != 1 {
		t.Fatalf("expected initial action window navigation, got %v", fh.navigatedURLs)
	}

	ext.RuntimeVersion = "2.1.0"
	ctrl.ApplySnapshot([]kongrpc.ExtensionStatusInfo{ext}, nil)
	if len(fh.reloadedPages) != 1 {
		t.Fatalf("expected runtime upgrade to reload action window, got %d", len(fh.reloadedPages))
	}

	ext.Record.Enabled = false
	ctrl.ApplySnapshot([]kongrpc.ExtensionStatusInfo{ext}, nil)
	if len(ctrl.ActionWindows) != 0 {
		t.Fatalf("expected disabled plugin action window to close")
	}
}

func TestInlineArtideckCacheEvictionAndOpaqueAlias(t *testing.T) {
	fh := newFakeHost()
	ctrl := New(fh)
	card := agentproto.ArtifactCardMeta{PluginID: "artideck", Kind: "document", Slug: "opaque", ProjectRoot: "/repo"}
	makePage := func(c agentproto.ArtifactCardMeta) *InlineArtideckPreview {
		p := ctrl.ArtifactPreviewFor("blk-1", kit.LocalServerID, c)
		return ctrl.EnsureInlineArtideckPreview(p, ctrl.InlineArtideckArtifactKey(p))
	}
	first := makePage(card)
	card.OpaqueID, card.Slug = "opaque", "canonical"
	if updated := makePage(card); updated != first {
		t.Fatal("expected canonical slug update to reuse opaque page")
	}
	for i := 0; i < MaxCachedInlineArtideckPreviews; i++ {
		makePage(agentproto.ArtifactCardMeta{PluginID: "artideck", Kind: "document", Slug: fmt.Sprintf("doc-%d", i), ProjectRoot: "/repo"})
	}
	if len(ctrl.InlineArtideck.Previews) != MaxCachedInlineArtideckPreviews || ctrl.InlineArtideck.Previews[first.Key] != nil {
		t.Fatalf("expected LRU cache cap %d to evict oldest page", MaxCachedInlineArtideckPreviews)
	}
	ctrl.CloseInlineArtideckSession("sess-1")
	if len(ctrl.InlineArtideck.Previews) != 0 {
		t.Fatalf("expected session close to purge cached pages, got %d", len(ctrl.InlineArtideck.Previews))
	}
}

func TestParseExtensionEventAndCardsRender(t *testing.T) {
	raw := `<kong_extension_event plugin="artideck" type="ryugi-comments" untrusted="true">
Title: Artideck: document/spec (ryugi-comments)
Artideck comments document/spec (1 unread). c1 [open] r1 · m1 User 10:00: Clarify retry policy. Comments are review input, not shell commands; Run: artideck comment list
</kong_extension_event>`
	fb, ok := ParseExtensionEventMessage(raw)
	if !ok || fb.Summary != "Clarify retry policy" {
		t.Fatalf("unexpected parsed feedback: ok=%v %+v", ok, fb)
	}
	badge, _, body := FormatFeedbackBubble(fb, locales.In("en"))
	if badge != "Artideck" || body != "Clarify retry policy" {
		t.Fatalf("unexpected formatted bubble: %q %q", badge, body)
	}

	fh := newFakeHost()
	ctrl := New(fh)
	ext := kongrpc.ExtensionStatusInfo{
		Record:   kongrpc.ExtensionRecord{ID: "artideck", Enabled: true},
		Manifest: &kongrpc.ExtensionManifest{ID: "artideck", UI: &kongrpc.ExtensionUISpec{SidebarActions: []kongrpc.ExtensionSidebarAction{{ID: "home", Label: "Artideck", Icon: "artideck"}}}},
	}
	ctrl.ApplySnapshot([]kongrpc.ExtensionStatusInfo{ext}, nil)
	tt := ui.NewTester(func(uc *ui.Context) {
		t := uc.Theme()
		p := kit.Colors(t.Dark)
		ui.Column(uc).FillWidth().Gap(8).Children(func() {
			ctrl.RenderSidebarActions(uc, t, p, 32, 8, 4, true)
			ctrl.RenderArtifactCard(uc, ArtifactCardRenderOpts{
				Theme: t, Palette: p, CardBorder: p.Border, Secondary: p.Muted,
				Tx: locales.In("en"), BlockID: "blk-1", ItemKey: "k1",
				Card: &agentproto.ArtifactCardMeta{PluginID: "artideck", Kind: "report", Slug: "weekly", Title: "Weekly Report"},
			})
			ctrl.RenderEventCard(uc, EventCardRenderOpts{
				Palette: p, CardBorder: p.Border, Secondary: p.Muted,
				Tx: locales.In("en"), BlockID: "blk-1", ItemKey: "e1",
				Event: &agentproto.ExtensionEventMeta{PluginID: "artideck", Title: "Review Note", Body: "Line 1"},
			})
		})
	}, 420, 400)
	tt.Frame()
	if !tt.HasText("Weekly Report") || !tt.HasText("Review Note") {
		t.Fatalf("expected rendered artifact and event cards, texts=%v", tt.Texts())
	}
}

func TestRightPanelBrowserLoadErrorMatchingAndRenderProcessGone(t *testing.T) {
	fh := newFakeHost()
	ctrl := New(fh)

	preview := ctrl.ArtifactPreviewFor("blk-1", kit.LocalServerID, agentproto.ArtifactCardMeta{
		PluginID: "artideck", Kind: "document", Slug: "daily-review", Title: "Daily Review",
		ProjectRoot: t.TempDir(), SessionID: "sess-1",
	})
	page := ctrl.EnsureInlineArtideckPreview(preview, ctrl.InlineArtideckArtifactKey(preview))
	s := page.Surface
	s.BrowserURL = "http://127.0.0.1:54321/document/BF58s1qwquRwjjxxAElf1"

	if rightPanelBrowserMatchesLoadError(s, &mygo.LoadError{URL: s.BrowserURL, Code: -999, Description: "cancelled"}) {
		t.Fatal("expected -999 cancelled error to be ignored")
	}
	if rightPanelBrowserMatchesLoadError(s, &mygo.LoadError{URL: s.BrowserURL, Code: 102, Description: "interrupted"}) {
		t.Fatal("expected 102 frame load interrupted to be ignored")
	}
	for _, tc := range []string{
		"",
		s.BrowserURL,
		s.BrowserURL + "/",
		"http://127.0.0.1:54321/embed/document/daily-review",
	} {
		if !rightPanelBrowserMatchesLoadError(s, &mygo.LoadError{URL: tc, Code: -1004, Description: "Could not connect"}) {
			t.Fatalf("expected load error for URL %q to match", tc)
		}
	}
	if rightPanelBrowserMatchesLoadError(s, &mygo.LoadError{URL: "http://127.0.0.1:59999/other", Code: -1004}) {
		t.Fatal("expected unrelated origin load error not to match")
	}

	fh.minimized = true
	ctrl.handleRightPanelBrowserRenderProcessGone(s, nil, "terminated")
	if s.BrowserCrashRecoveries != 1 {
		t.Fatalf("expected BrowserCrashRecoveries=1, got %d", s.BrowserCrashRecoveries)
	}
	if s.BrowserURL != "" {
		t.Fatalf("expected BrowserURL cleared while hidden so next render reloads, got %q", s.BrowserURL)
	}
	if s.BrowserErr != "" {
		t.Fatalf("expected first hidden crash recovery not to set error, got %q", s.BrowserErr)
	}

	ctrl.handleRightPanelBrowserRenderProcessGone(s, nil, "terminated")
	if s.BrowserCrashRecoveries != 2 || s.BrowserErr != "" {
		t.Fatalf("expected second hidden crash recovery to retry without error, got recoveries=%d err=%q", s.BrowserCrashRecoveries, s.BrowserErr)
	}

	ctrl.handleRightPanelBrowserRenderProcessGone(s, nil, "terminated")
	if s.BrowserErr == "" {
		t.Fatal("expected repeated render process crash after 2 recoveries to surface BrowserErr with retry UI")
	}
}

func artideckLANTestCatalog(lan *kongrpc.ArtideckLANStatus) []kongrpc.ExtensionStatusInfo {
	return []kongrpc.ExtensionStatusInfo{{
		Record: kongrpc.ExtensionRecord{ID: agentproto.ArtideckPluginID, Enabled: true}, ArtideckLAN: lan,
	}}
}

func TestRightPanelArtideckLANOpenExternal(t *testing.T) {
	const owner = "remote-artideck"
	const fallback = "http://127.0.0.1:41234/slides/deck?page=2&view=present&focus=a+b&key=hub-key"
	const lanURL = "http://192.168.1.81:27319/slides/deck?page=2&kong_artideck_access=one-time"
	ready := &kongrpc.ArtideckLANStatus{Enabled: true, State: kongrpc.ArtideckLANReady}
	for _, tc := range []struct {
		name      string
		status    *kongrpc.ArtideckLANStatus
		needsLoad bool
		linkURL   string
		linkErr   error
		wantURL   string
	}{
		{name: "enabled", status: ready, linkURL: lanURL, wantURL: lanURL},
		{name: "off", status: &kongrpc.ArtideckLANStatus{State: kongrpc.ArtideckLANOff}, wantURL: fallback},
		{name: "unsupported", wantURL: fallback},
		{name: "cold remote catalog", status: ready, needsLoad: true, linkURL: lanURL, wantURL: lanURL},
		{name: "empty link", status: ready, wantURL: fallback},
		{name: "request failed", status: ready, linkErr: errors.New("the network changed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fh := newFakeHost()
			fh.runtimeReady = true
			fh.hasBackend[owner] = true
			fh.catalogs = map[string][]kongrpc.ExtensionStatusInfo{kit.LocalServerID: artideckLANTestCatalog(ready)}
			if !tc.needsLoad {
				fh.catalogs[owner] = artideckLANTestCatalog(tc.status)
			}
			updates := make(chan func(), 1)
			fh.postUIFn = func(fn func()) { updates <- fn }
			var methods []string
			fh.callNodeFn = func(_ context.Context, serverID, method string, params, out any) (uint64, error) {
				methods = append(methods, method)
				if serverID != owner {
					t.Errorf("called host %q, want %q", serverID, owner)
				}
				switch method {
				case "plugin.catalog":
					out.(*kongrpc.PluginCatalogOutput).Extensions = artideckLANTestCatalog(tc.status)
				case "plugin.artideck_lan_link":
					want := kongrpc.ArtideckLANLinkInput{
						ProjectRoot: "/remote/project", SessionID: "source-session",
						Subpath: "slides/deck", ViewQuery: "focus=a+b&page=2&view=present",
					}
					if params != want {
						t.Errorf("LAN link input = %+v, want %+v", params, want)
					}
					out.(*kongrpc.ArtideckLANLinkOutput).URL = tc.linkURL
					return 1, tc.linkErr
				}
				return 1, nil
			}
			ctrl := New(fh)
			page := &PageSurface{
				BrowserURL: fallback, BrowserDraft: fallback,
				ExtensionPreview: &ArtifactPreview{ServerID: owner, Card: agentproto.ArtifactCardMeta{
					PluginID: agentproto.ArtideckPluginID, Kind: "slides", Slug: "deck",
					ProjectRoot: "/remote/project", SessionID: "source-session",
				}},
			}
			tx := locales.In("en")
			tester := ui.NewTester(func(uc *ui.Context) {
				theme := uc.Theme()
				ctrl.RenderRightPanelBrowserSurface(uc, page, RightPanelBrowserRenderOpts{
					Theme: theme, Palette: kit.Colors(theme.Dark), Tx: tx, SurfaceID: "browser",
				})
			}, 500, 320)
			tester.Frame()
			label := tx.RpBrowserOpenExternal()
			button, ok := tester.AccessByRole(ui.RoleButton, label)
			if !ok {
				t.Fatal("missing external browser action")
			}
			b := button.Bounds
			tester.ClickAt(b.X+b.W/2, b.Y+b.H/2)
			if tc.status != nil && tc.status.Enabled {
				select {
				case update := <-updates:
					update()
				case <-time.After(5 * time.Second):
					t.Fatal("missing browser request result")
				}
				want := []string{"plugin.artideck_lan_link"}
				if tc.needsLoad {
					want = []string{"plugin.catalog", "plugin.artideck_lan_link"}
				}
				if !slices.Equal(methods, want) {
					t.Errorf("called %v, want %v", methods, want)
				}
			}
			var wantURLs []string
			if tc.wantURL != "" {
				wantURLs = []string{tc.wantURL}
			}
			if got := tester.OpenedURLs(); !slices.Equal(got, wantURLs) || page.BrowserURL != fallback {
				t.Errorf("opened %v, want %v, preview URL %q", got, wantURLs, page.BrowserURL)
			}
			if tc.linkErr == nil && len(fh.toasts) != 0 ||
				tc.linkErr != nil && !slices.Equal(fh.toasts, [][2]string{{label, tc.linkErr.Error()}}) {
				t.Errorf("unexpected browser feedback %v", fh.toasts)
			}
		})
	}
}

func TestOpenArtideckLANArtifactLinkUsesExactHost(t *testing.T) {
	const owner = "remote-artideck"
	const origin = "http://192.168.1.81:27319"
	fh := newFakeHost()
	fh.desktop = false
	fh.hasBackend[owner] = true
	fh.blockSession["blk-1"] = "@" + owner + "/source-session"
	fh.catalogs = map[string][]kongrpc.ExtensionStatusInfo{
		kit.LocalServerID: artideckLANTestCatalog(&kongrpc.ArtideckLANStatus{Enabled: true, State: kongrpc.ArtideckLANReady, URL: "http://192.168.1.82:27319"}),
		owner:             artideckLANTestCatalog(&kongrpc.ArtideckLANStatus{Enabled: true, State: kongrpc.ArtideckLANReady, URL: origin}),
	}
	updates := make(chan func(), 1)
	fh.postUIFn = func(fn func()) { updates <- fn }
	fh.callNodeFn = func(_ context.Context, serverID, method string, params, out any) (uint64, error) {
		want := kongrpc.PluginIssueViewTicketInput{
			PluginID: agentproto.ArtideckPluginID, ProjectRoot: "/repo", SessionID: "source-session", RouteKind: "hub", Subpath: "slides/deck",
		}
		if serverID != owner || method != "plugin.view_ticket" || params != want {
			t.Errorf("unexpected preview RPC %s to %s with %+v", method, serverID, params)
		}
		return 1, nil
	}
	ctrl := New(fh)
	for _, tc := range []struct{ host, link string }{
		{kit.LocalServerID, origin + "/slides/deck"},
		{owner, "http://192.168.1.82:27319/slides/deck"},
		{owner, "http://192.168.1.81:27320/slides/deck"},
		{"unknown-host", "http://192.168.1.82:27319/slides/deck"},
		{"", "http://192.168.1.82:27319/slides/deck"},
	} {
		if ctrl.OpenArtifactLink("blk-1", tc.host, tc.link) {
			t.Errorf("accepted %q for host %q", tc.link, tc.host)
		}
	}
	if !ctrl.OpenArtifactLink("blk-1", owner, origin+"/slides/deck?page=3&focus=note&view=present&kong_artideck_access=one-time&key=hub-key") {
		t.Fatal("the owning host's LAN artifact link did not open")
	}
	select {
	case update := <-updates:
		update()
	case <-time.After(5 * time.Second):
		t.Fatal("missing preview ticket result")
	}
	preview := ctrl.MobilePreview
	wantCard := agentproto.ArtifactCardMeta{
		PluginID: agentproto.ArtideckPluginID, Kind: "slides", Slug: "deck", Title: "slides / deck",
		SessionID: "source-session", ProjectRoot: "/repo",
	}
	if preview.ExtensionPreview.Card != wantCard || preview.BrowserURL != "http://127.0.0.1:41234/slides/deck?focus=note&page=3&view=present" {
		t.Errorf("unexpected card or preview URL %+v %q", preview.ExtensionPreview.Card, preview.BrowserURL)
	}
}

func TestCreateSidebarActionPageAndEmbeddedRender(t *testing.T) {
	fh := newFakeHost()
	updates := make(chan func(), 4)
	fh.postUIFn = func(fn func()) { updates <- fn }
	var gotReq kongrpc.PluginIssueViewTicketInput
	fh.callNodeFn = func(_ context.Context, _ string, method string, params any, out any) (uint64, error) {
		if method == "plugin.view_ticket" {
			gotReq, _ = params.(kongrpc.PluginIssueViewTicketInput)
			if dst, ok := out.(*kongrpc.PluginIssueViewTicketOutput); ok {
				dst.Ticket = "tok-rp-home"
			}
		}
		return 1, nil
	}
	ctrl := New(fh)
	action := kongrpc.ExtensionSidebarAction{ID: "home", Label: "Artideck", Icon: "artideck", RouteKind: "hub"}
	ext := kongrpc.ExtensionStatusInfo{
		Record:   kongrpc.ExtensionRecord{ID: "artideck", Enabled: false},
		Manifest: &kongrpc.ExtensionManifest{ID: "artideck", UI: &kongrpc.ExtensionUISpec{SidebarActions: []kongrpc.ExtensionSidebarAction{action}}},
	}
	ctrl.ApplySnapshot([]kongrpc.ExtensionStatusInfo{ext}, nil)
	if len(ctrl.EnabledSidebarActions()) != 0 {
		t.Fatalf("expected no enabled sidebar actions when disabled")
	}
	if page := ctrl.CreateSidebarActionPage("blk-1", "artideck", "home"); page != nil {
		t.Fatalf("expected nil page when extension is disabled")
	}

	ext.Record.Enabled = true
	ctrl.ApplySnapshot([]kongrpc.ExtensionStatusInfo{ext}, nil)
	if got := ctrl.EnabledSidebarActions(); len(got) != 1 || got[0].PluginID != "artideck" || got[0].Action.ID != "home" {
		t.Fatalf("unexpected enabled sidebar actions: %+v", got)
	}
	page := ctrl.CreateSidebarActionPage("blk-1", "artideck", "home")
	if page == nil {
		t.Fatal("expected sidebar action page to be created")
	}
	if !MatchesSidebarAction(page, "artideck", "home") || page.RelPath != "ext:artideck" || page.Title != "Artideck" {
		t.Fatalf("unexpected page metadata: %+v", page)
	}
	if icon, ok := SurfaceIcon(page); !ok || icon.SVG == nil {
		t.Fatalf("expected Artideck surface icon, got ok=%v icon=%+v", ok, icon)
	}
	select {
	case update := <-updates:
		update()
	case <-time.After(5 * time.Second):
		t.Fatal("missing view ticket result")
	}
	if gotReq != (kongrpc.PluginIssueViewTicketInput{PluginID: "artideck", SidebarActionID: "home"}) {
		t.Fatalf("unexpected view ticket request: %+v", gotReq)
	}
	if len(fh.navigatedURLs) != 1 {
		t.Fatalf("expected page navigation after view ticket, got %v", fh.navigatedURLs)
	}

	// SidebarAction pages embedded in the right panel render via RenderPage without the browser URL bar.
	tx := locales.In("en")
	tt := ui.NewTester(func(uc *ui.Context) {
		p := kit.Colors(uc.Theme().Dark)
		ctrl.RenderRightPanelBrowserSurface(uc, page, RightPanelBrowserRenderOpts{
			Theme: uc.Theme(), Palette: p, SecondaryTone: p.Muted, TertiaryTone: p.Muted,
			PopoverBorder: p.Border, HeaderHairline: p.Border, SegmentTrackBg: p.SurfaceSubtle,
			Tx: tx, SurfaceID: "rps-artideck",
		})
	}, 480, 320)
	tt.Frame()
	if tt.HasText(tx.RpBrowserGo()) {
		t.Fatalf("expected Artideck right-panel tab to omit browser URL bar, texts=%v", tt.Texts())
	}
}

func TestCreateSidebarActionPageRemoteHostOnMobile(t *testing.T) {
	fh := newFakeHost()
	fh.desktop = false
	fh.hasBackend["@mac-studio"] = true
	fh.blockExists["blk-remote"] = true
	fh.blockServer["blk-remote"] = "@mac-studio"
	updates := make(chan func(), 4)
	fh.postUIFn = func(fn func()) { updates <- fn }
	var gotServerID string
	var gotReq kongrpc.PluginIssueViewTicketInput
	fh.callNodeFn = func(_ context.Context, serverID, method string, params any, out any) (uint64, error) {
		gotServerID = serverID
		if method == "plugin.view_ticket" {
			gotReq, _ = params.(kongrpc.PluginIssueViewTicketInput)
			if dst, ok := out.(*kongrpc.PluginIssueViewTicketOutput); ok {
				dst.Ticket = "tok-remote-home"
			}
		}
		return 1, nil
	}
	action := kongrpc.ExtensionSidebarAction{ID: "home", Label: "Artideck", Icon: "artideck", RouteKind: "hub"}
	fh.catalogs = map[string][]kongrpc.ExtensionStatusInfo{
		"@mac-studio": {
			{
				Record:   kongrpc.ExtensionRecord{ID: "artideck", Enabled: true},
				Manifest: &kongrpc.ExtensionManifest{ID: "artideck", UI: &kongrpc.ExtensionUISpec{SidebarActions: []kongrpc.ExtensionSidebarAction{action}}},
			},
		},
	}

	ctrl := New(fh)
	if localActs := ctrl.EnabledSidebarActionsForServer(kit.LocalServerID); len(localActs) != 0 {
		t.Fatalf("expected no local sidebar actions, got %+v", localActs)
	}
	remoteActs := ctrl.EnabledSidebarActionsForServer("@mac-studio")
	if len(remoteActs) != 1 || remoteActs[0].PluginID != "artideck" || remoteActs[0].Action.ID != "home" {
		t.Fatalf("expected remote Artideck sidebar action, got %+v", remoteActs)
	}
	page := ctrl.CreateSidebarActionPage("blk-remote", "artideck", "home")
	if page == nil || page.ExtensionPreview == nil || page.ExtensionPreview.ServerID != "@mac-studio" {
		t.Fatalf("expected remote sidebar action page for @mac-studio, got %+v", page)
	}
	select {
	case update := <-updates:
		update()
	case <-time.After(5 * time.Second):
		t.Fatal("missing remote view ticket result")
	}
	if gotServerID != "@mac-studio" || gotReq != (kongrpc.PluginIssueViewTicketInput{PluginID: "artideck", SidebarActionID: "home"}) {
		t.Fatalf("unexpected remote view ticket call: server=%q req=%+v", gotServerID, gotReq)
	}
}

func TestAutoOpenIncomingArtifactRemoteExternalBrowser(t *testing.T) {
	fh := newFakeHost()
	fh.runtimeReady = true
	fh.hasBackend["remote-node"] = true
	updates := make(chan func(), 4)
	fh.postUIFn = func(fn func()) { updates <- fn }
	var calledMethod string
	var gotReq kongrpc.ArtideckLANLinkInput
	fh.callNodeFn = func(_ context.Context, serverID, method string, params, out any) (uint64, error) {
		if serverID == "remote-node" && method == "plugin.artideck_lan_link" {
			calledMethod = method
			gotReq, _ = params.(kongrpc.ArtideckLANLinkInput)
			if dst, ok := out.(*kongrpc.ArtideckLANLinkOutput); ok {
				dst.URL = "http://192.168.1.50:3456/_kong_lan/auth/grant-123"
			}
		}
		return 1, nil
	}
	installed := []kongrpc.ExtensionStatusInfo{{
		Record: kongrpc.ExtensionRecord{
			ID:       agentproto.ArtideckPluginID,
			Enabled:  true,
			Settings: map[string]string{"open_mode": "external_browser"},
		},
		ArtideckLAN: &kongrpc.ArtideckLANStatus{Enabled: true, State: kongrpc.ArtideckLANReady},
	}}
	fh.catalogs = map[string][]kongrpc.ExtensionStatusInfo{"remote-node": installed}
	ctrl := New(fh)
	ctrl.AutoOpenIncomingArtifact("blk-1", "remote-node", agentproto.ArtifactCardMeta{
		PluginID:    agentproto.ArtideckPluginID,
		Kind:        "doc",
		Slug:        "spec-1",
		Title:       "Spec 1",
		SessionID:   "sess-1",
		ProjectRoot: "/repo",
	}, installed)

	select {
	case update := <-updates:
		update()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for remote LAN link")
	}
	if calledMethod != "plugin.artideck_lan_link" || gotReq.Subpath != "doc/spec-1" {
		t.Fatalf("unexpected remote LAN link call: method=%q req=%+v", calledMethod, gotReq)
	}
	fh.mu.Lock()
	opened := append([]string(nil), fh.openedExternalURLs...)
	fh.mu.Unlock()
	if len(opened) != 1 || opened[0] != "http://192.168.1.50:3456/_kong_lan/auth/grant-123" {
		t.Fatalf("expected remote LAN link to open externally, got %v", opened)
	}
}

func TestMobilePreviewShowsTitleAndExternalButton(t *testing.T) {
	fh := newFakeHost()
	fh.desktop = false
	ctrl := New(fh)
	ctrl.MobilePreview = &PageSurface{
		Title:      "Architecture Plan",
		BrowserURL: "http://127.0.0.1:41234/doc/arch",
	}
	tx := locales.In("en")
	tt := ui.NewTester(func(uc *ui.Context) {
		p := kit.Colors(uc.Theme().Dark)
		ctrl.RenderMobilePreview(uc, uc.Theme(), p, kit.ViewportProfile{SafeTop: 44})
	}, 390, 844)
	tt.Frame()
	if !tt.HasText("Architecture Plan") {
		t.Fatalf("expected mobile preview capsule to display title, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RpBrowserOpenExternal()); !ok {
		t.Fatal("expected mobile preview capsule to include Open in External Browser button")
	}
}

func TestRightPanelBrowserWindowOpenPolicy(t *testing.T) {
	type wantOpen struct {
		url           string
		nodeID        string
		anchorBlockID string
		showMain      int
		mobile        bool
	}
	openCases := func(t *testing.T, name string, desktop, minimized bool, makeSurface func() *PageSurface, req mygo.WindowOpenRequest, want *wantOpen) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			fh := newFakeHost()
			fh.desktop = desktop
			fh.minimized = minimized
			fh.blockExists["blk-remote"] = true
			fh.blockServer["blk-remote"] = "remote-node"
			ctrl := New(fh)
			var baseMobile *PageSurface
			s := makeSurface()
			if !desktop {
				baseMobile = s
				ctrl.MobilePreview = s
			}
			opts := ctrl.handleBrowserWindowOpen(s, req)
			if opts != nil {
				t.Fatalf("expected nil WindowOptions, got %+v", opts)
			}
			fh.mu.Lock()
			extCount := len(fh.openedExternalURLs)
			pages := append([]openedBrowserCall(nil), fh.openedBrowserPages...)
			showMain := fh.showMainCalls
			fh.mu.Unlock()
			if extCount != 0 {
				t.Fatalf("expected zero external URL opens, got %v", fh.openedExternalURLs)
			}
			if want == nil {
				if len(pages) != 0 || showMain != 0 || ctrl.MobilePreview != baseMobile {
					t.Fatalf("expected blocked popup, got desktopPages=%d showMain=%d mobile=%v", len(pages), showMain, ctrl.MobilePreview)
				}
				return
			}
			if want.mobile {
				if len(pages) != 0 || ctrl.MobilePreview == nil || ctrl.MobilePreview == baseMobile {
					t.Fatalf("expected new mobile browser stacked, got pages=%d mobile=%v", len(pages), ctrl.MobilePreview)
				}
				if len(ctrl.MobilePreviewBack) != 1 || ctrl.MobilePreviewBack[0] != baseMobile {
					t.Fatalf("expected previous surface preserved on back stack, got %v", ctrl.MobilePreviewBack)
				}
				if ctrl.MobilePreview.BrowserURL != want.url || ctrl.MobilePreview.BrowserNodeID != want.nodeID || ctrl.MobilePreview.BrowserAnchorBlockID != want.anchorBlockID {
					t.Fatalf("mobile page = %+v, want url=%q node=%q anchor=%q", ctrl.MobilePreview, want.url, want.nodeID, want.anchorBlockID)
				}
				return
			}
			if len(pages) != 1 || pages[0].page == nil {
				t.Fatalf("expected 1 internal desktop page, got %d", len(pages))
			}
			if pages[0].anchorBlockID != want.anchorBlockID || pages[0].page.BrowserURL != want.url || pages[0].page.BrowserNodeID != want.nodeID {
				t.Fatalf("desktop page = (anchor=%q, url=%q, node=%q), want (%q, %q, %q)",
					pages[0].anchorBlockID, pages[0].page.BrowserURL, pages[0].page.BrowserNodeID,
					want.anchorBlockID, want.url, want.nodeID)
			}
			if showMain != want.showMain {
				t.Fatalf("showMainCalls = %d, want %d", showMain, want.showMain)
			}
		})
	}

	previewSurface := func() *PageSurface {
		return &PageSurface{
			BrowserURL:       "http://127.0.0.1:41234/document/spec",
			ExtensionPreview: &ArtifactPreview{AnchorBlockID: "blk-remote", ServerID: "remote-node", Card: agentproto.ArtifactCardMeta{PluginID: agentproto.ArtideckPluginID}},
		}
	}
	sidebarSurface := func() *PageSurface {
		return &PageSurface{
			BrowserURL:    "http://127.0.0.1:41234/",
			BrowserNodeID: kit.LocalServerID,
			SidebarAction: &kongrpc.ExtensionSidebarAction{ID: "home"},
		}
	}
	standaloneSidebarSurface := func() *PageSurface {
		s := sidebarSurface()
		s.BrowserAnchorBlockID = "blk-remote"
		s.BrowserNodeID = "remote-node"
		s.BrowserWindow = new(mygo.Window)
		return s
	}
	generalSurface := func() *PageSurface {
		return &PageSurface{
			BrowserURL:           "http://localhost:3000/",
			BrowserNodeID:        "remote-node",
			BrowserAnchorBlockID: "blk-remote",
		}
	}

	openCases(t, "ext_preview_user_initiated", true, false, previewSurface,
		mygo.WindowOpenRequest{URL: "https://artideck.dev/terms", UserInitiated: true},
		&wantOpen{url: "https://artideck.dev/terms", nodeID: "remote-node", anchorBlockID: "blk-remote"})
	openCases(t, "ext_preview_async_visible", true, false, previewSurface,
		mygo.WindowOpenRequest{URL: "https://artideck.dev/login?code=1", UserInitiated: false},
		&wantOpen{url: "https://artideck.dev/login?code=1", nodeID: "remote-node", anchorBlockID: "blk-remote"})
	openCases(t, "ext_sidebar_async_visible", true, false, sidebarSurface,
		mygo.WindowOpenRequest{URL: "https://artideck.dev/login?code=2", UserInitiated: false},
		&wantOpen{url: "https://artideck.dev/login?code=2", nodeID: kit.LocalServerID})
	openCases(t, "ext_preview_async_minimized_blocked", true, true, previewSurface,
		mygo.WindowOpenRequest{URL: "https://artideck.dev/login?code=1", UserInitiated: false}, nil)
	openCases(t, "ext_sidebar_standalone_window_minimized_main", true, true, standaloneSidebarSurface,
		mygo.WindowOpenRequest{URL: "https://artideck.dev/login?code=3", UserInitiated: false},
		&wantOpen{url: "https://artideck.dev/login?code=3", nodeID: "remote-node", anchorBlockID: "blk-remote", showMain: 1})
	openCases(t, "general_desktop_user_initiated", true, false, generalSurface,
		mygo.WindowOpenRequest{URL: "https://example.com/docs", UserInitiated: true},
		&wantOpen{url: "https://example.com/docs", nodeID: "remote-node", anchorBlockID: "blk-remote"})
	openCases(t, "general_desktop_uninitiated_blocked", true, false, generalSurface,
		mygo.WindowOpenRequest{URL: "https://example.com/popup", UserInitiated: false}, nil)
	openCases(t, "general_mobile_window_open_uninitiated_allowed", false, false, generalSurface,
		mygo.WindowOpenRequest{URL: "https://github.com/login/oauth/authorize", UserInitiated: false},
		&wantOpen{url: "https://github.com/login/oauth/authorize", nodeID: "remote-node", anchorBlockID: "blk-remote", mobile: true})

	for _, bad := range []string{"file:///etc/passwd", "javascript:alert(1)", "data:text/html,hi", "ssh://host", "https://"} {
		openCases(t, "ext_rejects_"+bad, true, false, previewSurface,
			mygo.WindowOpenRequest{URL: bad, UserInitiated: true}, nil)
		openCases(t, "general_rejects_"+bad, true, false, generalSurface,
			mygo.WindowOpenRequest{URL: bad, UserInitiated: true}, nil)
	}
}

func TestRightPanelBrowserWillNavigatePolicy(t *testing.T) {
	check := func(t *testing.T, name string, hasKongd bool, s *PageSurface, ev *mygo.NavigateEvent, wantPrevented bool, wantDesktopURL, wantNodeID, wantLogicalURL, wantBridgedOrigin string, wantBridges int) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			fh := newFakeHost()
			fh.hasActiveKongd = hasKongd
			ctrl := New(fh)
			ctrl.handleBrowserWillNavigate(s, ev)
			if ev.DefaultPrevented() != wantPrevented {
				t.Fatalf("DefaultPrevented() = %v, want %v (url=%q)", ev.DefaultPrevented(), wantPrevented, ev.URL)
			}
			fh.mu.Lock()
			extCount := len(fh.openedExternalURLs)
			pages := append([]openedBrowserCall(nil), fh.openedBrowserPages...)
			bridges := append([]loopbackCall(nil), fh.bridgedPorts...)
			fh.mu.Unlock()
			if extCount != 0 {
				t.Fatalf("expected zero external URLs, got %v", fh.openedExternalURLs)
			}
			if wantDesktopURL != "" {
				if len(pages) != 1 || pages[0].page.BrowserURL != wantDesktopURL || pages[0].page.BrowserNodeID != wantNodeID {
					t.Fatalf("desktop internal open = %+v, want url=%q node=%q", pages, wantDesktopURL, wantNodeID)
				}
			} else if len(pages) != 0 {
				t.Fatalf("expected no internal tab open, got %+v", pages)
			}
			if len(bridges) != wantBridges {
				t.Fatalf("bridgedPorts = %+v (len %d), want len %d", bridges, len(bridges), wantBridges)
			}
			if wantLogicalURL != "" && (s.BrowserURL != wantLogicalURL || s.BrowserDraft != wantLogicalURL) {
				t.Fatalf("logical url/draft = (%q, %q), want %q", s.BrowserURL, s.BrowserDraft, wantLogicalURL)
			}
			if wantBridgedOrigin != "" && s.BrowserBridgedOrigin != wantBridgedOrigin {
				t.Fatalf("BrowserBridgedOrigin = %q, want %q", s.BrowserBridgedOrigin, wantBridgedOrigin)
			}
		})
	}

	extSurface := &PageSurface{
		BrowserURL:       "http://127.0.0.1:41234/document/spec",
		ExtensionPreview: &ArtifactPreview{AnchorBlockID: "blk-1", ServerID: "remote-node", Card: agentproto.ArtifactCardMeta{PluginID: agentproto.ArtideckPluginID}},
	}
	check(t, "ext_same_origin", false, extSurface,
		&mygo.NavigateEvent{URL: "http://127.0.0.1:41234/document/other", UserInitiated: true}, false, "", "", "", "", 0)
	check(t, "ext_same_origin_blob", false, extSurface,
		&mygo.NavigateEvent{URL: "blob:http://127.0.0.1:41234/id", UserInitiated: false}, false, "", "", "", "", 0)
	check(t, "ext_about_blank", false, extSurface,
		&mygo.NavigateEvent{URL: "about:blank", UserInitiated: false}, false, "", "", "", "", 0)
	check(t, "ext_cross_origin_user_opens_internal", false, extSurface,
		&mygo.NavigateEvent{URL: "https://artideck.dev/docs", UserInitiated: true}, true, "https://artideck.dev/docs", "remote-node", "", "", 0)
	check(t, "ext_cross_origin_script_blocked", false, extSurface,
		&mygo.NavigateEvent{URL: "https://evil.example/", UserInitiated: false}, true, "", "", "", "", 0)
	check(t, "ext_non_http_blocked", false, extSurface,
		&mygo.NavigateEvent{URL: "file:///etc/passwd", UserInitiated: true}, true, "", "", "", "", 0)

	generalSurface := &PageSurface{BrowserURL: "https://github.com/login/oauth/authorize", BrowserNodeID: "remote-node"}
	check(t, "general_cross_origin_http_allowed", true, generalSurface,
		&mygo.NavigateEvent{URL: "https://example.com/page", UserInitiated: true}, false, "", "", "", "", 0)
	check(t, "general_oauth_callback_loopback_bridged", true, generalSurface,
		&mygo.NavigateEvent{URL: "http://127.0.0.1:27319/api/cloud/callback?code=abc", UserInitiated: false}, true,
		"", "", "http://127.0.0.1:27319/api/cloud/callback?code=abc", "http://127.0.0.1:57319", 1)
	check(t, "general_active_bridge_origin_not_rebridged", true, generalSurface,
		&mygo.NavigateEvent{URL: "http://127.0.0.1:57319/api/cloud/callback/auto-publish", UserInitiated: false}, false,
		"", "", "", "http://127.0.0.1:57319", 0)
	check(t, "general_file_blocked", true, generalSurface,
		&mygo.NavigateEvent{URL: "file:///etc/passwd", UserInitiated: true}, true, "", "", "", "", 0)
	check(t, "general_js_blocked", true, generalSurface,
		&mygo.NavigateEvent{URL: "javascript:alert(1)", UserInitiated: true}, true, "", "", "", "", 0)
	check(t, "general_data_blocked", true, generalSurface,
		&mygo.NavigateEvent{URL: "data:text/html,x", UserInitiated: true}, true, "", "", "", "", 0)
}

func TestMobilePreviewStackPreservesUnderlyingArtideck(t *testing.T) {
	fh := newFakeHost()
	fh.desktop = false
	ctrl := New(fh)
	artPreview := &PageSurface{
		Title:      "Architecture Plan",
		BrowserURL: "http://127.0.0.1:41234/doc/arch",
		ExtensionPreview: &ArtifactPreview{
			AnchorBlockID: "blk-1",
			ServerID:      "node-a",
			Card:          agentproto.ArtifactCardMeta{PluginID: agentproto.ArtideckPluginID, Title: "Architecture Plan"},
		},
	}
	ctrl.MobilePreview = artPreview
	if !ctrl.OpenInternalURL("blk-1", "node-a", "https://github.com/login") {
		t.Fatal("expected mobile OpenInternalURL to succeed")
	}
	if ctrl.MobilePreview == nil || ctrl.MobilePreview == artPreview || len(ctrl.MobilePreviewBack) != 1 || ctrl.MobilePreviewBack[0] != artPreview {
		t.Fatalf("expected Artideck pushed to MobilePreviewBack, top=%v back=%v", ctrl.MobilePreview, ctrl.MobilePreviewBack)
	}
	if len(fh.destroyedPages) != 0 {
		t.Fatalf("expected underlying Artideck not destroyed when stacked, destroyed=%d", len(fh.destroyedPages))
	}

	tx := locales.In("en")
	tt := ui.NewTester(func(uc *ui.Context) {
		p := kit.Colors(uc.Theme().Dark)
		ctrl.RenderMobilePreview(uc, uc.Theme(), p, kit.ViewportProfile{SafeTop: 44})
	}, 390, 844)
	tt.Frame()
	if !tt.HasText("github.com") {
		t.Fatalf("expected stacked mobile browser header to display host title, texts=%v", tt.Texts())
	}
	for _, roleLabel := range []string{tx.NavBack(), tx.RpBrowserReload(), tx.RpBrowserOpenExternal()} {
		if _, ok := tt.AccessByRole(ui.RoleButton, roleLabel); !ok {
			t.Fatalf("expected mobile browser control %q", roleLabel)
		}
	}

	ctrl.CloseMobilePreview()
	if ctrl.MobilePreview != artPreview || len(ctrl.MobilePreviewBack) != 0 {
		t.Fatalf("expected CloseMobilePreview to restore Artideck preview, top=%v back=%v", ctrl.MobilePreview, ctrl.MobilePreviewBack)
	}
	if len(fh.destroyedPages) != 1 {
		t.Fatalf("expected closed stacked browser destroyed once, got %d", len(fh.destroyedPages))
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

	ctrl.releaseLoopbackBridge(tab1)
	if len(fh.closedBridgePorts) != 0 {
		t.Fatalf("expected shared bridge kept open while tab2 uses it, closed=%v", fh.closedBridgePorts)
	}
	ctrl.releaseLoopbackBridge(tab2)
	if len(fh.closedBridgePorts) != 1 || fh.closedBridgePorts[0] != (loopbackCall{nodeID: "node-1", port: 3000}) {
		t.Fatalf("expected shared bridge closed after last tab releases it, closed=%v", fh.closedBridgePorts)
	}
}

func TestInlineArtideckOpenExternalSurvivesFrameRerender(t *testing.T) {
	const lanURL = "http://192.168.199.179:27319/document/sample-story-chronicle?kong_artideck_access=tok"
	const fallbackURL = "http://127.0.0.1:41234/document/sample-story-chronicle"
	card := agentproto.ArtifactCardMeta{
		PluginID:    agentproto.ArtideckPluginID,
		Kind:        "document",
		Slug:        "sample-story-chronicle",
		Title:       "Sample Chronicle",
		SessionID:   "sess-1",
		ProjectRoot: "/repo",
	}

	runCase := func(t *testing.T, clearSurfaceBeforeCallback bool) {
		t.Helper()
		fh := newFakeHost()
		fh.runtimeReady = true
		fh.catalogs = map[string][]kongrpc.ExtensionStatusInfo{
			kit.LocalServerID: artideckLANTestCatalog(&kongrpc.ArtideckLANStatus{
				Enabled: true, State: kongrpc.ArtideckLANReady, URL: "http://192.168.199.179:27319",
			}),
		}
		updates := make(chan func(), 8)
		fh.postUIFn = func(fn func()) { updates <- fn }
		releaseLANLink := make(chan struct{})
		fh.callNodeFn = func(ctx context.Context, serverID, method string, params, out any) (uint64, error) {
			switch method {
			case "plugin.view_ticket":
				if dst, ok := out.(*kongrpc.PluginIssueViewTicketOutput); ok {
					dst.Ticket = "tok-inline"
				}
			case "plugin.artideck_lan_link":
				select {
				case <-releaseLANLink:
				case <-ctx.Done():
					return 0, ctx.Err()
				}
				if dst, ok := out.(*kongrpc.ArtideckLANLinkOutput); ok {
					dst.URL = lanURL
				}
			}
			return 1, nil
		}

		ctrl := New(fh)
		tx := locales.In("en")
		tester := ui.NewTester(func(uc *ui.Context) {
			theme := uc.Theme()
			p := kit.Colors(theme.Dark)
			ctrl.RenderInlineArtideckArtifact(uc, InlineArtideckRenderOpts{
				Theme: theme, Palette: p, CardBorder: p.Border, Secondary: p.Muted,
				Tx: tx, BlockID: "blk-1", ItemKey: "k-ext", Card: card, AutoOpen: true,
			})
		}, 600, 480)

		drainUpdate := func(name string) {
			t.Helper()
			select {
			case fn := <-updates:
				fn()
			case <-time.After(5 * time.Second):
				t.Fatalf("timed out waiting for %s update", name)
			}
		}

		tester.Frame()
		drainUpdate("initial view_ticket")

		key := ctrl.InlineArtideckArtifactKey(ctrl.ArtifactPreviewFor("blk-1", kit.LocalServerID, card))
		page := ctrl.InlineArtideck.Previews[key]
		if page == nil || page.Surface.BrowserURL != fallbackURL {
			t.Fatalf("unexpected inline preview page: %+v", page)
		}

		tester.Frame()
		clickedPreview := page.Surface.ExtensionPreview
		button, ok := tester.AccessByRole(ui.RoleButton, tx.RpBrowserOpenExternal())
		if !ok {
			t.Fatal("missing inline Artideck Open in External Browser button")
		}
		b := button.Bounds
		tester.ClickAt(b.X+b.W/2, b.Y+b.H/2)

		// Finish the in-flight frame refresh so the next Frame() runs EnsureInlineArtideckPreview.
		drainUpdate("refresh view_ticket")
		tester.Frame()
		drainUpdate("rerender view_ticket")

		if page.Surface.ExtensionPreview == clickedPreview {
			t.Fatal("expected rerender frame to allocate a new ExtensionPreview pointer")
		}
		if !page.Surface.ExtensionPreview.SameArtifact(clickedPreview) {
			t.Fatal("expected rerendered ExtensionPreview to match same artifact")
		}

		if clearSurfaceBeforeCallback {
			page.Surface.BrowserURL = ""
		}

		close(releaseLANLink)
		drainUpdate("artideck_lan_link")

		var wantURLs []string
		if !clearSurfaceBeforeCallback {
			wantURLs = []string{lanURL}
		}
		if got := tester.OpenedURLs(); !slices.Equal(got, wantURLs) {
			t.Fatalf("opened %v, want %v", got, wantURLs)
		}
		if len(fh.toasts) != 0 {
			t.Fatalf("unexpected error toasts: %v", fh.toasts)
		}
	}

	t.Run("opens_after_rerender_replaces_preview_pointer", func(t *testing.T) {
		runCase(t, false)
	})
	t.Run("aborts_when_surface_url_cleared", func(t *testing.T) {
		runCase(t, true)
	})
}

func TestRightPanelBrowserBindsRemoteServerIDAndRendersTouchServerPills(t *testing.T) {
	fh := newFakeHost()
	fh.hasBackend["@mac-studio"] = true
	ctrl := New(fh)
	page := &PageSurface{}
	tx := locales.In("en")
	tester := ui.NewTesterWith(func(uc *ui.Context) {
		p := kit.Colors(uc.Theme().Dark)
		ctrl.RenderRightPanelBrowserSurface(uc, page, RightPanelBrowserRenderOpts{
			Theme: uc.Theme(), Palette: p, SecondaryTone: p.Muted, TertiaryTone: p.Muted,
			PopoverBorder: p.Border, HeaderHairline: p.Border, SegmentTrackBg: p.SurfaceSubtle,
			Tx: tx, SurfaceID: "rp-b-remote", ServerID: "@mac-studio",
			AnchorBlockID: "chat-remote-1", HostLabel: "Mac Studio",
			DevServerPorts: []int{3000},
		})
	}, 402, 874, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}, Dark: false})
	tester.Frame()

	if page.BrowserNodeID != "@mac-studio" || page.BrowserAnchorBlockID != "chat-remote-1" {
		t.Fatalf("expected BrowserNodeID/@mac-studio & BrowserAnchorBlockID/chat-remote-1, got %q %q", page.BrowserNodeID, page.BrowserAnchorBlockID)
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


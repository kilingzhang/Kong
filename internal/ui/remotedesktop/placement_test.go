package remotedesktop

import (
	"kong/internal/ui/live"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

var rdPlacedHost = kongproto.HostRecord{ID: "rec", HostID: "host", Label: "Studio"}

// newPanelSession is a live session shown in the side panel.
func newPanelSession(t *testing.T) (*Controller, *fakeHost, *remoteDesktopState) {
	t.Helper()
	r, h := newTestController(t)
	h.anchorBlockID = "chat"
	st, key, _ := r.activatePoolKey(rdPlacedHost)
	st.open, st.gen, st.connMeta.sessionKey = true, r.allocateGen(), key
	st.hostID, st.recordID, st.label = "host", "rec", "Studio"
	st.phase, st.sessionID = remoteDesktopStreaming, "rhs"
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.softKB.modifiers = map[string]bool{}
	st.connMeta.embeddedRPBlockID, st.connMeta.embeddedSurfaceID, _ = h.EnsureEmbeddedTab("chat", "Studio")
	return r, h, st
}

func rdAwayTester(r *Controller, rpID, surfID string) *ui.Tester {
	return ui.NewTester(func() {
		r.RenderEmbeddedSurface(EmbeddedSurfaceOpts{
			Palette: kit.Colors(true), Tx: r.host.Tx(), RightPanelID: rpID, SurfaceID: surfID,
			ContentPaneW: live.Just(float32(460)), OnClose: func() {}, OnPopOut: r.PopOutToWindow,
		})
	}, 460, 600)
}

func TestScreenMovesBetweenPanelAndWindowWithoutReconnecting(t *testing.T) {
	r, h, st := newPanelSession(t)
	rpID, surfID, gen := h.embeddedRPID, h.embeddedSurfID, st.gen

	r.PopOutToWindow()
	if !h.windowOpen || r.IsEmbeddedAt(rpID, surfID) || h.embeddedSurfID != surfID {
		t.Fatalf("pop out: window %v, still embedded %v, tab %q", h.windowOpen, r.IsEmbeddedAt(rpID, surfID), h.embeddedSurfID)
	}
	if title, ok := r.EmbeddedTitle(rpID, surfID); !ok || title != "Studio" {
		t.Fatalf("the way back tab keeps the host name, got %q %v", title, ok)
	}
	tt := rdAwayTester(r, rpID, surfID)
	tt.Frame()
	for _, want := range []string{"This screen is open in its own window.", "Show window", "Bring back here"} {
		if !tt.HasText(want) {
			t.Fatalf("side panel tab misses %q: %v", want, tt.Texts())
		}
	}

	// Opening it again from the main window shows the window, not a second copy.
	shown := h.windowShown
	r.OpenHost(rdPlacedHost)
	if h.windowShown <= shown || !r.screenInOwnWindow() {
		t.Fatal("opening again should show the window and leave the screen there")
	}
	r.OpenForBlock("chat")
	if !r.screenInOwnWindow() {
		t.Fatal("the panel button should not pull the screen out of its window")
	}
	if got := r.OpenHostEmbedded(rdPlacedHost, "chat"); got != surfID || !r.screenInOwnWindow() {
		t.Fatalf("a panel tab asked for while away should be the way back, got %q", got)
	}

	tt.Frame()
	tt.Click("Bring back here")
	tt.Frame()
	if h.windowOpen || !r.IsEmbeddedAt(rpID, surfID) || st.gen != gen || st.phase != remoteDesktopStreaming {
		t.Fatalf("bring back: window %v, embedded %v, gen %d/%d", h.windowOpen, r.IsEmbeddedAt(rpID, surfID), st.gen, gen)
	}
}

func TestClosingTheWayBackTabKeepsTheWindow(t *testing.T) {
	r, h, st := newPanelSession(t)
	rpID, surfID := h.embeddedRPID, h.embeddedSurfID
	r.PopOutToWindow()

	r.CloseIfEmbedded(rpID, surfID, true)
	if !st.open || !h.windowOpen {
		t.Fatal("closing the tab that stands for the window must not disconnect it")
	}
}

func TestDisconnectingFromTheWindowRemovesTheWayBackTab(t *testing.T) {
	r, h, st := newPanelSession(t)
	r.PopOutToWindow()

	r.DisconnectSession(st.connMeta.sessionKey, false)
	if h.windowOpen || h.embeddedSurfID != "" || r.IsOpen() {
		t.Fatalf("window %v, tab %q, open %v", h.windowOpen, h.embeddedSurfID, r.IsOpen())
	}
}

func TestSmallWindowRestoresToWhereItWasShrunkFrom(t *testing.T) {
	r, h, st := newPanelSession(t)
	rpID, surfID := h.embeddedRPID, h.embeddedSurfID

	r.enterRDMiniMonitor(st)
	if !st.appLib.miniMonitor.active || !h.windowOpen {
		t.Fatal("shrinking from the panel opens the small window")
	}
	r.exitRDMiniMonitor(st)
	if h.windowOpen || !r.IsEmbeddedAt(rpID, surfID) {
		t.Fatal("restoring should return to the side panel")
	}

	r.PopOutToWindow()
	r.enterRDMiniMonitor(st)
	r.exitRDMiniMonitor(st)
	if !h.windowOpen || !r.screenInOwnWindow() || st.appLib.miniMonitor.active {
		t.Fatal("restoring should return to the window it came from")
	}
}

func TestEscapeNeverEndsALiveScreenInItsWindow(t *testing.T) {
	r, _, st := newPanelSession(t)
	r.PopOutToWindow()
	tt := ui.NewTester(r.WindowView, 1240, 780)
	tt.Frame()

	st.menusA.infoMenuOpen = true
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if st.menusA.infoMenuOpen || !r.IsOpen() {
		t.Fatal("Escape closes the menu and nothing else")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !r.IsOpen() || st.phase != remoteDesktopStreaming {
		t.Fatal("Escape must not disconnect a live screen")
	}

	st.phase = remoteDesktopError
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if r.IsOpen() {
		t.Fatal("Escape closes a window that never got a screen")
	}
}

func TestDisconnectingAnotherHostKeepsTheTabOnScreen(t *testing.T) {
	r, h, first := newPanelSession(t)
	firstKey, tab := first.connMeta.sessionKey, first.panelTab()
	second, key, _ := r.activatePoolKey(kongproto.HostRecord{ID: "rec-2", HostID: "host-2", Label: "Mini"})
	second.open, second.gen, second.connMeta.sessionKey = true, r.allocateGen(), key
	second.connMeta.embeddedRPBlockID, second.connMeta.embeddedSurfaceID = tab.rpID, tab.surfID

	r.DisconnectSession(firstKey, false)
	if h.embeddedSurfID != tab.surfID || !r.IsEmbeddedAt(tab.rpID, tab.surfID) {
		t.Fatalf("the host on screen lost its tab: %q", h.embeddedSurfID)
	}
}

package remotedesktop

import (
	"bytes"
	"errors"
	"image/png"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/screenapp"
	"kong/internal/kongproto"
)

var rdOtherHost = kongproto.HostRecord{ID: "rec-2", HostID: "host-2", Label: "Office"}

func newScreenAppController(t *testing.T) (*Controller, *fakeHost) {
	t.Helper()
	r, h := newTestController(t)
	h.screenApps = true
	h.anchorBlockID = "chat"
	h.hosts = []kongproto.HostRecord{rdPlacedHost, rdOtherHost}
	t.Cleanup(func() { r.CloseAll(false) })
	return r, h
}

func TestEachComputerOpensInItsOwnApp(t *testing.T) {
	r, h := newScreenAppController(t)

	r.OpenHost(rdPlacedHost)
	r.OpenHost(rdOtherHost)
	r.OpenHost(rdPlacedHost)
	if len(h.startedApps) != 2 || h.startedApps[0].shown != 1 {
		t.Fatalf("want one app per computer and the open one shown again: %d apps", len(h.startedApps))
	}
	if r.IsOpen() || h.windowOpen || h.embeddedSurfID != "" {
		t.Fatalf("the main app should hold no session: open %v, window %v, tab %q", r.IsOpen(), h.windowOpen, h.embeddedSurfID)
	}

	h.startedApps[1].report = screenapp.Report{Label: "Office", Phase: "streaming", Tier: "active", Controlling: true}
	sessions := r.ResidentSessions()
	if len(sessions) != 2 || sessions[0].Label != "Studio" || sessions[0].Phase != "connecting" ||
		sessions[1].Phase != "streaming" || !sessions[1].Controlling {
		t.Fatalf("both computers should be listed with what their apps report: %+v", sessions)
	}
	if links := r.ActiveMediaLinks(); len(links) != 1 || links[0].Label != "Office" {
		t.Fatalf("only a computer that reported has a link: %+v", links)
	}

	r.FocusSession(sessions[1].Key)
	r.ToggleFloatingPiPForSession(sessions[1].Key)
	if h.startedApps[1].shown != 1 || h.startedApps[1].minimon != 1 {
		t.Fatal("the menu's actions should reach that computer's app")
	}
	r.DisconnectSession(sessions[0].Key, true)
	if !h.startedApps[0].closed || h.startedApps[1].closed || len(r.ResidentSessions()) != 1 {
		t.Fatal("disconnecting one computer should close only its app")
	}
	r.CloseAll(true)
	if !h.startedApps[1].closed || len(r.ResidentSessions()) != 0 {
		t.Fatal("closing all should close the apps")
	}
}

func TestAnAppThatQuitsIsForgotten(t *testing.T) {
	r, h := newScreenAppController(t)
	r.OpenHost(rdPlacedHost)

	h.startedApps[0].exit()
	if len(r.ResidentSessions()) != 0 {
		t.Fatal("a computer whose app quit is no longer connected")
	}
	r.OpenHost(rdPlacedHost)
	if len(h.startedApps) != 2 {
		t.Fatal("opening it again should start a new app")
	}
}

func TestPoppingOutGivesTheScreenItsApp(t *testing.T) {
	r, h, st := newPanelSession(t)
	h.screenApps, h.hosts = true, []kongproto.HostRecord{rdPlacedHost}
	t.Cleanup(func() { r.CloseAll(false) })
	rpID, surfID := h.embeddedRPID, h.embeddedSurfID

	r.PopOutToWindow()
	if len(h.startedApps) != 1 || st.open || h.windowOpen || h.embeddedSurfID != surfID {
		t.Fatalf("pop out: %d apps, session open %v, window %v, tab %q", len(h.startedApps), st.open, h.windowOpen, h.embeddedSurfID)
	}
	if title, ok := r.EmbeddedTitle(rpID, surfID); !ok || title != "Studio" || r.EmbeddedHostArg(rpID, surfID) != "rec" {
		t.Fatalf("the way back tab keeps the computer: %q %q", title, r.EmbeddedHostArg(rpID, surfID))
	}
	tt := rdAwayTester(r, rpID, surfID)
	tt.Frame()
	tt.Click("Show window")
	tt.Frame()
	if h.startedApps[0].shown != 1 {
		t.Fatal("Show window should bring the app forward")
	}

	tt.Click("Bring back here")
	tt.Frame()
	if !h.startedApps[0].closed || !r.IsEmbeddedAt(rpID, surfID) || !h.opensInPanel["rec"] {
		t.Fatalf("bring back: closed %v, embedded %v, remembered %v", h.startedApps[0].closed, r.IsEmbeddedAt(rpID, surfID), h.opensInPanel["rec"])
	}
	r.OpenHost(rdPlacedHost)
	if len(h.startedApps) != 1 || !r.IsEmbeddedAt(rpID, surfID) {
		t.Fatal("a computer moved to the panel should keep opening there")
	}
}

func TestTheWayBackTabGoesWithItsApp(t *testing.T) {
	r, h := newScreenAppController(t)
	r.OpenHost(rdPlacedHost)
	surfID := r.OpenHostEmbedded(rdPlacedHost, "chat")
	if surfID == "" || h.startedApps[0].shown != 1 || len(h.startedApps) != 1 || r.IsOpen() {
		t.Fatal("asking for a panel tab of a computer in its app should give the way back")
	}

	h.startedApps[0].exit()
	if h.embeddedSurfID != "" {
		t.Fatalf("the way back tab outlived its app: %q", h.embeddedSurfID)
	}
}

func TestAnAppThatCannotStartLeavesTheScreenHere(t *testing.T) {
	r, h := newScreenAppController(t)
	h.startScreenAppErr = errors.New("no more processes")

	r.OpenHost(rdPlacedHost)
	if !h.windowOpen || !r.IsOpen() || len(h.toasts) != 1 {
		t.Fatalf("window %v, open %v, toasts %v", h.windowOpen, r.IsOpen(), h.toasts)
	}
}

func TestAScreenAppDocksThroughTheMainApp(t *testing.T) {
	r, h, _ := newPanelSession(t)
	r.PopOutToWindow()
	docked := 0
	h.anchorBlockID, h.mainDock = "", func() { docked++ }

	tt := ui.NewTester(r.WindowView, 1240, 780)
	tt.Frame()
	btn, found := tt.AccessByRole(ui.RoleButton, h.Tx().RemoteDesktopDockInSidebar())
	if !found {
		t.Fatalf("a screen app should offer the way back to the main window: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: btn.Bounds.X + btn.Bounds.W/2, Y: btn.Bounds.Y + btn.Bounds.H/2})
	if docked != 1 {
		t.Fatal("it should ask the main app")
	}
}

func TestScreenAppInitials(t *testing.T) {
	for label, want := range map[string]string{
		"dev-remote": "DR", "Studio": "ST", "Lee's MacBook Pro": "LS", "build-pc": "BP", "mac 2": "M2", "工作电脑": "工", "x": "X", "  ": "?",
	} {
		if got := rdScreenInitials(label); got != want {
			t.Errorf("initials of %q: %q, want %q", label, got, want)
		}
	}
}

func TestScreenAppIconIsADockSizedPNG(t *testing.T) {
	data, err := ScreenAppIcon("host", "dev-remote")
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Dx() != 2*rdScreenIconSize || img.Bounds().Dy() != 2*rdScreenIconSize {
		t.Fatalf("icon: %v %v", img.Bounds(), err)
	}
	if _, _, _, alpha := img.At(4, 4).RGBA(); alpha != 0 {
		t.Fatal("the icon's corners should be clear")
	}
}

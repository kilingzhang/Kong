package remotedesktop

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

func TestPortraitTrackpadZoneSurvivesTopAnchoredZoom(t *testing.T) {
	st := &remoteDesktopState{}
	st.cursorClip.trackpadMode = true
	st.leaseID = "lease-trackpad"
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.decoder.frameW, st.decoder.frameH = 2448, 1376

	bounds := ui.Rect{W: 402, H: 697}

	fitZone, ok := remoteDesktopPortraitTrackpadZoneRect(st, bounds, true)
	if !ok {
		t.Fatal("expected the portrait trackpad zone in fit mode")
	}
	if fitZone.Y < 450 || fitZone.H < 140 {
		t.Fatalf("fit trackpad zone = %+v, want a lower band above the thumb controls", fitZone)
	}

	// Actual-size zoom pins the frame to the top of the native iOS surface.
	// The lower band must keep the trackpad affordance instead of vanishing.
	st.zoom = 2.03
	zoomZone, ok := remoteDesktopPortraitTrackpadZoneRect(st, bounds, true)
	if !ok {
		t.Fatal("expected the portrait trackpad zone at actual-size zoom")
	}
	if zoomZone.Y < 450 || zoomZone.H < 140 {
		t.Fatalf("zoomed trackpad zone = %+v, want a lower band above the thumb controls", zoomZone)
	}
	if zoomZone.Y+zoomZone.H > bounds.H-70 {
		t.Fatalf("zoomed trackpad zone = %+v overlaps the bottom thumb controls", zoomZone)
	}

	// A centered fallback surface has no lower letterbox once zoomed.
	if _, ok := remoteDesktopPortraitTrackpadZoneRect(st, bounds, false); ok {
		t.Fatal("centered zoom must not claim a lower trackpad band")
	}

	// Once the zoomed frame fills the viewport there is no lower band left.
	st.zoom = 3.2
	if _, ok := remoteDesktopPortraitTrackpadZoneRect(st, bounds, true); ok {
		t.Fatal("trackpad zone should disappear when the zoomed frame fills the canvas")
	}
}

func TestPortraitTrackpadZoneRequiresPortraitTrackpadLease(t *testing.T) {
	st := &remoteDesktopState{}
	st.cursorClip.trackpadMode = true
	st.leaseID = "lease-trackpad"
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.decoder.frameW, st.decoder.frameH = 2448, 1376

	if _, ok := remoteDesktopPortraitTrackpadZoneRect(st, ui.Rect{W: 697, H: 402}, true); ok {
		t.Fatal("landscape must not show the portrait trackpad zone")
	}

	st.softKB.keyboardOpen = true
	if _, ok := remoteDesktopPortraitTrackpadZoneRect(st, ui.Rect{W: 402, H: 697}, true); ok {
		t.Fatal("soft keyboard must hide the portrait trackpad zone")
	}
	st.softKB.keyboardOpen = false

	st.cursorClip.trackpadMode = false
	if _, ok := remoteDesktopPortraitTrackpadZoneRect(st, ui.Rect{W: 402, H: 697}, true); ok {
		t.Fatal("direct-touch mode must not show the trackpad zone")
	}
	st.cursorClip.trackpadMode = true

	st.leaseID = ""
	if _, ok := remoteDesktopPortraitTrackpadZoneRect(st, ui.Rect{W: 402, H: 697}, true); ok {
		t.Fatal("view-only mode must not show the trackpad zone")
	}
}

func TestPortraitTrackpadZoneRendersAtTopAnchoredZoom(t *testing.T) {
	r, h := newTestController(t)
	h.desktop = false
	h.phone = true
	st := r.remoteDesktopState()
	st.open = true
	st.phase = remoteDesktopStreaming
	st.leaseID = "lease-trackpad"
	st.codec = kongproto.RemoteHostCodecHEVC
	st.decoder.frameW, st.decoder.frameH = 2448, 1376
	st.decoder.hasDecodedFrame = true
	st.surface = fakeRemoteSurface{h: 1}
	st.svc = &fakeRemoteViewService{surf: st.surface}
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.cursorClip.trackpadMode = true
	st.zoom = 2.03

	p := kit.Colors(true)
	tt := ui.NewTesterWith(func(c *ui.Context) {
		ch := remoteDesktopChrome(p)
		ui.Box(c).Fill().Children(func() {
			r.renderRDVideoCanvas(c, p, ch, h.Tx(c), true)
		})
	}, 402, 720, ui.TesterOptions{Dark: true})
	tt.Frame()

	if !tt.HasText(h.Msg().RemoteDesktopTrackpadGuide()) {
		t.Fatalf("zoomed portrait trackpad guide missing; texts=%v", tt.Texts())
	}
	saveRemoteHostSnapshot(t, tt, "rd-mobile-zoom-top-trackpad-402")
}

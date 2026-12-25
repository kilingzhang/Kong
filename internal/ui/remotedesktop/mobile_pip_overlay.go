package remotedesktop

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	rdMobilePiPWidth    float32 = 184
	rdMobilePiPHeight   float32 = 138
	rdMobilePiPHeaderH  float32 = 28
	rdMobilePiPActionsH float32 = 34
)

type rdMobilePiPPosKey struct{}

type rdMobilePiPDragState struct {
	Offset ui.Point
}

type rdMobilePiPBoundsArgs struct {
	viewW, viewH             float32
	top, right, bottom, left float32
	anchorRight              float32
	anchorBottom             float32
}

func rdMobilePiPDragBounds(a rdMobilePiPBoundsArgs) (ui.Rect, float32, float32, float32, float32) {
	if a.viewW <= 0 || a.viewH <= 0 {
		return ui.Rect{}, 0, 0, 0, 0
	}
	baseX := a.viewW - a.anchorRight - rdMobilePiPWidth
	baseY := a.viewH - a.anchorBottom - rdMobilePiPHeight
	minX := max(float32(12), a.left+12)
	maxX := max(minX, a.viewW-a.anchorRight-rdMobilePiPWidth)
	minY := max(float32(12), a.top+8)
	maxY := max(minY, a.viewH-max(float32(16), a.bottom+12)-rdMobilePiPHeight)
	minDX := minX - baseX
	maxDX := max(minDX, maxX-baseX)
	minDY := minY - baseY
	maxDY := max(minDY, maxY-baseY)
	bounds := ui.Rect{
		X: minDX,
		Y: minDY,
		W: max(float32(0), maxDX-minDX),
		H: max(float32(0), maxDY-minDY),
	}
	return bounds, minDX, maxDX, minDY, maxDY
}

func rdMobilePiPDotColor(ch rdChromePalette, st *remoteDesktopState) ui.Color {
	if st == nil {
		return ch.info
	}
	switch {
	case st.residency.reconnecting || st.phase == remoteDesktopConnecting:
		return ch.amber
	case st.phase == remoteDesktopStreaming:
		return ch.emerald
	default:
		return ch.info
	}
}

func (r *Controller) renderMobilePiPPreviewCanvas(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	ui.Box(c.Key("rd-mobile-pip-preview")).Grow(1).FillWidth().MinHeight(0).Background(ch.stageBg).Clip().Children(func() {
		switch {
		case st.surface != nil && st.usesNativeVideoSurface():
			ui.NativeView(c, st.surface).Fill()
		case st.decoder.videoBitmap != nil:
			ui.Image(c, st.decoder.videoBitmap).Fill().Fit(ui.Contain)
		case st.decoder.jpeg != nil:
			ui.Image(c, st.decoder.jpeg).Fill().Fit(ui.Contain)
		case st.appShot.appShotBmp != nil:
			ui.Image(c, st.appShot.appShotBmp).Fill().Fit(ui.Contain)
		default:
			ui.Column(c).Fill().Center().Gap(4).Padding(6).Children(func() {
				kit.WSRemoteDesktopIcon.StandardView(c, ch.fgMuted)
				if st.residency.reconnecting {
					ui.Text(c, tx.RemoteDesktopStatusReconnecting()).FontSize(kit.FontMicro).TextColor(ch.amber).SingleLine().Ellipsis("…")
				}
			})
		}
		// Transparent hit overlay so double-tap expands PiP and card drag is not stolen by ui.NativeView.
		hit := ui.Box(c.Key("rd-mobile-pip-hit")).Absolute().Fill()
		hit.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 && ev.Clicks >= 2 {
				r.exitRDFloatingPiP(st)
				return true
			}
			return false
		})
	})
}

func (r *Controller) renderMobilePiPActionStrip(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, hostLabel string) {
	ui.Row(c.Key("rd-mobile-pip-actions")).FillWidth().Height(rdMobilePiPActionsH).Shrink(0).
		Padding(3, 6).Gap(6).AlignItems(ui.Center).
		Background(ch.barBg).BorderWidth(0.5, 0, 0, 0).BorderColor(ch.pillBorder).Children(func() {
		snapBtn := ui.ButtonBase(c.Key("rd-mobile-pip-snap")).Grow(1).MinWidth(0).Height(28).Padding(0, 6).Radius(7).
			Center().Background(ch.accent).Label(tx.MobileRDPiPSendSnap())
		snapBtn.Children(func() {
			ui.Text(c, tx.MobileRDPiPSendSnap()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ui.Hex("#FFFFFF")).
				SingleLine().Ellipsis("…")
		})
		snapBtn.OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			r.sendMobilePiPSnapshot(st, hostLabel)
		})

		expandBtn := ui.ButtonBase(c.Key("rd-mobile-pip-expand")).Grow(1).MinWidth(0).Height(28).Padding(0, 6).Radius(7).
			Center().Background(ch.pillBg).Label(tx.MobileRDPiPExpand())
		expandBtn.Children(func() {
			ui.Text(c, tx.MobileRDPiPExpand()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ch.fgPrimary).
				SingleLine().Ellipsis("…")
		})
		expandBtn.OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			r.exitRDFloatingPiP(st)
		})
	})
}

// RenderMobileInThreadPiPOverlay renders the draggable in-thread Remote Desktop PiP overlay on mobile viewports.
func (r *Controller) RenderMobileInThreadPiPOverlay(c *ui.Context, p kit.Palette) {
	if r == nil || c == nil {
		return
	}
	st := r.remoteDesktopState()
	if !st.open || !st.appLib.miniMonitor.active || st.residency.parkedInBackground {
		return
	}
	if r.host.IsDesktopPlatform() && !r.host.PhoneWorkspace() {
		return
	}

	viewW, viewH := c.Size()
	if viewW <= 0 || viewH <= 0 {
		viewW, viewH = r.host.ViewportSize(nil)
	}
	top, right, bottom, left := c.SafeArea()
	anchorRight := max(float32(12), right+12)
	anchorBottom := max(float32(116), bottom+96)
	dragBounds, minDX, maxDX, minDY, maxDY := rdMobilePiPDragBounds(rdMobilePiPBoundsArgs{
		viewW: viewW, viewH: viewH,
		top: top, right: right, bottom: bottom, left: left,
		anchorRight: anchorRight, anchorBottom: anchorBottom,
	})

	pos := ui.Local(c.Root(), rdMobilePiPPosKey{}, func() rdMobilePiPDragState {
		return rdMobilePiPDragState{}
	})
	pos.Offset.X = max(minDX, min(maxDX, pos.Offset.X))
	pos.Offset.Y = max(minDY, min(maxDY, pos.Offset.Y))

	dragAnim := kit.MotionInstantDrag
	if !r.host.MotionDisabled(c) && !kit.MotionContextDisabled(c) {
		dragAnim = kit.MotionDragSettleAnimForMode(kit.MotionContextMode(c))
	}

	tx := r.host.Tx(c)
	ch := remoteDesktopChrome(p)
	bindRemoteDesktopClipboardServices(st, c.Services())
	hostLabel := kit.FirstDisplayHostLabel(st.label)
	if hostLabel == "" {
		hostLabel = tx.RemoteDesktopTitle()
	}

	ui.Overlay(c, func() {
		card := ui.Column(c.Key("rd-mobile-inthread-pip")).Absolute().
			Right(anchorRight).Bottom(anchorBottom).ZIndex(900).
			Size(rdMobilePiPWidth, rdMobilePiPHeight).Radius(14).Clip().
			Background(ui.RGBA(17, 19, 27, 0.94)).
			Border(0.5, ui.RGBA(255, 255, 255, 0.18)).
			Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.45))
		card.Draggable(&pos.Offset, ui.DraggableOptions{
			Bounds:    &dragBounds,
			Animation: dragAnim,
		})
		card.Children(func() {
			ui.Row(c.Key("rd-mobile-pip-header")).FillWidth().Height(rdMobilePiPHeaderH).Shrink(0).
				Padding(0, 4, 0, 8).Gap(5).AlignItems(ui.Center).
				Background(ch.barBg).BorderWidth(0, 0, 0.5, 0).BorderColor(ch.pillBorder).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(rdMobilePiPDotColor(ch, st)).Shrink(0)
				ui.Text(c, hostLabel).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ch.fgPrimary).
					SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
				closeBtn := ui.ButtonBase(c.Key("rd-mobile-pip-close")).Size(24, 24).Shrink(0).Radius(12).
					Center().Background(ch.pillBg).Label(tx.MobileRDPiPClose())
				closeBtn.Children(func() {
					kit.CloseIcon.View(c, 12, ch.fgMuted)
				})
				closeBtn.OnClick(func() {
					kit.PlayTouchHapticLight(c)
					r.ParkActiveToBackground()
				})
			})
			r.renderMobilePiPPreviewCanvas(c, ch, tx, st)
			r.renderMobilePiPActionStrip(c, ch, tx, st, hostLabel)
		})
	})
}

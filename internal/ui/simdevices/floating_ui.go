package simdevices

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

const (
	floatingDeviceDefaultW float32 = 276
	floatingDeviceDefaultH float32 = 540
	floatingDeviceMinW     float32 = 220
	floatingDeviceMaxW     float32 = 480
	floatingDeviceMinH     float32 = 360
	floatingDeviceMaxH     float32 = 820
	floatingDeviceMargin   float32 = 16
)

func (ctrl *Controller) openFloating(target TargetRef, threadID, anchorBlockID string) {
	if ctrl == nil {
		return
	}
	f := &ctrl.Floating
	sameTarget := f.Open && f.target.Key() == target.Key()
	if !sameTarget && f.webView != nil && !f.webView.IsDestroyed() {
		f.webView.Destroy()
		f.webView = nil
		f.webViewURL = ""
	}
	if !sameTarget && f.viewID != "" {
		delete(ctrl.viewerState, f.viewID)
		delete(ctrl.viewerTargetByID, f.viewID)
		f.viewID = ""
	}
	f.Open = true
	f.serverID = kit.NormalizeServerID(target.ServerID)
	f.threadID = threadID
	f.anchorBlockID = anchorBlockID
	f.target = target
	if f.viewID == "" {
		ctrl.nextViewSeq++
		f.viewID = fmt.Sprintf("dev-float-%d", ctrl.nextViewSeq)
	}
	if f.w <= 0 {
		f.w = floatingDeviceDefaultW
	}
	if f.h <= 0 {
		f.h = floatingDeviceDefaultH
	}
	if ctrl.host != nil {
		ctrl.host.InvalidateAllWindows()
	}
}

func (ctrl *Controller) closeFloating() {
	if ctrl == nil {
		return
	}
	f := &ctrl.Floating
	if f.webView != nil && !f.webView.IsDestroyed() {
		f.webView.Destroy()
	}
	f.webView = nil
	f.webViewURL = ""
	if f.viewID != "" {
		delete(ctrl.viewerState, f.viewID)
		delete(ctrl.viewerTargetByID, f.viewID)
		f.viewID = ""
	}
	f.Open = false
	f.dragMode = floatingDragNone
	f.dragBase = ui.Point{}
	f.dragStart = ui.Point{}
	f.resizeLastPtr = ui.Point{}
	f.resizeLastMoveAt = time.Time{}
	f.resizeMoving = false
	if ctrl.host != nil {
		ctrl.host.InvalidateAllWindows()
	}
}

// RenderFloatingMiniPlayer draws the floating desktop simulator/emulator overlay
// when active.
func (ctrl *Controller) RenderFloatingMiniPlayer(c *ui.Context, t *ui.Theme, p kit.Palette) {
	if ctrl == nil || ctrl.host == nil || !ctrl.Floating.Open || !ctrl.host.DesktopPlatform() {
		return
	}
	f := &ctrl.Floating
	tx := ctrl.host.Tx(c)
	tones := ctrl.host.ChatTones(t, p)
	surf := ctrl.host.Surfaces(t, p)

	winW, winH := c.Size()
	if winW <= 0 {
		winW = 1280
	}
	if winH <= 0 {
		winH = 820
	}
	if f.w <= 0 {
		f.w = floatingDeviceDefaultW
	}
	if f.h <= 0 {
		f.h = floatingDeviceDefaultH
	}
	f.w = max(floatingDeviceMinW, min(min(floatingDeviceMaxW, winW-floatingDeviceMargin*2), f.w))
	f.h = max(floatingDeviceMinH, min(min(floatingDeviceMaxH, winH-floatingDeviceMargin*2), f.h))
	if !f.positioned {
		f.x = max(floatingDeviceMargin, winW-f.w-24)
		f.y = max(56, winH-f.h-24)
		f.positioned = true
	}
	f.x = max(floatingDeviceMargin, min(winW-f.w-floatingDeviceMargin, f.x))
	f.y = max(40, min(winH-f.h-floatingDeviceMargin, f.y))

	live := ctrl.viewerState[f.viewID]

	ui.Overlay(c, func() {
		card := ui.Column(c.Key("dev-floating-card")).Absolute().
			Radius(13).Clip().
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder)
		card.Draw(func(pt *ui.Painter, r ui.Rect) {
			pt.Shadow(r, 13, 0, 8, 28, 0, ui.RGBA(0, 0, 0, 0.24))
		})
		card.Children(func() {
			// Draggable header bar (only the title region drags so action buttons remain directly clickable)
			hdr := ui.Row(c.Key("dev-floating-hdr")).FillWidth().Height(34).Shrink(0).Padding(0, 8, 0, 0).Gap(5).
				AlignItems(ui.Center).Background(p.SurfaceSubtle)
			hdr.Children(func() {
				dragArea := ui.Row(c.Key("dev-floating-drag")).Grow(1).FillHeight().MinWidth(0).
					Padding(0, 0, 0, 10).Gap(6).AlignItems(ui.Center)
				updateFloatingMoveDrag(c, dragArea, f, winW, winH)
				dragArea.Children(func() {
					dotColor := p.Success
					if live.Status == "error" {
						dotColor = p.Danger
					} else if live.Status != "streaming" && live.Status != "" {
						dotColor = p.Warning
					}
					ui.Box(c).Size(7, 7).Radius(3.5).Shrink(0).Background(dotColor)
					ui.Text(c, firstNonEmpty(f.target.Name, tx.RpSurfaceDevice())).
						FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				})

				miniBtn := func(key, tip string, icon kit.IconRef, disabled bool, onClick func()) {
					b := ui.ButtonBase(c.Key("dev-flt-"+key)).Size(22, 22).Radius(5).Center().Shrink(0).
						Label(tip).Tooltip(tip).Disabled(disabled)
					if b.Hovered() {
						b.Background(p.Hover)
					}
					b.Children(func() { icon.ActionView(c, tones.Secondary) })
					b.OnClick(onClick)
				}

				miniBtn("home", tx.DevActHome(), kit.DevHomeIcon, false, func() {
					ctrl.EvalWebView(f.webView, `window.__kongDevice && window.__kongDevice.sendAction("home")`)
				})
				miniBtn("shot", tx.DevActScreenshot(), kit.RDCameraIcon, f.screenshotBusy, func() {
					f.screenshotBusy = true
					ctrl.host.InvalidateAllWindows()
					ctrl.saveScreenshotAsync(f.target.ServerID, f.target.HostID, f.target.DeviceID, f.target.Name, func() {
						f.screenshotBusy = false
					})
				})
				miniBtn("dock", tx.DevOpenInRightPanel(), kit.RpMaximizeIcon, false, func() {
					target := f.target
					anchor := f.anchorBlockID
					if anchor == "" {
						anchor = ctrl.host.ActiveWindowFocusedBlockID()
					}
					ctrl.closeFloating()
					if anchor != "" {
						ctrl.host.OpenRightPanelDeviceTarget(anchor, target)
					}
				})
				miniBtn("close", tx.RpTabClose(), kit.CloseIcon, false, func() {
					ctrl.closeFloating()
				})
			})
			if surf.HeaderHairline.A > 0 {
				ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
			}

			// Live viewport
			ui.Box(c.Key("dev-floating-body")).Grow(1).FillWidth().MinHeight(0).Clip().Children(func() {
				// Mount the bottom-right resize grip BEFORE the WebView so single-pass
				// size & freeze updates take effect immediately; MyGo paints .Absolute()
				// children above in-flow siblings.
				grip := ui.Box(c.Key("dev-floating-resize")).Absolute().Right(0).Bottom(0).Size(16, 16).
					Cursor(ui.CursorResizeNWSE)
				updateFloatingResizeDrag(c, grip, f, winW, winH)

				wv := ctrl.ensureWebView(ctrl.host.MainWindow(), ensureWebViewOpts{
					cur: &f.webView, curURL: &f.webViewURL, curTheme: &f.webViewTheme,
					viewID: f.viewID, target: f.target, dark: t.Dark,
					accentHex: uiColorHex(p.Accent), floating: true,
				})
				if wv != nil {
					kit.RenderResizeSmoothWebView(c, "dev-floating-wv", wv, kit.ResizeSmoothWebViewOpts{
						Background: p.Canvas,
					})
				} else {
					ui.Column(c).Fill().Center().Padding(16).Gap(6).Background(p.Canvas).Children(func() {
						kit.RpDeviceIcon.StandardView(c, p.Accent)
						ui.Text(c, f.target.Name).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
						plat := "iOS"
						if f.target.Platform == kongproto.PlatformAndroid {
							plat = "Android"
						}
						ui.Text(c, plat).FontSize(kit.FontCaption).TextColor(tones.Tertiary)
					})
				}
			})
		})
		card.Left(f.x).Top(f.y).Size(f.w, f.h)
	})
}

func updateFloatingMoveDrag(c *ui.Context, dragArea ui.Element, f *FloatingState, winW, winH float32) {
	btn, ok := dragArea.PressedButton()
	if ok && btn == 0 {
		dragArea.PressedPointer()
		ptrX, ptrY, _ := c.Root().PointerPosition()
		if f.dragMode != floatingDragMove {
			f.dragMode = floatingDragMove
			f.dragBase = ui.Point{X: f.x, Y: f.y}
			f.dragStart = ui.Point{X: ptrX, Y: ptrY}
		} else {
			f.x = max(floatingDeviceMargin, min(winW-f.w-floatingDeviceMargin, f.dragBase.X+(ptrX-f.dragStart.X)))
			f.y = max(40, min(winH-f.h-floatingDeviceMargin, f.dragBase.Y+(ptrY-f.dragStart.Y)))
		}
		dragArea.Cursor(ui.CursorGrabbing)
		kit.SetPointerDragShield(c, kit.ResizeAxisGrab)
		return
	}
	if f.dragMode == floatingDragMove {
		f.dragMode = floatingDragNone
		f.dragStart = ui.Point{}
		kit.ClearWorkspaceResizePhase(c)
	}
	dragArea.Cursor(ui.CursorGrab)
}

func updateFloatingResizeDrag(c *ui.Context, grip ui.Element, f *FloatingState, winW, winH float32) {
	btn, ok := grip.PressedButton()
	if ok && btn == 0 {
		grip.PressedPointer()
		ptrX, ptrY, _ := c.Root().PointerPosition()
		now := c.Now()
		if f.dragMode != floatingDragResize {
			f.dragMode = floatingDragResize
			f.dragBase = ui.Point{X: f.w, Y: f.h}
			f.dragStart = ui.Point{X: ptrX, Y: ptrY}
			f.resizeLastPtr = ui.Point{X: ptrX, Y: ptrY}
			f.resizeLastMoveAt = now
			f.resizeMoving = false
		} else if math.Abs(float64(ptrX-f.resizeLastPtr.X)) >= 0.5 || math.Abs(float64(ptrY-f.resizeLastPtr.Y)) >= 0.5 {
			f.resizeLastPtr = ui.Point{X: ptrX, Y: ptrY}
			f.resizeLastMoveAt = now
			f.resizeMoving = true
			f.w = max(floatingDeviceMinW, min(min(floatingDeviceMaxW, winW-f.x-floatingDeviceMargin), f.dragBase.X+(ptrX-f.dragStart.X)))
			f.h = max(floatingDeviceMinH, min(min(floatingDeviceMaxH, winH-f.y-floatingDeviceMargin), f.dragBase.Y+(ptrY-f.dragStart.Y)))
		} else if f.resizeMoving && now.Sub(f.resizeLastMoveAt) >= kit.ResizePauseSettleDelay {
			f.resizeMoving = false
		}
		kit.SetWorkspaceResizePhase(c, kit.ResizeAxisNWSE, f.resizeMoving, f.resizeLastMoveAt)
		return
	}
	if f.dragMode == floatingDragResize {
		f.dragMode = floatingDragNone
		f.dragStart = ui.Point{}
		f.resizeMoving = false
		kit.ClearWorkspaceResizePhase(c)
	}
}

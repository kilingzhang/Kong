package simdevices

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/egoist/mygo"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	if ctrl.host != nil {
		ctrl.host.InvalidateAllWindows()
	}
}

// RenderFloatingMiniPlayer draws the floating desktop simulator/emulator overlay
// when active.
func (ctrl *Controller) RenderFloatingMiniPlayer(t *ui.Theme, p kit.Palette) {
	c := ui.Current()
	live.Show(func() bool {
		return ctrl != nil && ctrl.host != nil && ctrl.Floating.Open && ctrl.host.DesktopPlatform()
	}, func() {
		f := &ctrl.Floating
		tx := ctrl.host.Tx()
		tones := live.Read(func() ChatTones { return ctrl.host.ChatTones(t, p) })
		surf := ctrl.host.Surfaces(t, p)

		live.Sync(func() {
			winW, winH := floatingRoom(c)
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
		})

		now := live.Of(func() ViewerLiveState { return ctrl.viewerState[f.viewID] })

		ui.Overlay(func() {
			card := ui.Column().Key("dev-floating-card").Style(s.Position(s.Absolute), s.Radius(13), s.Overflow(s.Clip), s.Background(surf.PopoverBg), s.BorderWidth(1), s.BorderColor(surf.PopoverBorder))
			card.Draw(func(pt *ui.Painter, r ui.Rect) {
				pt.Shadow(r, 13, 0, 8, 28, 0, s.RGBA(0, 0, 0, 0.24))
			})
			card.Children(func() {
				// Draggable header bar (only the title region drags so action buttons remain directly clickable)
				hdr := ui.Row().Key("dev-floating-hdr").Style(s.Width(s.Fill), s.Height(34), s.NoShrink(true), s.Padding(0, 8, 0, 0), s.Gap(5), s.Align(s.Center), s.Background(p.SurfaceSubtle))
				hdr.Children(func() {
					dragArea := ui.Row().Key("dev-floating-drag").Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0), s.Padding(0, 0, 0, 10), s.Gap(6), s.Align(s.Center))
					f.follow(dragArea.Style(s.Cursor(s.CursorGrab), s.Pressed(s.Cursor(s.CursorGrabbing))), func() ui.Point { return ui.Point{X: f.x, Y: f.y} }, func(to ui.Point) {
						winW, winH := floatingRoom(c)
						f.x = max(floatingDeviceMargin, min(winW-f.w-floatingDeviceMargin, to.X))
						f.y = max(40, min(winH-f.h-floatingDeviceMargin, to.Y))
						kit.SetPointerDragShield(kit.ResizeAxisGrab)
					})
					dragArea.Children(func() {
						dotColor := live.Of(func() s.Color {
							switch {
							case now().Status == "error":
								return p.Danger
							case now().Status != "streaming" && now().Status != "":
								return p.Warning
							}
							return p.Success
						})
						kit.RenderStatusDot(7, dotColor)
						ui.Text(live.Of(func() string { return firstNonEmpty(f.target.Name, tx.RpSurfaceDevice()) })).
							Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
					})

					miniBtn := func(key, tip string, icon kit.IconRef, disabled bool, onClick func()) {
						b := ui.ButtonBase().Key("dev-flt-"+key).Style(s.Width(22), s.Height(22), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
							Label(tip).Tooltip(tip).Disabled(disabled)
						b.Style(s.Hover(s.Background(p.Hover)))
						b.Children(func() { icon.ActionView(tones.Secondary) })
						b.OnClick(onClick)
					}

					miniBtn("home", tx.DevActHome(), kit.DevHomeIcon, false, func() {
						ctrl.EvalWebView(f.webView, `window.__kongDevice && window.__kongDevice.sendAction("home")`)
					})
					live.View(func() {
						miniBtn("shot", tx.DevActScreenshot(), kit.RDCameraIcon, live.Read(func() bool { return f.screenshotBusy }), func() {
							f.screenshotBusy = true
							ctrl.host.InvalidateAllWindows()
							ctrl.saveScreenshotAsync(f.target.ServerID, f.target.HostID, f.target.DeviceID, f.target.Name, func() {
								f.screenshotBusy = false
							})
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
					ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.NoShrink(true), s.Background(surf.HeaderHairline))
				}

				// Live viewport
				ui.Box().Key("dev-floating-body").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
					// Mount the bottom-right resize grip BEFORE the WebView so single-pass
					// size & freeze updates take effect immediately; MyGo paints .Absolute()
					// children above in-flow siblings.
					grip := ui.Box().Key("dev-floating-resize").Style(s.Position(s.Absolute), s.Right(0), s.Bottom(0), s.Width(16), s.Height(16), s.Cursor(s.CursorResizeNWSE))
					f.follow(grip, func() ui.Point { return ui.Point{X: f.w, Y: f.h} }, func(to ui.Point) {
						winW, winH := floatingRoom(c)
						f.w = max(floatingDeviceMinW, min(min(floatingDeviceMaxW, winW-f.x-floatingDeviceMargin), to.X))
						f.h = max(floatingDeviceMinH, min(min(floatingDeviceMaxH, winH-f.y-floatingDeviceMargin), to.Y))
						kit.SetWorkspaceResizePhase(kit.ResizeAxisNWSE)
					})

					wv := live.Read(func() *mygo.WebView {
						return ctrl.ensureWebView(ctrl.host.MainWindow(), ensureWebViewOpts{
							cur: &f.webView, curURL: &f.webViewURL, curTheme: &f.webViewTheme,
							viewID: f.viewID, target: live.Of(func() TargetRef { return f.target }), dark: t.Dark,
							accentHex: uiColorHex(p.Accent), floating: true,
						})
					})
					live.Show(func() bool { return wv != nil }, func() {
						kit.RenderResizeSmoothWebView("dev-floating-wv", wv, kit.ResizeSmoothWebViewOpts{
							Background: p.Canvas,
						})
					}, func() {
						ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(16), s.Gap(6), s.Background(p.Canvas)).Children(func() {
							kit.RpDeviceIcon.StandardView(p.Accent)
							ui.Text(live.Of(func() string { return f.target.Name })).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
							plat := live.Of(func() string {
								if f.target.Platform == kongproto.PlatformAndroid {
									return "Android"
								}
								return "iOS"
							})
							ui.Text(plat).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Tertiary))
						})
					})
				})
			})
			card.Style(live.Style(func() s.Attr { return s.Left(f.x) }), live.Style(func() s.Attr { return s.Top(f.y) }), live.Style(func() s.Attr { return s.Width(f.w) }), live.Style(func() s.Attr { return s.Height(f.h) }))
		})
	})
}

// floatingRoom is how large the window is that the floating player keeps in.
func floatingRoom(c *ui.Context) (w, h float32) {
	size := c.Size().Get()
	if w, h = size.Width, size.Height; w <= 0 {
		w = 1280
	}
	if h <= 0 {
		h = 820
	}
	return w, h
}

// follow has a press on handle move what from tells along with the pointer: set
// gets where it goes, from the press on.
func (f *FloatingState) follow(handle ui.Element, from func() ui.Point, set func(to ui.Point)) {
	var start, base ui.Point
	held := false
	handle.DragAxis().OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			held, start, base = true, ev.Window, from()
			set(base)
		case ui.PointerMove:
			if held {
				set(ui.Point{X: base.X + ev.Window.X - start.X, Y: base.Y + ev.Window.Y - start.Y})
			}
		default:
			if held {
				held = false
				kit.ClearWorkspaceResizePhase()
			}
		}
	})
}

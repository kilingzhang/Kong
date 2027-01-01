package main

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/streamreveal"
	issuesui "kong/internal/ui/issues"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	shellui "kong/internal/ui/shell"
)

// view is the main window.
func (a *app) view() {
	c, w := ui.Current(), a.wsCtrl()
	live.Sync(func() { c.SetZoom(a.resolvedUIZoom()) })
	w.FollowViewport()
	w.FollowPointer(c.Root())
	a.shell().FollowIdle()
	streamreveal.Use(a.streamRevealConfig)
	live.Sync(func() {
		a.noteChatInFront()
		a.noteSide()
		if a.subsystems.bots != nil {
			if blk, shown := a.shownBotBlock(); !shown || blk.SessionID == "" {
				a.subsystems.bots.ReleaseWorkPreview()
			}
		}
	})
	a.inWindowLook(w.UseLook, func(l windowLook) {
		a.shell().ObserveRenderDiagnostics()
		(&mainWindow{app: a, look: l}).render()
	})
}

// mainWindow is the main window as it shows in one look.
type mainWindow struct {
	*app
	look windowLook
	// guide, saver and wall are how far the first-run guide, the screensaver and
	// the session overview are in over the window, from 0 to 1.
	guide, saver, wall *ui.Animated
	radius, barH       func() float32
}

// mainCover is what covers all of the main window.
type mainCover int

const (
	coverNone mainCover = iota
	coverWall
	coverSaver
	coverGuide
	coverWebPage // a phone's full screen page
)

// cover is what covers the window now. What is beneath it does not draw.
func (v *mainWindow) cover() mainCover {
	const in = 0.999
	switch {
	case v.subsystems.browser.MobilePreview != nil && v.subsystems.browser.MobilePreviewHides():
		return coverWebPage
	case v.shell().Onboarding.Open && v.guide.Get() >= in:
		return coverGuide
	case v.shell().Screensaver.Open && v.saver.Get() >= in:
		return coverSaver
	case v.sessionOverviewOpen() && v.wall.Get() >= in:
		return coverWall
	}
	return coverNone
}

func (v *mainWindow) render() {
	t, p, m := v.look.Theme, v.look.Palette, v.look.Metrics
	v.guide, v.saver = v.shell().OnboardingProgress(), v.shell().ScreensaverProgress()
	v.wall = v.overviewCtrl().Progress(kit.MotionContextDisabled())
	v.radius = live.Of(func() float32 {
		vp := v.viewport
		if v.winLifecycle.fullScreen || !v.wsCtrl().IsDesktopPlatform() || vp.SafeTop > 0 || vp.SafeRight > 0 || vp.HWBottom > 0 || vp.SafeLeft > 0 {
			return 0
		}
		return m.WindowRadius
	})
	v.barH = live.Of(func() float32 { return v.wsCtrl().TitleBarHeight(m) })
	cover := live.Of(v.cover)
	ui.Watch(func() bool { return v.isMainSurfaceHidden() || cover() != coverNone }, func(hidden, _ bool) { v.term.NoteInView(hidden) })

	ui.Current().Root().Style(s.Background(live.Of(v.ground)), s.Radius(v.radius))
	v.renderWorkspace(func() bool { return cover() != coverNone })
	v.bindKeys(cover)
	live.Show(func() bool { return cover() == coverNone }, v.renderWorkspaceDialogs)

	frame := shellui.OverlayFrame{Theme: t, Palette: p, Radius: v.radius, BarH: v.barH, TitleBar: live.Of(v.wsCtrl().TitleBar)}
	v.shell().RenderOnboarding(frame, v.guide.Get)
	v.shell().RenderScreensaver(frame, v.saver.Get)
	live.Show(func() bool { return v.sessionOverviewOpen() || v.wall.Get() > 0.005 }, func() {
		v.overviewCtrl().TransitionLayer(v.sessionOverviewArgs(t, p), v.wall.Get)
	})
	v.renderOverlays(cover)
	live.Sync(func() {
		if v.overviewCtrl().TakeFocusRestore() && v.overviewCtrl().FocusHeld {
			ui.Current().Post(v.focusComposerAfterSessionOverview)
		}
	})
	kit.RenderWorkspaceResizeOverlay()
	// A finger takes a phone's page aside: it is over everything.
	v.subsystems.browser.RenderMobilePreview(t, p, live.Of(func() kit.ViewportProfile { return v.viewport }))
}

// ground is what the window is painted with beneath its parts.
func (v *mainWindow) ground() s.Color {
	t, p, desktop, c := v.look.Theme, v.look.Palette, v.wsCtrl().IsDesktopPlatform(), ui.Current()
	_, active, _, _ := v.mainSurfaces(t, p)
	switch {
	case v.material != 0:
		return active
	case c.Preferences().ReduceTransparency:
		opaque := t.Surface
		if !desktop {
			opaque = p.Canvas
		} else if p.ShellTint.A > 0 {
			opaque = opaque.Mix(p.ShellTint, float32(p.ShellTint.A)/255*0.88)
		}
		opaque.A = 255
		return opaque
	case c.Vibrancy().Get():
		return s.Transparent
	case !desktop:
		if active.A == 255 {
			return active
		}
		canvas := p.Canvas
		canvas.A = 255
		return canvas
	case t.Dark:
		return s.Hex("#36383c")
	}
	return s.Hex("#b4b6be")
}

// renderWorkspace draws the frame of the window with the panes in it. While
// something covers it it keeps its place and draws nothing.
func (v *mainWindow) renderWorkspace(covered func() bool) {
	t, p, c := v.look.Theme, v.look.Palette, ui.Current()
	v.renderSafeInsetBands(covered)
	shell := ui.Column().Key("shell").Hidden(covered).Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(v.radius))
	if v.look.Guides {
		shell.Debug()
	}
	if v.look.Material == 0 {
		shell.Style(live.Style(func() s.Attr {
			prefs := c.Preferences()
			switch {
			case !v.wsCtrl().IsDesktopPlatform() && !c.Vibrancy().Get():
				return s.Of()
			case !prefs.ReduceTransparency:
				return s.Background(kit.ShellGlassBackdrop(p))
			case prefs.HighContrast:
				return s.Of(s.BorderWidth(1), s.BorderColor(t.Border))
			}
			return s.Of()
		}))
	}
	shell.Children(func() { v.wsCtrl().RenderShell(t, p, v.look.Metrics) })
}

// renderSafeInsetBands has the column of sides and the list beside it go on
// under the screen's rounded corners.
func (v *mainWindow) renderSafeInsetBands(covered func() bool) {
	t, p, w := v.look.Theme, v.look.Palette, v.wsCtrl()
	surface, _, _, _ := v.mainSurfaces(t, p)
	if surface.A == 0 {
		return
	}
	edge, edgeWidth := v.sidebarEdgeColor(t.Dark, p)
	column := func() float32 { return v.viewport.SafeLeft + w.SideColumnTaken() }
	list := func() float32 { return w.SideWidth(max(0, v.viewport.UsableW)) - w.SideColumnTaken() }
	band := func(key string, place func(safe kit.ViewportProfile) s.Attr) ui.Element {
		return ui.Box().Key(key).IgnoreInput(true).Style(s.Position(s.Absolute), s.Background(surface), live.Style(func() s.Attr { return place(v.viewport) }))
	}
	live.Show(func() bool {
		vp := v.viewport
		return !covered() && !w.NavA.CompactWorkspace && (vp.SafeTop > 0 || vp.SafeRight > 0 || vp.HWBottom > 0 || vp.SafeLeft > 0)
	}, func() {
		for _, part := range []struct {
			key     string
			x, wide func() float32
		}{
			{"side", func() float32 { return 0 }, column},
			{"sidebar", column, list},
		} {
			top := band(part.key+"-safe-top", func(safe kit.ViewportProfile) s.Attr {
				return s.Of(s.Left(part.x()), s.Width(part.wide()), s.Top(0), s.Height(safe.SafeTop))
			})
			bottom := band(part.key+"-safe-bottom", func(safe kit.ViewportProfile) s.Attr {
				return s.Of(s.Left(part.x()), s.Width(part.wide()), s.Bottom(0), s.Height(safe.HWBottom))
			})
			if edge.A > 0 {
				top.Style(s.BorderWidth(0, edgeWidth, 0, 0), s.BorderColor(edge))
				bottom.Style(s.BorderWidth(0, edgeWidth, 0, 0), s.BorderColor(edge))
			}
		}
		band("side-safe-left", func(safe kit.ViewportProfile) s.Attr {
			return s.Of(s.Left(0), s.Width(safe.SafeLeft), s.Top(safe.SafeTop), s.Bottom(safe.HWBottom))
		})
	})
}

// bindKeys has the keys of the window do their work while nothing that takes them
// is over it.
func (v *mainWindow) bindKeys(cover func() mainCover) {
	live.Show(func() bool {
		return cover() == coverNone && !v.shell().Screensaver.Open && !v.sessionOverviewOpen()
	}, v.shortcuts().Register)
	live.Show(func() bool { return cover() == coverNone && !v.shell().Screensaver.Open }, func() {
		// Where Back is a key of the window, the engine takes the swipe from the
		// screen's left edge for it. By touch that swipe belongs to the pages.
		if !kit.UsesTouchControls() {
			for _, way := range []struct {
				key ui.Key
				dir int
			}{{ui.KeyBack, -1}, {ui.KeyForward, 1}} {
				ui.Shortcut(0, way.key, func() {
					if !v.navigateFocusedBrowserHistory(way.dir) {
						v.chatCtrl().NavigateHistory(way.dir)
					}
				})
			}
		}
		live.Show(func() bool {
			return !v.shell().Onboarding.Open && !v.shell().Feedback.Open && !v.usage.IsBlockingOverlayOpen() &&
				!v.settings.Window.InWindowOpen && !v.chatCtrl().State.PaletteNav.PaletteOpen
		}, func() {
			ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyT, func() {
				if win := v.wsCtrl().EnsureLayout().ActiveWindow(); win != nil {
					v.wsCtrl().ReopenLastClosedRightPanelTab(win.FocusedBlockID)
				}
			})
		})
	})
}

// renderWorkspaceDialogs draws what the panes and the list ask and show over the
// window.
func (v *mainWindow) renderWorkspaceDialogs() {
	t, p := v.look.Theme, v.look.Palette
	v.usage.RenderOverlay(t, p)
	v.sidebarUI().RenderQuickPaletteOverlay(p)
	v.sidebarUI().RenderDecisionDeckOverlay(p)
	v.sidebarUI().RenderSettleReadConfirmOverlay(p)
	v.chatCtrl().AgentRollbackOverlay()
	v.chatCtrl().AgentStopConfirmOverlay()
	v.chatCtrl().AgentSwitchConfirmOverlay()
	v.companion().RenderSideChatDeleteOverlay(t, p)
	v.worktreeUI().RenderOrphanDeleteModal(t, p, v.agentChatTones(t, p), v.agentSurfaces(t, p), v.tx())
	v.media().RenderVideoPreviewOverlay(p)
}

// renderOverlays draws what the app shows over the window. The guide and the
// screensaver let fewer of them through than the rest.
func (v *mainWindow) renderOverlays(cover func() mainCover) {
	t, p, m := v.look.Theme, v.look.Palette, v.look.Metrics
	app := live.Of(func() bool { return cover() <= coverWall })
	always := live.Of(func() bool { return cover() != coverWebPage })
	live.Show(app, func() { v.renderPlatformSettings(p) })
	live.Show(func() bool { return app() || cover() == coverGuide }, func() { v.renderGlobalRemoteModals(p, false) })
	live.Show(app, func() {
		v.subsystems.simDevices.RenderFloatingMiniPlayer(t, p)
		v.botsUI().RenderOverlays(p)
		v.issuesUI().RenderDialogs(issuesui.Args{Theme: t, Palette: p, Tx: v.tx()})
		v.renderWorkflowDialogs(t, p)
	})
	live.Show(always, func() {
		v.shell().RenderFeedbackOverlay(p, false)
		v.media().RenderImagePreviewOverlayForWindow(p, false)
		v.media().RenderEditorOverlayForWindow(p, false)
	})
	live.Show(app, func() {
		v.voice().RenderMobileFloatingVoicePill(p)
		v.shell().RenderServerUpdateOverlay(p)
	})
	live.Show(always, func() {
		v.shell().RenderMobileCapturePromptOverlay(p)
		v.shell().RenderToasts(p)
		v.shell().NotificationOverlay(p)
	})
	live.Show(app, func() {
		v.shell().RenderMetalDebugHUD(func() float32 { return shellui.MetalHUDTopOffset(v.barH(), m.PaneHeaderHeight) })
		v.shell().RenderLayoutGuides(p)
	})
}

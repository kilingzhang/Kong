package chat

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/chat/answerview"
	"kong/internal/ui/kit"
)

const (
	// agentFullscreenNativeMaxW is the widest a native card's blocks run in
	// the viewer: wider tables and charts, still readable lines.
	agentFullscreenNativeMaxW = 1080
	// agentFullscreenHTMLMaxW is the widest an HTML card's page runs in the
	// viewer.
	agentFullscreenHTMLMaxW = 1280
)

// agentCardFullscreen is the card the full screen viewer shows. It holds
// the card's own state, so the viewer and the card in the conversation show
// the same thing: the tab, sort, and checks of a native card, the live page
// of an HTML card or an app.
type agentCardFullscreen struct {
	blockID     string
	projectRoot string
	title       string
	subtitle    string

	native nativeCardSource
	// nativePath names the Card of the native tree the viewer shows.
	nativePath string
	html       *agentHTMLCardState
	mcp        *agentMcpAppCardState

	// scroll is the place in the page of an HTML card, and swipe a finger's
	// swipe back to the conversation.
	scroll ui.ScrollState
	swipe  ui.Point
}

// openCardFullscreen shows a card in the full screen viewer, in place of
// any card it showed.
func (a *Controller) openCardFullscreen(fs *agentCardFullscreen) {
	if a == nil || fs == nil {
		return
	}
	if fs.html != nil && !fs.html.enterFullscreen() {
		return
	}
	a.cardMu.Lock()
	prev := a.fullscreenCard
	a.fullscreenCard = fs
	a.cardMu.Unlock()
	if prev != nil && prev != fs {
		a.releaseCardFullscreen(prev)
	}
	a.Host.InvalidateAllWindows()
}

// closeCardFullscreen closes the viewer, giving its card back to the
// conversation.
func (a *Controller) closeCardFullscreen() {
	if a == nil {
		return
	}
	a.cardMu.Lock()
	prev := a.fullscreenCard
	a.fullscreenCard = nil
	a.cardMu.Unlock()
	if prev == nil {
		return
	}
	a.releaseCardFullscreen(prev)
	a.Host.InvalidateAllWindows()
}

// closeCardFullscreenFor closes the viewer if it shows the app st.
func (a *Controller) closeCardFullscreenFor(st *agentMcpAppCardState) {
	a.cardMu.Lock()
	cur := a.fullscreenCard
	a.cardMu.Unlock()
	if cur != nil && cur.mcp == st {
		a.closeCardFullscreen()
	}
}

func (a *Controller) releaseCardFullscreen(fs *agentCardFullscreen) {
	if fs.html != nil {
		fs.html.exitFullscreen()
	}
	if fs.mcp != nil {
		a.exitMcpAppFullscreen(fs.mcp)
	}
}

// cardFullscreenForBlock is the card the viewer shows for a conversation
// block, if any.
func (a *Controller) cardFullscreenForBlock(blockID string) *agentCardFullscreen {
	if a == nil {
		return nil
	}
	a.cardMu.Lock()
	defer a.cardMu.Unlock()
	fs := a.fullscreenCard
	if fs == nil || (fs.blockID != "" && fs.blockID != blockID) {
		return nil
	}
	return fs
}

// renderAgentCardFullscreenOverlay shows the full screen viewer over the
// whole window: the card's title and a close button on top, the card's
// content using all the room below. Escape closes it.
func (a *Controller) renderAgentCardFullscreenOverlay(c *ui.Context, rc *chatPaneRenderCtx) {
	if a == nil || rc == nil || rc.Blk == nil {
		return
	}
	fs := a.cardFullscreenForBlock(rc.Blk.ID)
	if fs == nil {
		return
	}
	if fs.mcp != nil && (!fs.mcp.isFullscreen() || fs.mcp.isClosed()) {
		// The app went back inline, or its card went.
		a.closeCardFullscreen()
		return
	}
	t, p := rc.T, rc.P
	if fs.html != nil {
		a.syncAgentHTMLCard(fs.html, a.agentHTMLCardStyleFor(t.Dark))
	}
	bg := kit.PhonePageCanvas(t.Dark, p)
	if fs.native == nil {
		bg = agentVisualCardBackgroundColor(t.Dark)
	}
	open, left := true, false
	dialog := ui.DialogBase(c.Key("agent-card-fullscreen"), &open, func(backdrop, panel ui.Element) {
		backdrop.Background(bg)
		panel.Column().Fill().MinWidth(0).MinHeight(0).Background(bg).Label(fs.title)
		if fs.native != nil && !a.Host.AgentMotionDisabled(c) {
			// The web views of HTML cards and apps show at once: their
			// pages are native views that do not take part in motion.
			panel.Transition(ui.ElementTransition{
				Duration:     200 * time.Millisecond,
				Ease:         kit.MotionEaseOut,
				ExitDuration: -1,
				Enter:        &ui.Motion{Y: 18, Scale: 0.99, Opacity: 0},
			})
		}
		left = kit.BackSwipe{Offset: &fs.swipe}.FollowOver(c, backdrop, panel, kit.BackSwipeShade)
		panel.Children(func() {
			a.renderAgentCardFullscreenBar(c, rc, fs, bg)
			switch {
			case fs.native != nil:
				a.renderAgentCardFullscreenNative(c, rc, fs, bg)
			case fs.html != nil:
				a.renderAgentCardFullscreenHTML(c, rc, fs)
			case fs.mcp != nil:
				a.renderAgentCardFullscreenApp(c, rc, fs)
			}
		})
	})
	if left {
		a.Host.TouchHapticLight(c)
	}
	if left || dialog.Dismissed() || !open {
		a.closeCardFullscreen()
	}
}

// renderAgentCardFullscreenBar is the viewer's top bar: below the status
// bar on a phone, beside the window controls on a Mac, where it drags the
// window.
func (a *Controller) renderAgentCardFullscreenBar(c *ui.Context, rc *chatPaneRenderCtx, fs *agentCardFullscreen, bg ui.Color) {
	p, tones, tx := rc.P, rc.Tones, rc.Tx
	vp := a.Host.Viewport()
	touch := a.Host.UseTouchUI(c)
	bar := c.TitleBar()
	padL := max(12, vp.SafeLeft+8)
	padR := max(8, vp.SafeRight+6)
	padT := vp.SafeTop
	minH := float32(48)
	if bar.Height > 0 {
		minH = max(minH, bar.Height)
	}
	if bar.Left > 0 {
		padL = bar.Left + 8
	}
	if bar.Right > 0 {
		padR = bar.Right + 6
	}
	title := strings.TrimSpace(fs.title)
	if title == "" {
		title = tx.AgentVisualizeTitle()
	}
	titleSize, subSize := kit.FontReading, kit.FontLabel
	if touch {
		titleSize, subSize = kit.FontHeading, kit.FontBody
	}
	row := ui.Row(c.Key("agent-card-fullscreen-bar")).FillWidth().MinWidth(0).
		Padding(padT+2, padR, 2, padL).MinHeight(padT+minH).Gap(10).AlignItems(ui.Center).
		Background(bg).BorderWidth(0, 0, 0.5, 0).BorderColor(tones.CardBorder)
	if a.Host.IsDesktopPlatform() {
		row.DragWindow()
	}
	row.Children(func() {
		ui.Column(c.Key("agent-card-fullscreen-titles")).Grow(1).Basis(0).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, title).FontSize(titleSize).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…")
			if sub := strings.TrimSpace(fs.subtitle); sub != "" {
				ui.Text(c, sub).FontSize(subSize).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			}
		})
		label := tx.AgentCardCloseFullScreen()
		if touch {
			kit.PhoneTopBarIconButton(c, kit.PhoneTopBarIconButtonOpts{
				Key: "agent-card-fullscreen-close", Label: label, Icon: kit.CloseIcon,
				Palette: p, DisableMotion: a.Host.AgentMotionDisabled(c),
				OnClick: func() {
					a.Host.TouchHapticLight(c)
					a.closeCardFullscreen()
				},
			})
			return
		}
		btn := ui.ButtonBase(c.Key("agent-card-fullscreen-close")).Size(28, 28).Radius(7).Center().Shrink(0).
			Label(label).Tooltip(label + " (Esc)")
		fg := tones.Secondary
		switch {
		case btn.Pressed():
			btn.Background(p.Text.Alpha(0.12))
			fg = p.Text
		case kit.TouchHover(c, btn):
			btn.Background(p.Text.Alpha(0.07))
			fg = p.Text
		}
		btn.Children(func() {
			kit.CloseIcon.StandardView(c, fg)
		})
		btn.OnClick(a.closeCardFullscreen)
	})
}

// agentFullscreenBodyPad is the room around the viewer's content: the
// screen's safe area, and a margin that grows with the window.
func (a *Controller) agentFullscreenBodyPad(c *ui.Context) (side, bottom float32) {
	vp := a.Host.Viewport()
	side = 16
	if a.Host.UseTouchUI(c) || vp.WindowW < 600 {
		side = 14
	} else if vp.WindowW >= 1000 {
		side = 28
	}
	side = max(side, max(vp.SafeLeft, vp.SafeRight)+8)
	bottom = max(20, vp.HWBottom+12)
	return side, bottom
}

func (a *Controller) renderAgentCardFullscreenNative(c *ui.Context, rc *chatPaneRenderCtx, fs *agentCardFullscreen, bg ui.Color) {
	t, p, tones, tx := rc.T, rc.P, rc.Tones, rc.Tx
	st := fs.native
	nodes, loading, failed := st.nativeSnapshot()
	side, bottom := a.agentFullscreenBodyPad(c)
	vp := a.Host.Viewport()
	scr := ui.Scroll(c.Key("agent-card-fullscreen-scroll")).FillWidth().Grow(1).MinHeight(0)
	scr.Children(func() {
		ui.Column(c.Key("agent-card-fullscreen-center")).FillWidth().MinWidth(0).AlignItems(ui.Center).
			Padding(16, side, bottom, side).Children(func() {
			body := ui.Column(c.Key("agent-card-fullscreen-body")).FillWidth().MinWidth(0).
				MaxWidth(agentFullscreenNativeMaxW).Gap(18)
			width := body.Bounds().W
			if width <= 1 {
				width = max(240, min(agentFullscreenNativeMaxW, vp.WindowW-2*side))
			}
			body.Children(func() {
				switch {
				case failed:
					a.renderAgentVisualNotice(c, agentVisualNoticeArgs{
						T: t, P: p, Tones: tones, Tx: tx, Key: "agent-card-fullscreen-failed",
						Title: fs.title, Note: tx.AgentNativeCardFailed(), Failed: true,
						OnRetry: func() {
							st.retry()
							a.Host.InvalidateAllWindows()
						},
					})
				case loading:
					a.renderAgentVisualNotice(c, agentVisualNoticeArgs{
						T: t, P: p, Tones: tones, Tx: tx, Key: "agent-card-fullscreen-loading",
						Title: fs.title, Note: tx.AgentNativeCardLoading(),
					})
				default:
					// Charts take about a third of the screen's height,
					// within what reads well.
					plotH := max(180, min(360, vp.WindowH*0.34))
					answerview.DrawCardBody(c, answerview.View{
						Host:  answerViewHost{a: a, blockID: fs.blockID, t: t, p: p, tones: tones, tx: tx},
						State: st.viewState(), T: t, P: p, Tones: tones, Tx: tx, Dispatch: st.dispatcher(),
						MdOpts: a.agentNativeCardMarkdown(c, t, rc.Pv, fs.blockID, fs.projectRoot, tx),
						Width:  width, Fullscreen: true, Touch: a.Host.UseTouchUI(c),
						PlotHeight: plotH, Surface: bg, Scale: a.agentCardTextScale(),
						KeyPfx: "agent-card-fullscreen-nb",
					}, nodes, fs.nativePath)
				}
			})
		})
	})
}

func (a *Controller) renderAgentCardFullscreenHTML(c *ui.Context, rc *chatPaneRenderCtx, fs *agentCardFullscreen) {
	t, p, tones, tx := rc.T, rc.P, rc.Tones, rc.Tx
	st := fs.html
	snap := st.snapshot()
	side, bottom := a.agentFullscreenBodyPad(c)
	switch {
	case snap.failed:
		ui.Column(c.Key("agent-card-fullscreen-html-failed")).FillWidth().Padding(16, side).Children(func() {
			a.renderAgentVisualNotice(c, agentVisualNoticeArgs{
				T: t, P: p, Tones: tones, Tx: tx, Key: "agent-card-fullscreen-html-notice",
				Title: fs.title, Note: tx.AgentVisualizeFailed(), Failed: true,
				OnRetry: func() {
					st.retry()
					a.Host.InvalidateAllWindows()
				},
			})
		})
		return
	case snap.view == nil:
		ui.Column(c.Key("agent-card-fullscreen-html-loading")).FillWidth().Padding(16, side).Children(func() {
			a.renderAgentVisualNotice(c, agentVisualNoticeArgs{
				T: t, P: p, Tones: tones, Tx: tx, Key: "agent-card-fullscreen-html-notice",
				Title: fs.title, Note: tx.AgentVisualizeLoading(),
			})
		})
		return
	}
	// The page lays itself out at the viewer's width and reports its
	// height; the viewer scrolls it like the conversation scrolls a card.
	height := snap.fullHeight
	if height <= 0 {
		height = max(snap.height, agentHTMLCardLoadingHeight)
	}
	pageH := agentVisualCardContentHeight(c, height)
	ui.Box(c.Key("agent-card-fullscreen-html")).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Scroll(c.Key("agent-card-fullscreen-html-scroll")).TrackScroll(&fs.scroll).Fill().Children(func() {
			ui.Column(c.Key("agent-card-fullscreen-html-center")).FillWidth().MinWidth(0).AlignItems(ui.Center).
				Padding(8, max(0, side-14), bottom, max(0, side-14)).Children(func() {
				ui.Box(c.Key("agent-card-fullscreen-html-page")).FillWidth().MinWidth(0).
					MaxWidth(agentFullscreenHTMLMaxW).Height(pageH).Children(func() {
					ui.WebView(c.Key("agent-card-fullscreen-html-wv"), snap.view).Fill()
				})
			})
		})
		kit.BackSwipeStrip(c, "agent-card-fullscreen-html-back", &fs.scroll)
	})
}

func (a *Controller) renderAgentCardFullscreenApp(c *ui.Context, rc *chatPaneRenderCtx, fs *agentCardFullscreen) {
	t, p, tones, tx := rc.T, rc.P, rc.Tones, rc.Tx
	view, _, failed, _, _ := fs.mcp.snapshot()
	vp := a.Host.Viewport()
	if view == nil {
		note := tx.AgentMcpAppLoading()
		if failed {
			note = tx.AgentVisualizeFailed()
		}
		ui.Column(c.Key("agent-card-fullscreen-app-notice")).FillWidth().Padding(16).Children(func() {
			a.renderAgentVisualNotice(c, agentVisualNoticeArgs{
				T: t, P: p, Tones: tones, Tx: tx, Key: "agent-card-fullscreen-app-note",
				Title: fs.title, Note: note, Failed: failed,
			})
		})
		return
	}
	// An app in full screen fills the viewer and scrolls itself.
	ui.Box(c.Key("agent-card-fullscreen-app")).FillWidth().Grow(1).MinHeight(0).
		Padding(0, vp.SafeRight, vp.HWBottom, vp.SafeLeft).Children(func() {
		ui.WebView(c.Key("agent-card-fullscreen-app-wv"), view).Fill()
		kit.BackSwipeStrip(c, "agent-card-fullscreen-app-back", nil)
	})
}

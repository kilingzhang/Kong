package chat

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/genui/answerui"
	"kong/internal/ui/chat/answerview"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
}

// openCardFullscreen shows a card in the full screen viewer, in place of
// any card it showed.
func (a *Controller) openCardFullscreen(fs *agentCardFullscreen) {
	if fs == nil {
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
	a.cardMu.Lock()
	defer a.cardMu.Unlock()
	fs := a.fullscreenCard
	if fs == nil || (fs.blockID != "" && fs.blockID != blockID) {
		return nil
	}
	return fs
}

// cardViewer shows the full screen viewer over the whole window: the card's
// title and a close button on top, the card's content using all the room below.
// Escape closes it, and on a phone a swipe to the right.
func (cp chatPane) cardViewer() {
	shown := func() *agentCardFullscreen { return cp.cardFullscreenForBlock(cp.Blk.ID) }
	live.Sync(func() {
		// The app went back inline, or its card went.
		if fs := shown(); fs != nil && fs.mcp != nil && (!fs.mcp.isFullscreen() || fs.mcp.isClosed()) {
			cp.closeCardFullscreen()
		}
	})
	live.View(func() {
		if fs := live.Which(shown); fs != nil {
			cardViewer{cp, fs}.render()
		}
	})
}

type cardViewer struct {
	chatPane
	fs *agentCardFullscreen
}

func (v cardViewer) render() {
	fs, still := v.fs, kit.MotionContextDisabled()
	back := kit.PhonePageCanvas(v.T.Dark, v.P)
	if fs.native == nil {
		back = agentVisualCardBackgroundColor(v.T.Dark)
	}
	if fs.html != nil {
		style := v.agentHTMLCardStyleFor(v.T.Dark)
		live.Sync(func() { v.syncAgentHTMLCard(fs.html, style) })
	}
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(on, _ bool) {
		if !on {
			v.closeCardFullscreen()
		}
	})
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		panel.Label(fs.title).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Background(back))
		if fs.native != nil && !still {
			// The web views of HTML cards and apps show at once: their pages are
			// native views, which take no part in motion.
			panel.Style(s.Enter(s.Opacity(0), s.Y(18), s.Scale(0.99)),
				ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: kit.MotionEaseOut}, Opacity: true, Pose: true}))
		}
		swipe := kit.BackSwipe{Back: func() {
			kit.PlayTouchHapticLight()
			open.Set(false)
		}}.Follow(panel)
		// It covers the chat from the start, while the card comes in over it.
		backdrop.Style(s.Enter(s.Opacity(1)), s.Dynamic(func() s.Attr {
			if gone := swipe.Gone(); gone > 0 {
				return s.Background(s.RGBA(0, 0, 0, kit.BackSwipeShade*(1-gone)))
			}
			return s.Background(back)
		}))
		panel.Children(func() {
			v.bar(back)
			switch {
			case fs.native != nil:
				v.native(back)
			case fs.html != nil:
				v.html()
			case fs.mcp != nil:
				v.app()
			}
		})
	})
}

// bar is the viewer's top bar: below the status bar on a phone, beside the
// window controls on a Mac, where it drags the window.
func (v cardViewer) bar(back s.Color) {
	touch := kit.UsesTouchControls()
	titleSize, subSize := kit.FontReading, kit.FontLabel
	if touch {
		titleSize, subSize = kit.FontHeading, kit.FontBody
	}
	title := strings.TrimSpace(v.fs.title)
	if title == "" {
		title = v.Tx.AgentVisualizeTitle()
	}
	row := ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(10), s.Background(back), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(v.Tones.CardBorder),
		live.Style(func() s.Attr {
			vp, title := v.Host.Viewport(), v.windowBar()
			left, right, high := max(12, vp.SafeLeft+8), max(8, vp.SafeRight+6), max(48, title.Height)
			if title.Left > 0 {
				left = title.Left + 8
			}
			if title.Right > 0 {
				right = title.Right + 6
			}
			return s.Of(s.Padding(vp.SafeTop+2, right, 2, left), s.MinHeight(vp.SafeTop+high))
		}))
	if v.Host.IsDesktopPlatform() {
		row.DragWindow()
	}
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(title).Style(s.FontSize(titleSize), s.FontWeight(kit.WeightStrong), s.TextColor(v.P.Text), s.SingleLine(true))
			if sub := strings.TrimSpace(v.fs.subtitle); sub != "" {
				ui.Text(sub).Style(s.FontSize(subSize), s.TextColor(v.Tones.Secondary), s.SingleLine(true))
			}
		})
		label := v.Tx.AgentCardCloseFullScreen()
		if touch {
			kit.PhoneTopBarIconButton(kit.PhoneTopBarIconButtonOpts{
				Key: "agent-card-fullscreen-close", Label: label, Icon: kit.CloseIcon, Palette: v.P, DisableMotion: kit.MotionContextDisabled(),
				OnClick: func() {
					kit.PlayTouchHapticLight()
					v.closeCardFullscreen()
				},
			})
			return
		}
		btn := ui.ButtonBase().Style(s.Width(28), s.Height(28), s.Radius(7), s.NoShrink(true), s.TextColor(v.Tones.Secondary),
			kit.Hovered(s.Background(v.P.Text.Alpha(0.07)), s.TextColor(v.P.Text)), s.Pressed(s.Background(v.P.Text.Alpha(0.12)), s.TextColor(v.P.Text))).
			Label(label).Tooltip(label + " (Esc)").OnClick(v.closeCardFullscreen)
		btn.Children(func() { kit.CloseIcon.StandardView(s.Color{}) })
	})
}

// windowBar is the title bar that the viewer lies over.
func (v cardViewer) windowBar() ui.TitleBar { return ui.Current().TitleBar().Get() }

// pad is the room around the viewer's content: the screen's safe area, and a
// margin that grows with the window.
func (v cardViewer) pad() (side, bottom float32) {
	vp := v.Host.Viewport()
	side = 16
	if kit.UsesTouchControls() || vp.WindowW < 600 {
		side = 14
	} else if vp.WindowW >= 1000 {
		side = 28
	}
	return max(side, max(vp.SafeLeft, vp.SafeRight)+8), max(20, vp.HWBottom+12)
}

// said is a notice in place of the card.
func (v cardViewer) said(draw func()) {
	ui.Column().Style(s.Width(s.Fill), live.Style(func() s.Attr {
		side, _ := v.pad()
		return s.Padding(16, side)
	})).Children(draw)
}

func (v cardViewer) native(back s.Color) {
	type state struct{ Loading, Failed bool }
	card := v.fs.native
	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), live.Style(func() s.Attr {
			side, bottom := v.pad()
			return s.Padding(16, side, bottom, side)
		})).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.MaxWidth(agentFullscreenNativeMaxW), s.Gap(18)).Children(func() {
				room := kit.Space()
				live.From(func() state {
					_, loading, failed := card.nativeSnapshot()
					return state{loading, failed}
				}, func(now state) {
					if now.Failed || now.Loading {
						v.nativeNotice(card, v.fs.title, now.Failed)
						return
					}
					view := v.answerView(v.fs.blockID, card.viewState())
					view.MdOpts = v.answerMarkdown(textPlace{Pv: v.Pv, Block: v.fs.blockID, Root: v.fs.projectRoot, Item: "fullscreen"})
					view.Dispatch, view.Fullscreen, view.Surface, view.KeyPfx = card.dispatcher(), true, back, "agent-card-fullscreen-nb"
					view.Width = func() float32 { return room().Width }
					// Charts take about a third of the screen's height, within what
					// reads well.
					view.PlotHeight = live.Of(func() float32 { return max(180, min(360, v.Host.Viewport().WindowH*0.34)) })
					answerview.DrawCardBody(view, func() []answerui.Node {
						nodes, _, _ := card.nativeSnapshot()
						return nodes
					}, v.fs.nativePath)
				})
			})
		})
	})
}

func (v cardViewer) html() {
	card := v.fs.html
	live.From(func() htmlCardNow {
		now := card.snapshot()
		return htmlCardNow{Failed: now.failed, View: now.view}
	}, func(now htmlCardNow) {
		switch {
		case now.Failed:
			v.said(func() { v.cardProblem(v.fs.title, v.Tx.AgentVisualizeFailed(), card.retry) })
			return
		case now.View == nil:
			v.said(func() { v.cardNotice(v.fs.title, v.Tx.AgentVisualizeLoading()) })
			return
		}
		// The page lays itself out at the viewer's width and reports its height;
		// the viewer scrolls it like the conversation scrolls a card.
		height := live.Of(func() float32 {
			now := card.snapshot()
			if now.fullHeight > 0 {
				return cardPageHeight(now.fullHeight)
			}
			return cardPageHeight(max(now.height, agentHTMLCardLoadingHeight))
		})
		scroll := &ui.ScrollState{}
		ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.ScrollView().TrackScroll(scroll).Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), live.Style(func() s.Attr {
					side, bottom := v.pad()
					return s.Padding(8, max(0, side-14), bottom, max(0, side-14))
				})).Children(func() {
					ui.WebView(now.View).Style(s.AlignSelf(s.Center), s.Width(s.Fill), s.MaxWidth(agentFullscreenHTMLMaxW), s.Height(height), s.NoShrink(true))
				})
			})
			kit.BackSwipeStrip(scroll)
		})
	})
}

func (v cardViewer) app() {
	live.From(func() htmlCardNow {
		view, _, failed, _, _ := v.fs.mcp.snapshot()
		return htmlCardNow{Failed: failed, View: view}
	}, func(now htmlCardNow) {
		switch {
		case now.View == nil && now.Failed:
			v.said(func() { v.cardProblem(v.fs.title, v.Tx.AgentVisualizeFailed(), nil) })
		case now.View == nil:
			v.said(func() { v.cardNotice(v.fs.title, v.Tx.AgentMcpAppLoading()) })
		default:
			// An app in full screen fills the viewer and scrolls itself.
			ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), live.Style(func() s.Attr {
				vp := v.Host.Viewport()
				return s.Padding(0, vp.SafeRight, vp.HWBottom, vp.SafeLeft)
			})).Children(func() {
				ui.WebView(now.View).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
				kit.BackSwipeStrip(nil)
			})
		}
	})
}

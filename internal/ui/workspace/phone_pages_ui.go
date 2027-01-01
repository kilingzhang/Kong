package workspace

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// A phone shows one page at a time: its home, a screen, and a chat's workspace
// over its chat. They come in from the right, and a finger takes them back.

// phonePage is one of the pages.
type phonePage struct {
	// step is 0 for the home, and counts the screens that led to one another.
	step int
	// panel is the block of the workspace that lies over the screen, "" for none.
	panel string
}

// phone is the frame of a phone, and of a window as narrow as one.
type phone struct {
	*pen
	// barH is the height of the window's title bar, and ground the color under a
	// screen.
	barH   func() float32
	ground s.Color
	// front is the step whose screen the layout holds, and was what each step
	// has shown.
	front int
	was   map[int]PhoneScreen
	// pulled is how far a finger has the page after a chat in. made is the panel
	// it made for that, for a chat that had none, and swept has the page stay
	// where the finger left it.
	pulled ui.Signal[float32]
	made   string
	swept  bool
}

func (d *pen) renderPhone() {
	_, ground, _, _ := d.host.MainSurfaces(d.t, d.p)
	if ground.A < 255 {
		ground = d.p.Canvas
	}
	ground.A = 255
	f := &phone{pen: d, barH: live.Of(func() float32 { return d.TitleBarHeight(d.m) }), ground: ground, was: map[int]PhoneScreen{}}
	live.Sync(func() {
		if at := f.at(); at.step > 0 {
			f.front, f.was[at.step] = at.step, f.host.PhoneScreen()
		}
	})
	rests := ui.NewSignal(true)
	f.tidy(rests)
	ui.Column().Key("phone-pages").Style(s.Position(s.Absolute), live.Style(func() s.Attr {
		top, right, bottom, left := kit.PhoneShellBleedInsets(f.host.Viewport())
		return s.Of(s.Top(-top), s.Right(-right), s.Bottom(-bottom), s.Left(-left))
	})).Children(func() {
		kit.SwipeLevels[phonePage]{
			At: f.at, From: f.before, Draw: f.draw, Back: f.back, Slides: f.slides, Swipe: f.swipe, Moved: f.moved, Rests: rests,
			Ground: ground, Goes: kit.Sharing(kit.MotionNavPushAnimForMode(kit.MotionContextMode())),
			Over: s.Of(s.BorderWidth(0, 0, 0, 0.5), s.BorderColor(d.p.Border.Alpha(0.75)), s.Shadow(s.BoxShadow{X: -12, Blur: 28, Color: s.RGBA(0, 0, 0, 0.26)})),
			// Below the header, whose buttons and drags stay with it.
			Strip: s.Of(s.Top(live.Of(f.navH)), s.Bottom(0)),
		}.Show()
	})
}

func (f *phone) at() phonePage {
	if f.NavA.PhoneOnSessionList {
		return phonePage{}
	}
	at := phonePage{step: 1}
	if _, ok := f.phoneUnder(); ok {
		at.step += len(f.PhoneShell.Way)
	}
	if blk, _ := f.phonePanel(); blk != nil {
		at.panel = blk.ID
	}
	return at
}

func (f *phone) before(page phonePage) (phonePage, bool) {
	switch {
	case page.panel != "":
		return phonePage{step: page.step}, true
	case page.step > 0:
		return phonePage{step: page.step - 1}, true
	}
	return page, false
}

func (f *phone) draw(page phonePage) {
	switch {
	case page.step == 0:
		f.renderHome()
	case page.panel != "":
		f.page(f.ground, func(body ui.Element) {
			body.Children(func() { f.renderWorkspace(page.panel) })
		})
	default:
		f.renderStep(page.step)
	}
}

// back goes back from a page that a finger has taken away.
func (f *phone) back() {
	kit.PlayTouchHapticLight()
	f.BlurFocusedInputs()
	if blk, _ := f.phonePanel(); blk != nil {
		f.PopToPrimaryPane()
		return
	}
	f.PopPhoneScreen()
}

// slides reports whether one page moves to another. One screen does to the next
// only where it led there, and while the one that goes out of sight can still be
// drawn.
func (f *phone) slides(from, to phonePage) bool {
	other, swept := f.PhoneShell.slide, f.swept
	f.PhoneShell.slide, f.swept = PhoneScreen{}, false
	switch {
	case from.step == 0 || to.step == 0:
		return true
	case from.panel != "" && to.panel != "":
		return false
	case from.panel != "":
		return f.EnsureLayout().Blocks[from.panel] != nil
	case to.panel != "":
		return !swept
	}
	return f.drawsPhoneScreen(other)
}

// tidy is what has to be put away once a page is out of sight: the side it
// showed, or a workspace with nothing in it.
func (f *phone) tidy(rests *ui.Signal[bool]) {
	type place struct {
		at   phonePage
		tab  kit.PhoneRootTab
		side string
	}
	var last place
	c := ui.Current()
	settle := func() {
		if !rests.Peek() {
			live.Quiet()
			return
		}
		if tab := f.PhoneShell.Tab; f.NavA.PhoneOnSessionList && tab != kit.PhoneTabBots && tab != kit.PhoneTabTasks {
			// What the other tabs open belongs to the sessions, also after the user
			// came back from a Bot's chat or a task.
			f.EnsureLayout().ShowSessions()
		}
		left := f.PhoneShell.leftPanel
		f.PhoneShell.leftPanel = ""
		if left == "" || f.at().panel == left {
			return
		}
		if rp := f.RightPanels[left]; rp == nil || len(rp.Surfaces) == 0 {
			f.CloseEmptyRightPanel(left)
		}
	}
	live.Sync(func() {
		if now := (place{f.at(), f.PhoneShell.Tab, f.EnsureLayout().Side()}); now != last {
			last = now
			c.Post(settle)
		}
	})
	ui.Watch(rests.Get, func(rest, _ bool) {
		if rest {
			c.Post(settle)
		}
	})
}

// onward is where a swipe to the left leads from the screen in front: to the
// workspace of a chat, by the chat's block, or to the profile of a Bot.
func (f *phone) onward() (chat string, bot bool) {
	win := f.EnsureLayout().ActiveWindow()
	switch {
	case win == nil:
	case win.IsBots():
		return "", f.host.MobileBotHasProfile()
	case win.Side() == "":
		if blk := f.ResolveWorkspaceChatBlock(win, win.FocusedBlockID); blk != nil && blk.ID == win.FocusedBlockID {
			return blk.ID, false
		}
	}
	return "", false
}

// swipe is what a finger may do on a page.
func (f *phone) swipe(page phonePage) kit.BackSwipe {
	c := ui.Current()
	free := func() bool {
		return f.touch && f.PhoneShell.ActiveModal == kit.PhoneModalNone && !f.host.OverlaysBlockingNavigation()
	}
	if page.panel != "" {
		return kit.BackSwipe{Only: func(x, y float32) bool {
			rp := f.RightPanels[page.panel]
			if _, primary := f.phonePanel(); primary == "" || rp != nil && rp.AddMenuOpen || !free() {
				return false
			}
			if !f.rightPanelTakesDrags(rp) {
				return true
			}
			head := f.topInset()
			if f.IsDesktopPlatform() {
				head = f.navH() // the bar is at the top there
			}
			return y >= head && x <= c.SafeArea().Peek().Left+kit.BackSwipeEdge
		}}
	}
	return kit.BackSwipe{
		Only: func(_, _ float32) bool { return free() && !f.CanPopCompactPane() },
		Leads: func() bool {
			chat, bot := f.onward()
			return bot || chat != ""
		},
		Next: func() {
			chat, bot := f.onward()
			if bot {
				f.host.MobilePullBotProfile(f.host.Viewport().WindowW, true)
				return
			}
			kit.PlayTouchHapticLight()
			f.made, f.swept = "", true
			f.EnsureWorkspaceRightPanelOpen(chat)
		},
	}
}

// moved keeps up with the finger that has a page x to the right, or the page
// after a chat -x in. A panel is made for a chat that had none, and goes again
// when the finger turns back.
func (f *phone) moved(page phonePage, x float32) {
	if x > 16 && f.host.Viewport().KeyboardOpen {
		f.BlurFocusedInputs()
	}
	if page.panel != "" {
		return
	}
	in, was := max(0, -x), f.pulled.Peek()
	f.pulled.Set(in)
	wl := f.EnsureLayout()
	win := wl.ActiveWindow()
	switch chat, bot := f.onward(); {
	case bot:
		if in == 0 && was == 0 {
			return
		}
		f.host.MobilePullBotProfile(in, false)
	case in > 0.5 && f.made == "" && chat != "" && f.FindOwnedRightPanelBlock(win, wl.Blocks[chat]) == nil:
		f.made = f.EnsureWorkspaceRightPanelOpen(chat)
		win.FocusedBlockID = chat
	case in <= 0.5 && f.made != "":
		if rp := f.RightPanels[f.made]; rp == nil || len(rp.Surfaces) == 0 {
			f.CloseEmptyRightPanel(f.made)
		}
		f.made = ""
	default:
		return
	}
	live.Changed()
}

// topInset is the free room over a header, navH where the header ends, and foot
// the free room under a page.
func (f *phone) topInset() float32 {
	return kit.PhoneTopSafeInset(f.host.Viewport(), f.IsDesktopPlatform())
}

func (f *phone) navH() float32 { return f.topInset() + f.rowH() }

func (f *phone) rowH() float32 {
	h := max(f.barH(), kit.PhoneTopBarRowHeight)
	if vp := f.host.Viewport(); vp.IsShort() && vp.KeyboardOpen {
		return min(h, 36)
	}
	return h
}

func (f *phone) foot() float32 {
	vp := f.host.Viewport()
	if vp.KeyboardOpen {
		return 0
	}
	return max(0, vp.HWBottom)
}

// ends are what the window's edges and its own buttons take of a header.
func (f *phone) ends() (left, right float32) {
	vp, bar := f.host.Viewport(), f.TitleBar()
	return max(8, max(vp.SafeLeft, bar.Left)+6), max(10, max(vp.SafeRight, bar.Right)+8)
}

// page draws what fills a page, on ground. It steps back while a sheet lies over
// it.
func (f *phone) page(ground s.Color, draw func(body ui.Element)) {
	ui.Column().Style(filled, s.Grow(1), s.When(func() bool { return kit.SheetsUp() > 0.005 }, s.Background(s.Hex("#000000")))).Children(func() {
		draw(kit.StepsBack(ui.Column().Style(filled, s.Grow(1), s.Background(ground))))
	})
}

// between keeps a page free of the window's edges, except at the top.
func (f *phone) between() s.Attr {
	return live.Style(func() s.Attr {
		vp := f.host.Viewport()
		return s.Padding(0, vp.SafeRight, f.foot(), vp.SafeLeft)
	})
}

// renderStep draws a screen. The layout holds one of them; another shows what its
// side still has.
func (f *phone) renderStep(step int) {
	type shown struct {
		front  bool
		screen PhoneScreen
	}
	live.From(func() shown {
		if f.front == step {
			return shown{front: true}
		}
		if at := f.was[step]; f.drawsPhoneScreen(at) {
			return shown{screen: at}
		}
		return shown{}
	}, func(at shown) {
		switch {
		case at.front:
			f.renderFront()
		case at.screen != PhoneScreen{}:
			f.renderBehind(at.screen)
		}
	})
}

// renderFront draws the screen that the layout holds, and the workspace of its
// chat while a finger takes that in.
func (f *phone) renderFront() {
	f.page(f.ground, func(page ui.Element) {
		// A swipe from a chat opened over a task starts on the header too, which
		// stays as the chat below it leaves.
		pane := kit.BackSwipe{Only: func(_, _ float32) bool { return f.CanPopCompactPane() && !f.host.OverlaysBlockingNavigation() }, Back: f.sweepPane}.Follow(page)
		page.Style(s.Dynamic(func() s.Attr { return s.X(-pane.X()) }))
		ui.Watch(pane.X, func(x, _ float32) { f.NavB.paneAside.Set(x) })
		page.Children(func() {
			// The chat goes slower than the finger, as it does when the button opens
			// its workspace.
			ui.Column().Key("phone-thread-body").Style(filled, s.Grow(1), f.between(), s.Dynamic(func() s.Attr {
				if x := f.pulled.Get(); x > 0.5 {
					return s.X(-x * kit.PageBelowShift)
				}
				return s.Attr{}
			})).Children(func() {
				f.renderNavBar()
				f.renderContent(f.barH, live.Just(float32(0)))
			})
			ui.Show(func() bool { return f.pulled.Get() > 0.5 }, f.renderPulled)
		})
	})
}

func (f *phone) renderPulled() {
	width := live.Of(func() float32 { return max(1, f.host.Viewport().WindowW) })
	shown := func() float32 { return min(1, f.pulled.Get()/width()) }
	ui.Box().Key("phone-ws-page-scrim").Style(everywhere, s.ZIndex(3), s.Dynamic(func() s.Attr { return s.Background(s.RGBA(0, 0, 0, kit.BackSwipeShade*shown())) })).IgnoreInput(true)
	live.From(func() string {
		chat, _ := f.onward()
		wl := f.EnsureLayout()
		if panel := f.FindOwnedRightPanelBlock(wl.ActiveWindow(), wl.Blocks[chat]); chat != "" && panel != nil {
			return panel.ID
		}
		return ""
	}, func(id string) {
		if id == "" {
			return
		}
		ui.Column().Key("phone-ws-page-host").Style(everywhere, s.ZIndex(4), s.Background(f.ground), s.Overflow(s.Clip), s.BorderWidth(0, 0, 0, 0.5), s.BorderColor(f.p.Border.Alpha(0.75)),
			s.Shadow(s.BoxShadow{X: -12, Blur: 28, Color: s.RGBA(0, 0, 0, 0.26)}), s.Dynamic(func() s.Attr { return s.X(width() - f.pulled.Get()) })).
			IgnoreInput(true).Children(func() { f.renderWorkspace(id) })
	})
}

// renderBehind draws a screen that the layout does not hold: its bar and what its
// side shows.
func (f *phone) renderBehind(screen PhoneScreen) {
	f.page(f.ground, func(page ui.Element) {
		page.Style(f.between()).Children(func() {
			f.navRow(false, func() {
				f.renderNavHairline()
				f.renderNavBack()
				f.renderSideTitle(screen.Side)
			})
			ui.Column().Key("pane").Style(s.Grow(1), s.Basis(0), s.MinHeight(0)).Children(func() {
				none := live.Just(float32(0))
				args := PageArgs{
					Theme: f.t, Palette: f.p, Metrics: f.m, HeaderH: none, Left: none, Right: none, Lead: func() {}, Tail: func() {}, Back: live.Just(f.ground),
					W: live.Of(func() float32 {
						vp := f.host.Viewport()
						return vp.WindowW - vp.SafeLeft - vp.SafeRight
					}),
					H: live.Of(func() float32 {
						vp := f.host.Viewport()
						return vp.UsableH + max(0, vp.SafeTop) - f.navH()
					}),
				}
				switch screen.Side {
				case kit.WindowKindTasks:
					f.host.RenderTasksPane(args)
				case kit.WindowKindWorkflows:
					f.host.RenderWorkflowsPane(args)
				}
			})
		})
	})
}

// renderWorkspace draws a chat's workspace over the whole page.
func (f *phone) renderWorkspace(id string) {
	blk := ui.Untrack(func() *kit.UIBlock { return f.EnsureLayout().Blocks[id] })
	if blk == nil {
		return
	}
	vp := f.host.Viewport
	f.renderPanel(panel{
		blk: blk, barH: live.Of(f.rowH), ends: f.ends,
		width: live.Of(func() float32 { return max(280, vp().WindowW-vp().SafeLeft-vp().SafeRight) }),
		lead: func() panelLead {
			if f.primaryBeside(id) != "" {
				return leadBack
			}
			return leadNothing
		},
		page: &panelPage{
			top: live.Of(f.topInset), bottom: live.Of(f.foot),
			left:  live.Of(func() float32 { return vp().SafeLeft }),
			right: live.Of(func() float32 { return vp().SafeRight }),
		},
	})
}

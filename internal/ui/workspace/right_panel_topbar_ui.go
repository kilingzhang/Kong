package workspace

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

type rpTabMatchKey struct{ blockID string }

type rightPanelTabDrag struct{ rpID, surfID string }

// bindKeys has the panel the user is in answer the keyboard: in the list of what
// it can open single letters, the arrows and Return, and with several tabs those
// that go from one to the next.
func (g *panel) bindKeys() {
	type keys struct {
		list      *int // what the arrows move
		tabs, web bool
	}
	live.From(func() keys {
		typing, blocked := g.host.OverlaysBlockingShortcuts()
		if owner := g.owner(); owner != nil {
			composer, _, details, panel, _ := g.host.ChatPaneUIState(owner.ID)
			typing, blocked = typing || composer || details, blocked || panel
		}
		if side := g.ActiveRightPanelSideChatBlock(g.blk); side != nil {
			_, _, _, panel, _ := g.host.ChatPaneUIState(side.ID)
			blocked = blocked || panel
		}
		var on keys
		win := g.win()
		here := win != nil && win.FocusedBlockID == g.blk.ID
		switch {
		case g.rp.AddMenuOpen && !typing:
			on.list = &g.rp.AddMenuHighlightIdx
		case g.rp.ActiveSurfaceID == "" && here && !typing:
			on.list = &g.rp.HighlightIdx
		case here && !blocked:
			on.tabs = len(g.rp.Surfaces) >= 2
		}
		// Command+L is no letter of the list: it goes on working while a field
		// elsewhere has the keyboard, as in a browser.
		on.web = !g.rp.AddMenuOpen && here && !blocked && g.ActiveRightPanelBrowserPage(g.blk) != nil
		return on
	}, func(on keys) {
		if on.list != nil {
			g.bindListKeys(on.list)
		}
		if on.tabs {
			ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft, func() { g.CycleRightPanelSurface(g.blk.ID, -1) })
			ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight, func() { g.CycleRightPanelSurface(g.blk.ID, 1) })
			for i := range 9 {
				ui.Shortcut(ui.Cmd, ui.Key1+ui.Key(i), func() { g.SelectRightPanelSurfaceAt(g.blk.ID, i) })
			}
		}
		if on.web {
			page := func() any { return g.ActiveRightPanelBrowserPage(g.blk) }
			ui.Shortcut(ui.Cmd, ui.KeyL, func() { g.host.BrowserFocusAddress(page()) })
			ui.Shortcut(ui.Cmd, ui.KeyR, func() { g.host.BrowserReloadPage(page()) })
			live.Show(func() bool { return g.host.BrowserFindOpen(page()) }, func() {
				ui.Shortcut(0, ui.KeyEscape, func() { g.host.BrowserHandleFindShortcut(page(), "close") })
			})
		}
	})
}

func (g *panel) bindListKeys(at *int) {
	step := func(by int) func() {
		return func() {
			if n := len(g.available()); n > 0 {
				*at = (max(*at, min(0, by)) + by + n) % n
			}
		}
	}
	ui.Shortcut(0, ui.KeyDown, step(1))
	ui.Shortcut(0, ui.KeyUp, step(-1))
	ui.Shortcut(0, ui.KeyEnter, func() {
		if open := g.available(); *at >= 0 && *at < len(open) {
			g.pick(open[*at].run)
		}
	})
	live.Each(g.available, func(o rpLauncherOption) string { return o.kind }, func(_ string, now func() rpLauncherOption) {
		if key := live.Read(func() string { return now().shortcut }); len(key) == 1 && key[0] >= 'A' && key[0] <= 'Z' {
			ui.Shortcut(0, ui.KeyA+ui.Key(key[0]-'A'), func() { g.pick(now().run) })
		}
	})
}

// pick puts the menu of the "+" away and opens what was picked.
func (g *panel) pick(open func()) {
	g.rp.AddMenuOpen, g.rp.AddMenuHighlightIdx = false, -1
	open()
}

// renderBar draws the bar with the tabs.
func (g *panel) renderBar() {
	id := g.blk.ID
	top := live.Of(func() float32 {
		if g.page != nil && !g.low() {
			return g.page.top()
		}
		return 0
	})
	bar := ui.Row().Key("rp-topbar-"+id).Style(s.NoShrink(true), s.Gap(4), live.Style(func() s.Attr {
		left, right := g.ends()
		return s.Of(s.Height(g.barH()+top()), s.Padding(top(), right, 0, left))
	}))
	if g.IsDesktopPlatform() {
		bar.DragWindow()
	}
	bar.Children(func() {
		if g.surf.HeaderHairline.A > 0 {
			live.Show(func() bool { return len(g.rp.Surfaces) > 0 || g.lead() == leadBack }, func() {
				side := s.Bottom(0)
				if g.low() {
					side = s.Top(0)
				}
				ui.Box().Key("rp-topbar-hairline-"+id).Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Height(0.5), side, s.Background(g.surf.HeaderHairline)).IgnoreInput(true)
			})
		}
		live.From(g.lead, func(lead panelLead) {
			switch lead {
			case leadSidebar:
				g.renderSidebarToggle(false)
			case leadBack:
				g.renderPaneBack(id)
			}
		})
		live.Show(func() bool { return g.page != nil && len(g.rp.Surfaces) == 0 }, func() {
			ui.Text(g.tx.MobileWorkspacePill()).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(g.p.Text), s.Padding(0, 4), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		}, func() {
			ui.Row().Key("rp-tabbar-left-"+id).Style(s.Height(s.Fill), s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(4)).Children(func() {
				if kit.IsStandaloneWorkbenchBlock(g.blk) && !g.touch {
					g.renderWorkbenchBadge()
				}
				g.renderTabs()
				g.renderAdd()
			})
		})
		g.renderButtons()
	})
}

// renderTabs draws the tabs. One or two share the room and shorten their titles
// rather than have one of them end out of sight. More of them scroll sideways, so
// that every one can be reached.
func (g *panel) renderTabs() {
	id, rp := g.blk.ID, g.rp
	live.From(func() int { return min(len(rp.Surfaces), 3) }, func(count int) {
		if count == 0 {
			return
		}
		tabs := func() {
			live.Each(func() []*RightPanelSurface { return rp.Surfaces }, func(it *RightPanelSurface) string { return it.ID }, func(_ string, now func() *RightPanelSurface) {
				t := &panelTab{panel: g, it: now(), shares: count < 3, bare: count == 2, moves: count > 1 && !g.touch}
				t.render()
			})
		}
		wrap := ui.Box().Key("rp-tabs-wrap-"+id).Style(s.Height(s.Fill), s.Shrink(1), s.MinWidth(0))
		if count < 3 {
			wrap.Children(func() { ui.Row().Key("rp-tabs-fit-"+id).Style(filled, s.Padding(0, 6), s.Gap(4)).Children(tabs) })
			return
		}
		_, ground, _, _ := g.host.MainSurfaces(g.t, g.p)
		if ground.A < 255 {
			ground = g.p.Canvas
		}
		ground.A = 255
		wrap.Children(func() {
			strip := ui.ScrollView().Key("rp-tabs-scroll-"+id).Style(filled, s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Padding(0, 6), s.Gap(4), s.Align(s.Center)).
				TrackScroll(&rp.TabScroll).ScrollbarAxes(true, false).ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 4, ThumbWidth: 2, MinLength: 20})
			strip.Children(tabs)
			strip.OnScroll(g.scrollTabs)
			// The tab in front stays in sight as the panel gets narrower, and
			// as its page gets a longer title.
			room, front := strip.Size(), rp.TabScroll.MaxX
			ui.Watch(func() [2]float32 { return [2]float32{room.Get().Width, front()} }, func(_, _ [2]float32) {
				rp.RevealSurfaceID = rp.ActiveSurfaceID
				live.Changed()
			})
			fade := func(key string, side s.Attr, look ui.LinearGradient, on func() bool) {
				ui.Show(on, func() {
					ui.Box().Key(key).Style(s.Position(s.Absolute), side, s.Top(0), s.Bottom(0), s.Width(14), ui.GradientFill(look)).IgnoreInput(true)
				})
			}
			fade("rp-tabs-fade-l-"+id, s.Left(0), ui.LinearGradient{Angle: 90, From: ground, To: ground.Alpha(0)}, func() bool { return rp.TabScroll.X() > 2 })
			fade("rp-tabs-fade-r-"+id, s.Right(0), ui.LinearGradient{Angle: 90, From: ground.Alpha(0), To: ground}, func() bool { return rp.TabScroll.MaxX()-rp.TabScroll.X() > 2 })
		})
	})
}

// scrollTabs has a mouse's wheel, which turns up and down, move the tabs.
func (g *panel) scrollTabs(ev ui.ScrollEvent) bool {
	tabs := &g.rp.TabScroll
	if ev.Mods&ui.Shift != 0 || tabs.MaxX() <= 0.5 || kit.AbsF(ev.DY) <= kit.AbsF(ev.DX) {
		return false
	}
	next := max(0, min(tabs.MaxX(), tabs.X()+ev.DY))
	if next == tabs.X() {
		return false
	}
	tabs.ScrollTo(next, 0)
	return true
}

// panelTab is a tab of the bar.
type panelTab struct {
	*panel
	it *RightPanelSurface
	// shares has its title give way to the other tab, bare leaves its icon out,
	// and moves lets the mouse drag it to another place.
	shares, bare, moves bool
	label               func() string
}

func (t *panelTab) front() bool { return t.rp.ActiveSurfaceID == t.it.ID }

// tight reports whether there is little room and a finger needs a lot of it.
func (t *panelTab) tight() bool {
	return t.touch && (t.width() > 0 && t.width() < 450 || t.host.Viewport().IsCompact())
}

func (t *panelTab) close() { t.CloseRightPanelSurface(t.blk.ID, t.rp, t.it.ID) }

func (t *panelTab) render() {
	p, rp, it := t.p, t.rp, t.it
	high, inside := float32(26), float32(24)
	if t.touch {
		high, inside = 38, 36
	}
	front := live.Of(t.front)
	title, written := live.Two(func() (string, bool) { return t.tabTitle(it) })
	t.label = live.Of(func() string {
		if written() {
			return cleanAgentLabel(title())
		}
		return title()
	})
	closes := live.Of(func() bool { return t.front() || !t.bare && !t.tight() })
	row := ui.Row().Key("rp-tab-"+it.ID).Style(s.Height(high), s.Radius(8), s.Gap(5), s.PaddingLeft(10), s.PaddingRight(func() float32 {
		if closes() {
			return 6
		}
		return 10
	}), s.When(live.Of(func() bool { return !t.front() }), s.Hover(s.Background(p.Hover))))
	room := s.NoShrink(true)
	if t.shares {
		room = s.Of(s.Shrink(1), s.MinWidth(0))
	}
	row.Style(room)
	if t.bare {
		// The tab in front keeps its name the longest: its button to close takes
		// room that the other one does not need.
		row.Style(s.Shrink(func() float32 {
			if front() {
				return .2
			}
			return 1
		}))
	}
	kit.ApplyHoverColorTransition(row)
	live.Sync(func() {
		if rp.RevealSurfaceID == it.ID {
			rp.RevealSurfaceID = ""
			row.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true})
		}
	})
	// The mouse's middle button closes it.
	middle := func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerRelease && ev.Button == 2 {
			t.close()
		}
	}
	if !t.touch {
		row.OnPointer(middle)
	}
	tone := live.Of(func() s.Color {
		if t.front() {
			return p.Text
		}
		return t.tones.Secondary
	})
	kit.HoldSelection(row, func() {
		live.Show(front, func() {
			glide := ui.Box().Key("rp-tab-glide-"+it.ID).Style(everywhere, s.Radius(8), s.Background(t.surf.RowSelected)).IgnoreInput(true)
			kit.ApplySharedSelectionMatch(glide, rpTabMatchKey{blockID: t.blk.ID})
		})
		sel := ui.ButtonBase().Key("rp-tab-sel-"+it.ID).Style(s.Height(inside), s.Gap(5), room).Label(t.label).Tooltip(t.label).AccessSelected(front)
		if !t.touch {
			sel.OnPointer(middle)
		}
		down := kit.Down(sel)
		row.Style(kit.Holds(func() bool { return down() && !t.front() }, s.Background(p.Pressed)))
		kit.ApplyTouchPressScaleTarget(sel, row, 0.96, t.still)
		if t.moves {
			t.bindMove(row, sel)
		}
		sel.Children(func() {
			if !t.bare {
				t.renderIcon(tone)
			}
			live.From(func() [2]bool { return [2]bool{written(), t.front()} }, func(is [2]bool) {
				weight := s.Weight(kit.WeightMedium)
				if is[1] {
					weight = kit.WeightStrong
				}
				widest := s.MaxWidth(live.Of(func() float32 {
					switch {
					case !t.tight():
						return 140
					case t.front():
						return 156
					}
					return 104
				}))
				if is[0] {
					t.renderAgentTitle(AgentMarkdownOpts{Source: title, FontSize: kit.FontBody, FontWeight: weight, Tone: tone}).Style(widest)
					return
				}
				ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(weight), s.TextColor(tone), s.SingleLine(true), s.Shrink(1), s.MinWidth(0), widest)
			})
			t.renderState()
		})
		sel.OnClick(func() {
			kit.PlayTouchHapticSelection()
			t.ActivateRightPanelSurface(t.blk.ID, rp, it.ID)
		})
		live.Show(closes, func() { t.renderClose(row) })
	})
	t.attachContextMenu(p, row, "rp-tab-actions-"+t.blk.ID+"-"+it.ID, t.label, t.menu)
}

func (t *panelTab) renderIcon(tone func() s.Color) {
	type what struct{ engine, file string }
	live.From(func() what { return what{t.chatTabEngine(t.it), t.it.FilePath} }, func(w what) {
		if w.engine == "" {
			RightPanelSurfaceIcon(t.it.Kind, w.file).StandardView(tone).Style(s.NoShrink(true))
			return
		}
		kit.EngineBrandIcon(w.engine).DrawView(14, live.Of(func() s.Color { return kit.EngineBrandColor(w.engine, t.t.Dark, tone(), t.front(), false) }), 0, false).Style(s.NoShrink(true))
	})
}

func (t *panelTab) renderClose(row ui.Element) {
	size := float32(16)
	if t.touch {
		size = 30
	}
	over := kit.Over(row)
	btn := ui.ButtonBase().Key("rp-tab-close-"+t.it.ID).Style(s.Width(size), s.Height(size), s.Radius(6), s.NoShrink(true), kit.Hovered(s.Background(t.p.Hover)), s.Pressed(s.Background(t.p.Pressed))).
		Label(live.Of(func() string { return t.tx.RpTabClose() + " " + t.label() })).Tooltip(t.tx.RpTabClose())
	kit.ApplyTouchPressScale(btn, 0.90, t.still)
	btn.Children(func() {
		kit.CloseIcon.StandardView(live.Of(func() s.Color {
			if t.touch || t.front() || over() {
				return t.tones.Tertiary
			}
			return t.tones.Tertiary.Alpha(0.35)
		}))
	}).OnClick(func() {
		kit.PlayTouchHapticLight()
		t.close()
	})
}

// bindMove lets the mouse drag a tab to the place of another.
func (t *panelTab) bindMove(row, sel ui.Element) {
	// side is where one that is over this tab would go: -1 before it, 1 after.
	side, away := ui.NewSignal(0), ui.NewSignal(false)
	at := func(id string) int {
		return slices.IndexFunc(t.rp.Surfaces, func(it *RightPanelSurface) bool { return it.ID == id })
	}
	place := func(d rightPanelTabDrag) int {
		switch from := at(d.surfID); {
		case d.rpID != t.blk.ID || d.surfID == t.it.ID || from < 0:
			return 0
		case from > at(t.it.ID):
			return -1
		}
		return 1
	}
	sel.Drag(rightPanelTabDrag{rpID: t.blk.ID, surfID: t.it.ID}).OnDragging(away.Set)
	row.Style(s.When(away.Get, s.Opacity(0.42))).
		OnDragOver(func(d rightPanelTabDrag, over bool) {
			to := 0
			if over {
				to = place(d)
			}
			side.Set(to)
		}).
		OnDrop(func(d rightPanelTabDrag, _ ui.Point) {
			side.Set(0)
			if to := place(d); to != 0 {
				t.MoveRightPanelSurface(t.blk.ID, t.rp, d.surfID, t.it.ID, to < 0)
			}
		})
	ui.Show(func() bool { return side.Get() != 0 }, func() {
		ui.Box().Key("rp-tab-drop").Style(s.Position(s.Absolute), s.Top(4), s.Bottom(4), s.Width(2), s.Radius(1), s.Background(t.p.Accent), s.Dynamic(func() s.Attr {
			if side.Get() < 0 {
				return s.Left(0)
			}
			return s.Right(0)
		})).IgnoreInput(true)
	})
}

// renderState marks the tab of a chat that works or waits for the user.
func (t *panelTab) renderState() {
	if t.it.Kind != RPKindSideChat && t.it.Kind != RPKindChat {
		return
	}
	live.From(func() string {
		if sub := t.EnsureLayout().Blocks[t.it.SubBlockID]; sub != nil && sub.SessionID != "" {
			return t.host.SideChatAttentionKind(sub.SessionID)
		}
		return ""
	}, func(state string) {
		col := t.p.Info
		switch state {
		case "approval":
			col = t.p.Warning
		case "input", "running":
		default:
			return
		}
		kit.RenderPixelStateDot(6, col, col.Mix(s.RGB(255, 255, 255), 0.30), state == "running", t.still).Style(s.NoShrink(true))
	})
}

// tabTitle is the title of a tab, and whether an agent or the user wrote it, with
// its Markdown.
func (g *panel) tabTitle(it *RightPanelSurface) (title string, written bool) {
	tx, title := g.tx, it.Title
	switch it.Kind {
	case RPKindSideChat, RPKindChat:
		sub := g.EnsureLayout().Blocks[it.SubBlockID]
		switch {
		case sub == nil:
		case sub.SessionID != "":
			if sess, ok := g.host.FindSession(sub.SessionID); ok && strings.TrimSpace(sess.Title) != "" {
				return citation.PromptDisplayText(sess.Title), true
			}
		case it.Follows:
			return tx.FlowTalk(), false
		case it.Kind == RPKindChat:
			return tx.SidebarNewChat(), false
		}
	case RPKindTask:
		if name := g.host.TaskName(it.IssueID); name != "" {
			return name, false
		}
	case RPKindLinkTasks:
		return tx.IssueLinkAutomatically(), false
	case RPKindWire:
		return tx.RpSurfaceWireInspector(), false
	case RPKindRemoteDesktop:
		if name, ok := g.host.RDEmbeddedTitle(g.blk.ID, it.ID); ok {
			return name, false
		} else if strings.TrimSpace(title) == "" {
			return tx.RpSurfaceRemoteDesktop(), false
		}
	case RPKindTerminal:
		return g.terminalTitle(it), false
	case RPKindBrowser:
		if it.Page != nil {
			if name := g.host.BrowserPageTitle(it.Page); name != "" {
				return name, false
			}
		}
	}
	return title, false
}

// menu are the lines of a tab's context menu.
func (t *panelTab) menu() []kit.ActionSheetItem {
	tx, id, rp, it, c := t.tx, t.blk.ID, t.rp, t.it, ui.Current()
	separator := kit.ActionSheetItem{Separator: true}
	copied := func(text string) func() {
		return func() {
			c.WriteClipboard(text)
			t.host.QueueToast("success", tx.ServerCopied(), "")
		}
	}
	var items []kit.ActionSheetItem
	switch {
	case it.Kind == RPKindRemoteDesktop && t.IsDesktopPlatform() && t.host.RDIsEmbeddedAt(id, it.ID):
		items = append(items, kit.ActionSheetItem{Label: tx.RemoteDesktopPopOutWindow(), Run: t.host.RDPopOutToWindow}, separator)
	case it.Kind == RPKindFile && it.FilePath != "":
		items = append(items, kit.ActionSheetItem{Label: tx.RpTabCopyPath(), Icon: &kit.CopyIcon, Run: copied(it.FilePath)}, separator)
	case it.Kind == RPKindBrowser && it.Page != nil:
		page := it.Page
		if url := strings.TrimSpace(t.host.BrowserPageURL(page)); url != "" {
			items = append(items,
				kit.ActionSheetItem{Label: tx.RpBrowserCopyURL(), Icon: &kit.CopyIcon, Run: copied(url)},
				kit.ActionSheetItem{Label: tx.RpBrowserReload(), Icon: &kit.RefreshIcon, Run: func() { t.host.BrowserReloadPage(page) }},
				kit.ActionSheetItem{Label: tx.RpBrowserFindInPage(), Icon: &kit.SearchIcon, Run: func() {
					t.ActivateRightPanelSurface(id, rp, it.ID)
					t.host.BrowserHandleFindShortcut(page, "open")
				}})
			if opener, ok := page.(interface{ OpensElsewhere() bool }); !ok || opener.OpensElsewhere() {
				items = append(items, kit.ActionSheetItem{Label: tx.RpBrowserOpenExternal(), Icon: &kit.ExternalOpenIcon, Run: func() { c.OpenURL(url) }})
			}
		}
		items = append(items, separator)
	}
	items = append(items, kit.ActionSheetItem{Label: tx.RpTabClose(), Icon: &kit.CloseIcon, Run: t.close})
	if len(rp.Surfaces) > 1 {
		items = append(items, kit.ActionSheetItem{Label: tx.RpTabCloseOthers(), Run: func() { t.closeOtherRightPanelSurfaces(id, rp, it.ID) }})
	}
	if rp.Surfaces[len(rp.Surfaces)-1] != it {
		items = append(items, kit.ActionSheetItem{Label: tx.RpTabCloseToRight(), Run: func() { t.closeRightOfRightPanelSurface(id, rp, it.ID) }})
	}
	if t.HasClosedRightPanelTabs(t.win(), t.blk) {
		items = append(items, separator, kit.ActionSheetItem{Label: tx.RpTabReopenClosed(), Run: func() { t.ReopenLastClosedRightPanelTab(id) }})
	}
	if len(rp.Surfaces) > 1 {
		items = append(items, separator, kit.ActionSheetItem{Label: tx.RpTabCloseAll(), Destructive: true, Run: func() { t.CloseAllRightPanelSurfaces(id, rp) }})
	}
	return items
}

// renderButtons draws the buttons at the right end of the bar.
func (g *panel) renderButtons() {
	id, tx := g.blk.ID, g.tx
	bench := kit.IsStandaloneWorkbenchBlock(g.blk)
	// tight has them closer together where fingers leave little room.
	tight := live.Of(func() bool {
		return g.touch && (g.host.Viewport().SlideOverInspector || g.width() > 0 && g.width() < 460)
	})
	size := func() float32 {
		if tight() {
			return 38
		}
		return kit.WorkspaceControlSize(24)
	}
	button := func(key string, icon kit.IconRef, label string, on func() bool, run func()) {
		btn := ui.ButtonBase().Key(key).Style(s.Width(size), s.Height(size), s.Radius(8), s.NoShrink(true), s.TextColor(g.tone),
			kit.Hovered(s.Background(g.p.Hover), s.TextColor(g.p.Text)), s.Pressed(s.Background(g.p.Pressed), s.TextColor(g.p.Text)),
			kit.Holds(on, s.Background(g.p.AccentContainer), s.TextColor(g.p.Accent))).Label(label).Tooltip(label)
		kit.ApplyTouchPressScale(btn, 0.92, g.still)
		btn.Children(func() { icon.ActionView(s.Color{}) }).OnClick(func() {
			kit.PlayTouchHapticSelection()
			run()
		})
	}
	ui.Row().Key("rp-topbar-right-"+id).Style(s.NoShrink(true), s.Gap(func() float32 {
		if tight() {
			return 2
		}
		return 4
	})).Children(func() {
		if g.page == nil {
			live.Show(func() bool { return !g.NavA.PhoneWorkspace }, func() {
				zoomed := func() bool { win := g.win(); return win != nil && win.ZoomedBlockID == id }
				live.From(zoomed, func(on bool) {
					icon, tip := kit.RpMaximizeIcon, tx.RpMaximizeTooltip()
					if on {
						icon, tip = kit.RpMinimizeIcon, tx.RpRestoreTooltip()
					}
					button("rp-max-"+id, icon, tip, live.Just(on), func() { g.EnsureLayout().ToggleZoom(id) })
				})
				live.Show(func() bool { return g.win().HasSessions() }, func() {
					button("rp-term-"+id, kit.WSTerminalDrawerIcon, tx.WorkspaceToggleTerminalTooltip(), func() bool {
						if bench {
							return slices.ContainsFunc(g.rp.Surfaces, func(it *RightPanelSurface) bool { return it.Kind == RPKindTerminal })
						}
						return g.FindOwnedTerminalBlock(g.win(), g.owner()) != nil
					}, func() {
						if bench {
							g.OpenRightPanelSurface(id, RPKindTerminal, "")
							return
						}
						g.ToggleWorkspaceTerminalSplit(g.anchor())
					})
				})
			})
		}
		if bench {
			g.renderWorkbenchChatToggle(size)
		}
		switch {
		case g.page != nil:
		case bench:
			button("rp-wb-close-"+id, kit.CloseIcon, tx.WorkbenchClose(), live.Just(false), func() { g.CloseWorkbench(g.blk.WorkbenchKey) })
		default:
			button("rp-close-panel-"+id, kit.WSChangesPanelIcon, tx.WorkspaceToggleChangesTooltip(), live.Just(true), func() { g.ToggleWorkspaceRightPanel(id) })
		}
	})
}

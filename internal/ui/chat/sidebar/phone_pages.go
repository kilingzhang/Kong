package sidebar

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// showPhonePage turns to a page, which slides in from its side.
func (s *Controller) showPhonePage(c *ui.Context, page kit.PhoneSessionPage) {
	s.shelves.phonePager.Show(c, int(page))
}

// renderPhoneBody draws the Sessions tab of the phone below its top bar: the
// tabs, which stay while the list scrolls, and their pages.
func (s *Controller) renderPhoneBody(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) {
	s.search.PhonePage = kit.PhoneSessionPage(s.shelves.phonePager.Turn(int(s.search.PhonePage), &s.shelves.SidebarListScroll))
	vp := s.h.Viewport()
	padL, padR := 14+vp.SafeLeft, 14+vp.SafeRight
	drag := sidebarDragFrame{isDraggingAny: s.shelves.Drag.SessionID != ""}
	pageBg := kit.PhonePageCanvas(t.Dark, p)
	hwBottom, kbOpen := kit.PhoneBottomInsets(c, vp)
	wrap := ui.Box(c.Key("sidebar-projects-wrap")).Grow(1).MinHeight(0).MinWidth(0)
	s.attachSidebarListDetachTarget(c, wrap, &drag)
	wrap.Children(func() {
		scroll := &s.shelves.SidebarListScroll
		list := agentSidebarScroll(c, "sidebar-projects-scroll", scroll)
		previews := sidebarPreviewRequests{}
		previews.ensureFrame(s, c, t, p)
		if s.h.UseTouchUI(c) {
			previews.initSwipeGate(false)
			// A refresh indicator pinned to the viewport would draw over
			// rows the list scrolls under it. Release the hold once the
			// list leaves the top; the fetch continues in the background.
			if s.shelves.SidebarRefresh.Refreshing && scroll.Y > 1 {
				s.shelves.SidebarRefresh.Refreshing = false
			}
			if list.PullToRefresh(&s.shelves.SidebarRefresh) {
				s.h.TriggerSidebarPullRefresh()
			}
		}
		viewH := list.LayoutBounds().H
		if viewH <= 0 {
			_, winH := c.Size()
			viewH = max(1, winH-kit.PhoneTopSafeInset(vp, s.h.IsDesktopPlatform())-kit.PhoneTopBarRowHeight)
		}
		padBottom := kit.PhoneDockScrollPadBottom(vp, hwBottom, kbOpen)
		list.Children(func() {
			ui.Column(c.Key("sidebar-scroll-inner")).MinHeight(viewH).MinWidth(0).Padding(kit.PhonePageTabsY, 0, padBottom, 0).
				Gap(kit.PhonePageGap).Shrink(0).Children(func() {
				s.renderPhonePageTabs(c, t, p, tx, padL, padR)
				s.renderPhonePages(c, sidebarSectionArgs{
					t: t, p: p, sideTones: kit.AgentSidebarTextTones(t, p), tx: tx, previews: &previews,
					scrollY: scroll.Y, viewH: viewH, sectionY: kit.PhonePagesY, drag: &drag,
				}, padL, padR, viewH-kit.PhonePagesY-padBottom)
			})
		})
		if !kbOpen {
			dockFadeH := kit.PhoneDockBottomOffset(vp, hwBottom) + kit.PhoneDockHeightFor(vp)*0.65
			kit.RenderMobileBottomScrollEdge(c, "sidebar-bottom-edge", pageBg, dockFadeH, s.h.IsDesktopPlatform(), s.h.Material() == 0)
		}
		previews.flushTimer(c)
		if !drag.isDraggingAny && drag.activeSessionID == "" {
			s.renderAgentSidebarHoverCard(c, t, p, tx, previews.hover)
		} else {
			s.shelves.HoverCard = SidebarHoverCardState{}
		}
		s.renderSidebarDetachDropZone(c, t, p, tx, &drag)
	})
	s.reconcileSidebarDragState(c, &drag)
}

// phonePageRowGap is the room between the shelves of a page.
const phonePageRowGap = kit.PhonePageGap - 2

func (s *Controller) renderPhonePages(c *ui.Context, base sidebarSectionArgs, padL, padR, minH float32) {
	s.shelves.phonePager.Pages(c, kit.PhonePages{
		Page: int(s.search.PhonePage), Count: int(kit.PhonePageCount), Scroll: &s.shelves.SidebarListScroll, MinH: minH,
		Still: kit.MotionDisabled(s.h.Motion(), c),
	}, func(i int, page ui.Element, scroll *ui.ScrollState) {
		sec := base
		sec.scrollY = scroll.Y
		page.Padding(0, padR, 0, padL).Gap(phonePageRowGap)
		s.renderPhonePage(c, kit.PhoneSessionPage(i), page, sec)
	})
}

func (s *Controller) renderPhonePage(c *ui.Context, which kit.PhoneSessionPage, page ui.Element, sec sidebarSectionArgs) {
	if which == kit.PhonePagePulse {
		s.renderPhonePulse(c, sec, page, phonePageRowGap)
		return
	}
	working, pinned, recents, scheduled, older, settled, _ := s.FamilyBuckets(c.Now())
	args := sidebarSessionListsArgs{
		baseSec: sec, pinned: pinned, recents: recents, working: working, scheduled: scheduled, older: older, settled: settled, listGap: phonePageRowGap,
	}
	if which == kit.PhonePageSettled {
		s.renderPhoneSettled(c, args)
		return
	}
	s.renderPhoneAllSessionLists(c, args)
}

// renderPhoneSettled lists what is done, newest first.
func (s *Controller) renderPhoneSettled(c *ui.Context, args sidebarSessionListsArgs) {
	sec := args.baseSec
	if len(args.settled) == 0 {
		s.renderPhoneSessionEmptyState(c, sec, "settled", sec.tx.AgentSettledEmpty(), sec.tx.MobileFilterSettledEmptyDesc(), kit.AgentSettleCheckIcon)
		return
	}
	const rowGap = float32(6)
	kit.HoldSelection(c, ui.Column(c.Key("sidebar-settled-page")).Gap(rowGap).MinWidth(0).Shrink(0), func() {
		s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{
			t: sec.t, p: sec.p, tx: sec.tx, families: args.settled, keyPrefix: "settled-sess-", compact: true, previews: sec.previews,
			scrollY: sec.scrollY, viewH: sec.viewH, rowsTopY: sec.sectionY, rowGap: rowGap, drag: sec.drag,
		})
	})
}

func (s *Controller) renderPhonePageTabs(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, padL, padR float32) {
	still := kit.MotionDisabled(s.h.Motion(), c)
	s.shelves.phonePager.Tabs(c, kit.PhonePageTabs{
		Key: "phone-session-tabs", Theme: t, Pal: p, Page: int(s.search.PhonePage), Scroll: &s.shelves.SidebarListScroll,
		Tabs:  []kit.PhonePageTab{{Label: tx.MobileTabPulse(), Badge: s.PhoneWaiting(c)}, {Label: tx.MobileFilterAll()}, {Label: tx.SidebarSettledShelf()}},
		Left:  padL,
		Right: padR, Desktop: s.h.IsDesktopPlatform(), Glass: s.h.Material() == 0, Still: still,
		ToTop: func() { s.scrollListToTop(still) },
	})
}

func (s *Controller) scrollListToTop(still bool) {
	scroll := &s.shelves.SidebarListScroll
	switch {
	case scroll.Y <= 1:
	case still:
		scroll.Y = 0
	default:
		scroll.ScrollTo(0, 0, kit.ScrollGlideAnim(s.h.Motion()))
	}
}

func (s *Controller) renderPhoneAllSessionLists(c *ui.Context, args sidebarSessionListsArgs) {
	base := args.baseSec
	activeSessionID := base.activeSessionID
	const rowGap float32 = 6
	hdrH := s.sidebarShelfHeaderHeight()
	curY := base.sectionY
	rendered := false

	if len(args.pinned) > 0 {
		sec := base
		sec.families, sec.sectionY = args.pinned, curY
		s.renderAgentPinnedShelf(c, sec)
		curY += hdrH + rowGap + s.sectionFamiliesHeight(c, false, args.pinned, rowGap, activeSessionID) + args.listGap
		rendered = true
	}
	if len(args.recents) > 0 {
		sec := base
		sec.families, sec.sectionY = args.recents, curY
		s.renderAgentRecentsShelf(c, sec)
		curY += hdrH + rowGap + s.sectionFamiliesHeight(c, false, args.recents, rowGap, activeSessionID) + args.listGap
		rendered = true
	}

	drawerHdrH := s.h.TouchControlSize(c, RowHeight)
	if len(args.working) > 0 {
		sec := base
		sec.families, sec.sectionY = args.working, curY
		s.renderAgentWorkingDrawer(c, sec)
		curY += 4 + drawerHdrH + args.listGap
		if s.shelves.WorkingExpanded {
			curY += 1 + s.sectionFamiliesHeight(c, false, args.working, 2, activeSessionID)
		}
		rendered = true
	} else {
		s.shelves.WorkingExpanded = false
	}
	if len(args.scheduled) > 0 {
		sec := base
		sec.families, sec.sectionY = args.scheduled, curY
		s.renderAgentScheduledDrawer(c, sec)
		curY += 4 + drawerHdrH + args.listGap
		if s.shelves.ScheduledExpanded {
			curY += 1 + s.sectionFamiliesHeight(c, false, args.scheduled, 2, activeSessionID)
		}
		rendered = true
	} else {
		s.shelves.ScheduledExpanded = false
	}
	if len(args.older) > 0 {
		sec := base
		sec.families, sec.sectionY = args.older, curY
		s.renderAgentOlderDrawer(c, sec)
		curY += 4 + drawerHdrH + args.listGap
		if s.shelves.OlderExpanded {
			curY += 1 + s.sectionFamiliesHeight(c, false, args.older, 2, activeSessionID)
		}
		rendered = true
	} else {
		s.shelves.OlderExpanded = false
	}
	if len(args.settled) > 0 || s.shelves.SettledExpanded {
		sec := base
		sec.families, sec.sectionY = args.settled, curY
		s.renderAgentSettledDrawer(c, sec)
		rendered = true
	}

	if !rendered {
		tx := base.tx
		if len(s.h.IndexProjects()) == 0 && !s.h.HasRemoteHosts() {
			s.renderPhoneSessionEmptyState(c, base, "all", tx.AgentNoSessionsHint(), tx.AgentNoProjectsHint(), kit.AgentSquarePenIcon)
			return
		}
		s.renderPhoneSessionEmptyState(c, base, "all", tx.AgentNoSessionsHint(), tx.MobileFilterAllEmptyDesc(), kit.AgentSquarePenIcon)
	}
}

func (s *Controller) renderPhoneSessionEmptyState(c *ui.Context, sec sidebarSectionArgs, name, title, desc string, icon kit.IconRef) {
	p, key := sec.p, "sidebar-empty-"+name
	ui.Column(c.Key(key)).FillWidth().Grow(1).MinHeight(240).Center().Padding(24, 24).Gap(10).Children(func() {
		ui.Box(c.Key(key+"-badge")).Size(52, 52).Radius(26).Center().
			Background(p.SurfaceSubtle).Border(0.5, p.Border.Alpha(0.7)).Children(func() {
			icon.DrawView(c, 22, p.Muted, 0, true)
		})
		ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).TextAlign(ui.Center)
		ui.Text(c, desc).FontSize(kit.FontBody).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(280)
	})
}

// PhoneFilterItem is the button in the top bar that says whose sessions the
// tab lists.
func (s *Controller) PhoneFilterItem(c *ui.Context, t *ui.Theme, p kit.Palette) kit.PhoneTopBarUtilityItem {
	tx := s.h.Tx(c)
	label, on := s.filterLabel(tx)
	return kit.PhoneTopBarUtilityItem{
		Key: "sidebar-project-filter", Label: label, Icon: kit.AgentListFilterIcon, Active: on, Busy: false,
		OnClick: func() { s.toggleProjectFilter(c) },
		Attach: func(btn ui.Element) {
			s.renderAgentProjectFilterPopover(c, agentProjectFilterPopoverArgs{t: t, p: p, tones: kit.AgentChatTones(s.h.Material(), t, p), tx: tx}, btn, btn)
		},
	}
}

// RenderPhoneFilterScope names what the filter leaves, beside the title, and
// ends the filter when pressed. Without a filter it draws nothing.
func (s *Controller) RenderPhoneFilterScope(c *ui.Context, t *ui.Theme, p kit.Palette) {
	s.renderSidebarFilterScopeChip(c, p, kit.AgentSidebarTextTones(t, p), s.h.Tx(c), s.h.ScopedFilterProjects())
}

func (s *Controller) searching() bool {
	return !s.h.UsesPhoneSessionRoot() && strings.TrimSpace(*s.searchQuery) != ""
}

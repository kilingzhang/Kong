package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type mobileFilterPillSpec struct {
	key   string
	kind  kit.PhoneSessionFilter
	label string
}

type phoneFilteredShelfSpec struct {
	secKey     string
	hdrKey     string
	label      string
	rowsPrefix string
	compact    bool
}

func (s *Controller) renderMobileStatusFilterPills(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) {
	if !s.h.UsesPhoneSessionRoot() {
		return
	}
	sideTones := kit.AgentSidebarTextTones(t, p)
	disableMotion := kit.MotionDisabled(s.h.Motion(), c)
	items := [5]mobileFilterPillSpec{
		{key: "mobile-filter-all", kind: kit.PhoneFilterAll, label: tx.MobileFilterAll()},
		{key: "mobile-filter-unread", kind: kit.PhoneFilterUnread, label: tx.MobileFilterUnread()},
		{key: "mobile-filter-running", kind: kit.PhoneFilterRunning, label: tx.MobileFilterRunning()},
		{key: "mobile-filter-approval", kind: kit.PhoneFilterApproval, label: tx.MobileFilterApproval()},
		{key: "mobile-filter-settled", kind: kit.PhoneFilterSettled, label: tx.MobileFilterSettled()},
	}

	// Pills share the row equally when every label fits at its natural
	// width; otherwise they keep that width and the row scrolls sideways
	// edge to edge, so a narrow phone never truncates a label.
	const pillPadX, pillGap float32 = 12, 6
	var natural [len(items)]float32
	total := pillGap * float32(len(items)-1)
	for i, item := range items {
		w, _ := c.MeasureText(0, ui.Span{Text: item.label, Size: 12.5, Weight: 600})
		natural[i] = w + 2*pillPadX
		total += natural[i]
	}
	winW, _ := c.Size()
	vp := s.h.Viewport()
	bleedL, bleedR := 14+vp.SafeLeft, 14+vp.SafeRight
	fits := total <= winW-bleedL-bleedR

	renderPills := func() {
		for i, item := range items {
			spec := item
			active := s.search.PhoneStatusFilter == spec.kind
			btn := ui.ButtonBase(c.Key(spec.key)).MinWidth(natural[i]).Shrink(0).MinHeight(38).
				Padding(0, pillPadX).Radius(19).Center().Role(ui.RoleTab).
				AccessSelected(active).Label(spec.label)
			if fits {
				btn.Grow(1)
			}

			fg := sideTones.Section
			weight := 500
			if active {
				bg := p.AccentContainer
				if bg.A == 0 {
					bg = p.Accent.Alpha(0.16)
				}
				btn.Background(bg).Border(1, p.Accent.Alpha(0.45))
				fg = p.Accent
				weight = 600
			} else {
				bg := p.Text.Alpha(0.05)
				if btn.Pressed() {
					bg = p.Pressed
					fg = p.Text
				} else if kit.TouchHover(c, btn) {
					bg = p.Hover
					fg = p.Text
				}
				btn.Background(bg).Border(0.5, p.Border.Alpha(0.65))
			}
			kit.ApplyTouchPressScale(c, btn, 0.95, disableMotion)
			btn.Children(func() {
				ui.Text(c, spec.label).FontSize(12.5).FontWeight(weight).
					TextColor(fg).SingleLine()
			})
			kit.BindTouchClick(c, btn, func() {
				s.h.TouchHapticSelection(c)
				if s.search.PhoneStatusFilter != spec.kind {
					s.search.PhoneStatusFilter = spec.kind
					s.shelves.SidebarListScroll.Y = 0
				}
			})
		}
	}
	if fits {
		ui.Row(c.Key("mobile-status-filter-pills")).FillWidth().Shrink(0).Gap(pillGap).AlignItems(ui.Center).Children(renderPills)
		return
	}
	scrollSt := ui.Local(c.Root(), "mobile-status-filter-pills-st", func() ui.ScrollState { return ui.ScrollState{} })
	// An explicit width: FillWidth with negative margins would only shift
	// the strip left and still clip it at the body's right padding.
	ui.Box(c.Key("mobile-status-filter-pills-wrap")).Width(winW).Shrink(0).Margin(0, 0, 0, -bleedL).Children(func() {
		ui.ScrollHorizontal(c.Key("mobile-status-filter-pills-scroll")).FillWidth().
			TrackScroll(scrollSt).ScrollbarAxes(false, false).Children(func() {
			ui.Row(c.Key("mobile-status-filter-pills")).Gap(pillGap).Padding(0, bleedR, 0, bleedL).AlignItems(ui.Center).Children(renderPills)
		})
	})
}

func (s *Controller) matchPhoneStatusFilter(sess agentproto.Session, filter kit.PhoneSessionFilter) bool {
	switch filter {
	case kit.PhoneFilterUnread:
		return sess.HasUnread
	case kit.PhoneFilterRunning:
		return kit.SessionHasActiveWork(sess)
	case kit.PhoneFilterApproval:
		return sess.PendingCount > 0 || s.h.SessionViewInfo(sess.ID).PendingRequests > 0
	case kit.PhoneFilterSettled:
		return sess.SettledAt != nil
	default:
		return true
	}
}

func (s *Controller) filterFamilySlice(filter kit.PhoneSessionFilter, src []SessionFamily) []SessionFamily {
	var out []SessionFamily
	for _, fam := range src {
		parentMatch := s.matchPhoneStatusFilter(fam.Parent, filter)
		var children []agentproto.Session
		for _, ch := range fam.Children {
			if s.matchPhoneStatusFilter(ch, filter) {
				children = append(children, ch)
			}
		}
		if parentMatch || len(children) > 0 {
			out = append(out, SessionFamily{Parent: fam.Parent, Children: children})
		}
	}
	return out
}

func (s *Controller) filterPhoneSessionBuckets(
	filter kit.PhoneSessionFilter,
	pinned, recents, working, scheduled, older, settled []SessionFamily,
) ([]SessionFamily, []SessionFamily, []SessionFamily, []SessionFamily, []SessionFamily, []SessionFamily) {
	return s.filterFamilySlice(filter, pinned),
		s.filterFamilySlice(filter, recents),
		s.filterFamilySlice(filter, working),
		s.filterFamilySlice(filter, scheduled),
		s.filterFamilySlice(filter, older),
		s.filterFamilySlice(filter, settled)
}

func (s *Controller) renderPhoneSessionLists(c *ui.Context, args sidebarSessionListsArgs) {
	if s.search.PhoneStatusFilter == kit.PhoneFilterAll {
		s.renderPhoneAllSessionLists(c, args)
		return
	}
	s.renderPhoneFilteredSessionLists(c, args)
}

func (s *Controller) renderPhoneAllSessionLists(c *ui.Context, args sidebarSessionListsArgs) {
	base := args.baseSec
	activeSessionID := base.activeSessionID
	const rowGap float32 = 6
	hdrH := s.sidebarShelfHeaderHeight()
	curY := float32(0)
	rendered := false

	if len(args.pinned) > 0 {
		sec := base
		sec.families, sec.sectionY = args.pinned, curY
		s.renderAgentPinnedShelf(c, sec)
		curY += hdrH + rowGap + s.sectionFamiliesHeight(c, base.m, false, args.pinned, rowGap, activeSessionID) + args.listGap
		rendered = true
	}
	if len(args.recents) > 0 {
		sec := base
		sec.families, sec.sectionY = args.recents, curY
		s.renderAgentRecentsShelf(c, sec)
		curY += hdrH + rowGap + s.sectionFamiliesHeight(c, base.m, false, args.recents, rowGap, activeSessionID) + args.listGap
		rendered = true
	}

	drawerHdrH := s.h.TouchControlSize(c, RowHeight)
	if len(args.working) > 0 {
		sec := base
		sec.families, sec.sectionY = args.working, curY
		s.renderAgentWorkingDrawer(c, sec)
		curY += 4 + drawerHdrH + args.listGap
		if s.shelves.WorkingExpanded {
			curY += 1 + s.sectionFamiliesHeight(c, base.m, false, args.working, 2, activeSessionID)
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
			curY += 1 + s.sectionFamiliesHeight(c, base.m, false, args.scheduled, 2, activeSessionID)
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
			curY += 1 + s.sectionFamiliesHeight(c, base.m, false, args.older, 2, activeSessionID)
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
		s.renderPhoneSessionEmptyState(c, base, args, 0)
	}
}

func (s *Controller) renderPhoneFilteredSessionLists(c *ui.Context, args sidebarSessionListsArgs) {
	base := args.baseSec
	curY := float32(0)
	sections := 0
	render := func(families []SessionFamily, spec phoneFilteredShelfSpec) {
		if len(families) == 0 {
			return
		}
		sec := base
		sec.families, sec.sectionY = families, curY
		curY += s.renderPhoneFilteredShelf(c, sec, spec) + args.listGap
		sections++
	}
	tx := base.tx
	render(args.pinned, phoneFilteredShelfSpec{
		secKey: "phone-pinned-section", hdrKey: "phone-pinned-header",
		label: tx.SidebarPinnedShelf(), rowsPrefix: "phone-pinned-row-",
	})
	render(args.recents, phoneFilteredShelfSpec{
		secKey: "sidebar-recents-filtered", hdrKey: "sidebar-recents-hdr",
		label: tx.SidebarRecentsShelf(), rowsPrefix: "sess-",
	})
	render(args.working, phoneFilteredShelfSpec{
		secKey: "sidebar-working-filtered", hdrKey: "sidebar-working-filtered-hdr",
		label: tx.SidebarWorkingShelf(), rowsPrefix: "work-sess-",
	})
	render(args.scheduled, phoneFilteredShelfSpec{
		secKey: "sidebar-scheduled-filtered", hdrKey: "sidebar-scheduled-hdr",
		label: tx.SidebarScheduledShelf(), rowsPrefix: "sched-sess-",
	})
	render(args.older, phoneFilteredShelfSpec{
		secKey: "sidebar-older-filtered", hdrKey: "sidebar-older-hdr",
		label: tx.SidebarOlderShelf(), rowsPrefix: "older-sess-",
	})
	render(args.settled, phoneFilteredShelfSpec{
		secKey: "sidebar-settled-filtered", hdrKey: "sidebar-settled-filtered-hdr",
		label: tx.SidebarSettledShelf(), rowsPrefix: "settled-sess-", compact: true,
	})
	if sections == 0 {
		s.renderPhoneSessionEmptyState(c, base, args, 0)
	}
}

func (s *Controller) renderPhoneFilteredShelf(c *ui.Context, sec sidebarSectionArgs, spec phoneFilteredShelfSpec) float32 {
	const rowGap float32 = 6
	hdrH := s.sidebarShelfHeaderHeight()
	rowsTopY := sec.sectionY + hdrH + rowGap
	ui.Column(c.Key(spec.secKey)).Gap(rowGap).MinWidth(0).Shrink(0).Children(func() {
		s.renderAgentShelfHeader(c, sec.sideTones, sec.m, spec.hdrKey, spec.label)
		s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{
			t:               sec.t,
			p:               sec.p,
			m:               sec.m,
			tx:              sec.tx,
			families:        sec.families,
			activeSessionID: sec.activeSessionID,
			keyPrefix:       spec.rowsPrefix,
			compact:         spec.compact,
			trackRecentPos:  false,
			previews:        sec.previews,
			scrollY:         sec.scrollY,
			viewH:           sec.viewH,
			rowsTopY:        rowsTopY,
			rowGap:          rowGap,
			drag:            sec.drag,
		})
	})
	return hdrH + rowGap + s.sectionFamiliesHeight(c, sec.m, spec.compact, sec.families, rowGap, sec.activeSessionID)
}

func (s *Controller) renderPhoneSessionEmptyState(c *ui.Context, sec sidebarSectionArgs, args sidebarSessionListsArgs, curY float32) {
	title, desc := "", ""
	key := "sidebar-empty-all"
	icon := kit.AgentSquarePenIcon
	switch s.search.PhoneStatusFilter {
	case kit.PhoneFilterUnread:
		title, desc = sec.tx.MobileFilterUnreadEmpty(), sec.tx.MobileFilterUnreadEmptyDesc()
		key, icon = "sidebar-empty-unread", kit.AgentMarkUnreadIcon
	case kit.PhoneFilterSettled:
		title, desc = sec.tx.AgentSettledEmpty(), sec.tx.MobileFilterSettledEmptyDesc()
		key, icon = "sidebar-empty-settled", kit.AgentSettleCheckIcon
	case kit.PhoneFilterRunning:
		title, desc = sec.tx.MobileFilterRunningEmpty(), sec.tx.MobileFilterRunningEmptyDesc()
		key, icon = "sidebar-empty-running", kit.AgentBoltOutlineIcon
	case kit.PhoneFilterApproval:
		title, desc = sec.tx.MobileFilterApprovalEmpty(), sec.tx.MobileFilterApprovalEmptyDesc()
		key, icon = "sidebar-empty-approval", kit.AgentCheckIcon
	default:
		if len(args.pinned)+len(args.recents)+len(args.working)+len(args.scheduled)+len(args.older)+len(args.settled) == 0 {
			title, desc = sec.tx.AgentNoSessionsHint(), sec.tx.MobileFilterAllEmptyDesc()
		} else if len(args.pinned)+len(args.recents)+len(args.working)+len(args.scheduled)+len(args.older) == 0 {
			title, desc = sec.tx.MobileFilterAllEmptyActiveTitle(), sec.tx.MobileFilterAllEmptySettledDesc()
			key = "sidebar-empty-active"
		}
	}
	if title == "" {
		return
	}
	minH := max(float32(240), sec.viewH-curY-8)
	p := sec.p
	ui.Column(c.Key(key)).FillWidth().MinHeight(minH).Center().Padding(24, 24).Gap(10).Children(func() {
		ui.Box(c.Key(key+"-badge")).Size(52, 52).Radius(26).Center().
			Background(p.SurfaceSubtle).Border(0.5, p.Border.Alpha(0.7)).Children(func() {
			icon.DrawView(c, 22, p.Muted, 0, true)
		})
		ui.Text(c, title).FontSize(15.5).FontWeight(600).TextColor(p.Text).TextAlign(ui.Center)
		ui.Text(c, desc).FontSize(13).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(280)
	})
}

package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type mobileScrollFilterMatchKey struct{}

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

	// Pills share a recessed iOS segmented track with a spring-gliding active
	// capsule when every label fits; otherwise they keep their natural width
	// and scroll sideways edge to edge so narrow phones never truncate a label.
	const pillPadX, pillGap float32 = 10, 4
	var natural [len(items)]float32
	total := pillGap*float32(len(items)-1) + 6
	for i, item := range items {
		w, _ := c.MeasureText(0, ui.Span{Text: item.label, Size: kit.FontBody, Weight: kit.WeightStrong})
		natural[i] = w + 2*pillPadX
		total += natural[i]
	}
	winW, _ := c.Size()
	vp := s.h.Viewport()
	bleedL, bleedR := 14+vp.SafeLeft, 14+vp.SafeRight
	availRowW := winW - bleedL - bleedR
	fits := total <= availRowW

	if fits {
		s.renderMobileStatusFilterTrack(c, mobileFilterTrackArgs{
			mobileFilterPillsArgs: mobileFilterPillsArgs{
				t: t, p: p, sideTones: sideTones, items: items, natural: natural,
				pillPadX: pillPadX, disableMotion: disableMotion,
			},
			availRowW: availRowW,
		})
		return
	}
	s.renderMobileStatusFilterScrollPills(c, mobileFilterScrollPillsArgs{
		mobileFilterPillsArgs: mobileFilterPillsArgs{
			t: t, p: p, sideTones: sideTones, items: items, natural: natural,
			pillPadX: pillPadX, disableMotion: disableMotion,
		},
		winW: winW, bleedL: bleedL, bleedR: bleedR, pillGap: pillGap,
	})
}

type mobileFilterPillsArgs struct {
	t             *ui.Theme
	p             kit.Palette
	sideTones     kit.AgentSidebarTones
	items         [5]mobileFilterPillSpec
	natural       [5]float32
	pillPadX      float32
	disableMotion bool
}

type mobileFilterTrackArgs struct {
	mobileFilterPillsArgs
	availRowW float32
}

type mobileFilterScrollPillsArgs struct {
	mobileFilterPillsArgs
	winW, bleedL, bleedR, pillGap float32
}

func (s *Controller) renderMobileStatusFilterTrack(c *ui.Context, a mobileFilterTrackArgs) {
	t, p := a.t, a.p
	sideTones, items, natural := a.sideTones, a.items, a.natural
	availRowW, pillPadX, disableMotion := a.availRowW, a.pillPadX, a.disableMotion
	type filterTrackRects struct {
		rects  [len(items)]ui.Rect
		inited bool
	}
	st := ui.Local(c.Root(), "mobile-filter-track-rects", func() filterTrackRects { return filterTrackRects{} })
	trackBg := p.Text.Alpha(0.06)
	trackBorder := p.Text.Alpha(0.05)
	indBg := ui.RGBA(255, 255, 255, 0.86)
	indBorder := ui.RGBA(255, 255, 255, 0.92)
	indShadow := ui.RGBA(0, 0, 0, 0.08)
	if t.Dark {
		trackBg = ui.RGBA(255, 255, 255, 0.065)
		trackBorder = ui.RGBA(255, 255, 255, 0.07)
		indBg = ui.RGBA(255, 255, 255, 0.16)
		indBorder = ui.RGBA(255, 255, 255, 0.24)
		indShadow = ui.RGBA(0, 0, 0, 0.28)
	}
	activeIdx := 0
	for i, item := range items {
		if s.search.PhoneStatusFilter == item.kind {
			activeIdx = i
			break
		}
	}
	track := ui.Row(c.Key("mobile-status-filter-pills")).FillWidth().Shrink(0).
		Height(38).Padding(3).Gap(2).Radius(19).AlignItems(ui.Center)
	if !kit.ApplyMobileControlGlass(c, track, p, kit.MobileControlGlassOpts{Radius: 19, Interactive: false, Pressed: false, IsDesktop: s.h.IsDesktopPlatform(), GlassMaterial: s.h.Material() == 0}) {
		track.Background(trackBg).Border(0.5, trackBorder)
	}
	trackB := track.LayoutBounds()
	trackW := trackB.W
	if trackW <= 40 {
		trackW = availRowW
	}
	targetX, targetW := float32(3), max(float32(0), (trackW-6-2*float32(len(items)-1))/float32(len(items)))
	if r := st.rects[activeIdx]; r.W > 1 && trackB.W > 40 {
		targetX = r.X - trackB.X
		targetW = r.W
	} else {
		targetX = 3 + float32(activeIdx)*(targetW+2)
	}
	var indX, indW float32
	if disableMotion || c.Instant() || !st.inited {
		st.inited = true
		indX = track.Jump("mobile-filter-ind-x", targetX)
		indW = track.Jump("mobile-filter-ind-w", targetW)
	} else {
		anim := kit.MotionSelectionGlideAnim(kit.MotionMode(s.h.Motion()))
		anim.Spring.Precision = 0.2
		indX = track.AnimateTo("mobile-filter-ind-x", targetX, anim)
		indW = track.AnimateTo("mobile-filter-ind-w", targetW, anim)
	}
	track.Children(func() {
		if indW > 1 {
			ui.Box(c.Key("mobile-filter-active-indicator")).
				Absolute().Top(3).Bottom(3).Left(indX).Width(indW).
				Radius(16).Background(indBg).Border(0.5, indBorder).
				Shadow(0, 1, 5, 0, indShadow).
				ZIndex(0).PassThrough().IgnoreInput(true).AccessHidden(true)
		}
		for i, item := range items {
			spec := item
			active := s.search.PhoneStatusFilter == spec.kind
			btn := ui.ButtonBase(c.Key(spec.key)).MinWidth(natural[i]).Grow(1).Shrink(0).
				FillHeight().Padding(0, pillPadX).Radius(16).Center().ZIndex(1).
				Role(ui.RoleTab).AccessSelected(active).Label(spec.label)
			if b := btn.LayoutBounds(); b.W > 1 {
				st.rects[i] = b
			}
			fg := sideTones.Section
			weight := kit.WeightMedium
			if active {
				fg = p.Text
				if !t.Dark {
					fg = p.Accent
				}
				weight = kit.WeightStrong
			} else if btn.Pressed() || kit.TouchHover(c, btn) {
				fg = p.Text
			}
			btn.Children(func() {
				vis := ui.Box(c).Center()
				kit.ApplyTouchPressScaleTarget(c, btn, vis, 0.92, disableMotion)
				vis.Children(func() {
					ui.Text(c, spec.label).FontSize(kit.FontBody).FontWeight(weight).
						TextColor(fg).SingleLine()
				})
			})
			kit.BindTouchClick(c, btn, func() {
				s.h.TouchHapticSelection(c)
				if s.search.PhoneStatusFilter != spec.kind {
					s.search.PhoneStatusFilter = spec.kind
					s.shelves.SidebarListScroll.Y = 0
				}
			})
		}
	})
}

func (s *Controller) renderMobileStatusFilterScrollPills(c *ui.Context, a mobileFilterScrollPillsArgs) {
	t, p := a.t, a.p
	sideTones, items, natural := a.sideTones, a.items, a.natural
	pillPadX, disableMotion := a.pillPadX, a.disableMotion
	winW, bleedL, bleedR, pillGap := a.winW, a.bleedL, a.bleedR, a.pillGap
	renderScrollPills := func() {
		for i, item := range items {
			spec := item
			active := s.search.PhoneStatusFilter == spec.kind
			btn := ui.ButtonBase(c.Key(spec.key)).MinWidth(natural[i]).Shrink(0).MinHeight(36).
				Radius(18).Center().Role(ui.RoleTab).
				AccessSelected(active).Label(spec.label)
			fg := sideTones.Section
			weight := kit.WeightMedium
			cardBg, cardBorder := kit.PhoneCardSurface(t.Dark, p)
			pillBg := p.Text.Alpha(0.055)
			pillBorder := ui.Transparent
			if active {
				pillBg = cardBg
				pillBorder = cardBorder
				fg = p.Accent
				if t.Dark {
					fg = p.Text
				}
				weight = kit.WeightStrong
			} else if btn.Pressed() {
				pillBg = p.Pressed
				fg = p.Text
			} else if kit.TouchHover(c, btn) {
				pillBg = p.Hover
				fg = p.Text
			}
			btn.Children(func() {
				vis := ui.Box(c).Fill().Padding(0, pillPadX).Radius(18).Center()
				if !active {
					vis.Background(pillBg)
					kit.ApplyHoverColorTransition(c, vis)
				}
				kit.ApplyTouchPressScaleTarget(c, btn, vis, 0.93, disableMotion)
				vis.Children(func() {
					if active {
						glide := ui.Box(c.Key("mobile-scroll-filter-glide-" + spec.key)).
							Absolute().Fill().ZIndex(-1).Radius(18).Background(pillBg).IgnoreInput(true)
						if pillBorder.A > 0 {
							glide.Border(0.5, pillBorder)
						}
						kit.ApplyPhoneCardElevation(glide, t.Dark)
						kit.ApplySharedSelectionMatch(c, glide, mobileScrollFilterMatchKey{})
					}
					ui.Text(c, spec.label).FontSize(kit.FontBody).FontWeight(weight).
						TextColor(fg).SingleLine()
				})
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
	scrollSt := ui.Local(c.Root(), "mobile-status-filter-pills-st", func() ui.ScrollState { return ui.ScrollState{} })
	// An explicit width: FillWidth with negative margins would only shift
	// the strip left and still clip it at the body's right padding.
	ui.Box(c.Key("mobile-status-filter-pills-wrap")).Width(winW).Shrink(0).Margin(0, 0, 0, -bleedL).Children(func() {
		ui.ScrollHorizontal(c.Key("mobile-status-filter-pills-scroll")).FillWidth().
			TrackScroll(scrollSt).ScrollbarAxes(false, false).Children(func() {
			ui.Row(c.Key("mobile-status-filter-pills")).Gap(pillGap).Padding(0, bleedR, 0, bleedL).AlignItems(ui.Center).Children(renderScrollPills)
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
			if _, room := s.roomRow(fam.Parent.ID); room {
				children = fam.Children // a room keeps its members inside its row
			}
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
	curY := base.sectionY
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
	curY := base.sectionY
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
		ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).TextAlign(ui.Center)
		ui.Text(c, desc).FontSize(kit.FontBody).TextColor(p.Muted).TextAlign(ui.Center).MaxWidth(280)
	})
}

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
	items := [4]mobileFilterPillSpec{
		{key: "mobile-filter-all", kind: kit.PhoneFilterAll, label: tx.MobileFilterAll()},
		{key: "mobile-filter-running", kind: kit.PhoneFilterRunning, label: tx.MobileFilterRunning()},
		{key: "mobile-filter-approval", kind: kit.PhoneFilterApproval, label: tx.MobileFilterApproval()},
		{key: "mobile-filter-settled", kind: kit.PhoneFilterSettled, label: tx.MobileFilterSettled()},
	}

	ui.Row(c.Key("mobile-status-filter-pills")).FillWidth().Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
		for _, item := range items {
			spec := item
			active := s.search.PhoneStatusFilter == spec.kind
			btn := ui.ButtonBase(c.Key(spec.key)).Grow(1).MinWidth(0).MinHeight(38).
				Padding(0, 8).Radius(19).Center().Role(ui.RoleTab).
				AccessSelected(active).Label(spec.label)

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
					TextColor(fg).SingleLine().Ellipsis("…")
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

func (s *Controller) matchPhoneStatusFilter(sess agentproto.Session, filter kit.PhoneSessionFilter) bool {
	switch filter {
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

func (s *Controller) renderPhoneFilteredShelf(c *ui.Context, sec sidebarSectionArgs, spec phoneFilteredShelfSpec) float32 {
	if len(sec.families) == 0 {
		return 0
	}
	rowGap := float32(2)
	if s.h.UsesPhoneSessionRoot() {
		rowGap = 6
	}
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

type phoneFilteredShelvesArgs struct {
	baseSec   sidebarSectionArgs
	working   []SessionFamily
	scheduled []SessionFamily
	older     []SessionFamily
	settled   []SessionFamily
	curY      float32
	listGap   float32
}

func (s *Controller) renderPhoneFilteredShelves(c *ui.Context, args phoneFilteredShelvesArgs) {
	tx := args.baseSec.tx
	curY := args.curY
	shelves := []struct {
		families []SessionFamily
		spec     phoneFilteredShelfSpec
	}{
		{args.working, phoneFilteredShelfSpec{secKey: "sidebar-working-filtered", hdrKey: "sidebar-working-hdr", label: tx.SidebarWorkingShelf(), rowsPrefix: "work-sess-"}},
		{args.scheduled, phoneFilteredShelfSpec{secKey: "sidebar-scheduled-filtered", hdrKey: "sidebar-scheduled-hdr", label: tx.SidebarScheduledShelf(), rowsPrefix: "sched-sess-"}},
		{args.older, phoneFilteredShelfSpec{secKey: "sidebar-older-filtered", hdrKey: "sidebar-older-hdr", label: tx.SidebarOlderShelf(), rowsPrefix: "older-sess-"}},
	}
	for _, entry := range shelves {
		if len(entry.families) == 0 {
			continue
		}
		sec := args.baseSec
		sec.families, sec.sectionY = entry.families, curY
		curY += s.renderPhoneFilteredShelf(c, sec, entry.spec) + args.listGap
	}
	if s.search.PhoneStatusFilter == kit.PhoneFilterSettled && len(args.settled) > 0 {
		sec := args.baseSec
		sec.families, sec.sectionY = args.settled, curY
		s.renderPhoneFilteredShelf(c, sec, phoneFilteredShelfSpec{secKey: "sidebar-settled-filtered", hdrKey: "sidebar-settled-hdr", label: tx.SidebarSettledShelf(), rowsPrefix: "settled-sess-", compact: true})
		return
	}
	if len(args.settled) > 0 || s.shelves.SettledExpanded {
		sec := args.baseSec
		sec.families, sec.sectionY = args.settled, curY
		s.renderAgentSettledDrawer(c, sec)
	}
}

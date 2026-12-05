package sidebar

import (
	"slices"
	"strings"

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

	ui.Row(c.Key("mobile-status-filter-pills")).FillWidth().Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
		for _, item := range items {
			spec := item
			active := s.search.PhoneStatusFilter == spec.kind
			btn := ui.ButtonBase(c.Key(spec.key)).Grow(1).MinWidth(0).MinHeight(38).
				Padding(0, 6).Radius(19).Center().Role(ui.RoleTab).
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

type phoneFamilyRank struct {
	fam     SessionFamily
	metrics familyBucketMetrics
}

// mergePhoneSessionFamilies flattens every non-settled bucket into one list so the
// top filter pills remain the only status grouping. Needs-input families stay on
// top, then active work, then the rest by most recent activity.
func (s *Controller) mergePhoneSessionFamilies(buckets ...[]SessionFamily) []SessionFamily {
	total := 0
	for _, bucket := range buckets {
		total += len(bucket)
	}
	if total == 0 {
		return nil
	}
	ranked := make([]phoneFamilyRank, 0, total)
	for _, bucket := range buckets {
		for i := range bucket {
			ranked = append(ranked, phoneFamilyRank{fam: bucket[i], metrics: s.familyBucketMetrics(bucket[i])})
		}
	}
	slices.SortStableFunc(ranked, func(a, b phoneFamilyRank) int {
		if a.metrics.bestPriority != b.metrics.bestPriority {
			return int(a.metrics.bestPriority) - int(b.metrics.bestPriority)
		}
		if a.metrics.hasActiveWork != b.metrics.hasActiveWork {
			if a.metrics.hasActiveWork {
				return -1
			}
			return 1
		}
		if cmp := compareInt64Desc(a.metrics.maxActMs, b.metrics.maxActMs); cmp != 0 {
			return cmp
		}
		if cmp := compareInt64Desc(a.fam.Parent.CreatedAt, b.fam.Parent.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.fam.Parent.ID, b.fam.Parent.ID)
	})
	out := make([]SessionFamily, len(ranked))
	for i := range ranked {
		out[i] = ranked[i].fam
	}
	return out
}

func (s *Controller) renderPhoneSessionLists(c *ui.Context, args sidebarSessionListsArgs) {
	base := args.baseSec
	activeSessionID := base.activeSessionID
	const rowGap float32 = 6
	curY := float32(0)
	if len(args.pinned) > 0 {
		sec := base
		sec.families, sec.sectionY = args.pinned, curY
		s.renderAgentPinnedShelf(c, sec)
		curY += s.sidebarShelfHeaderHeight() + rowGap + s.sectionFamiliesHeight(c, base.m, false, args.pinned, rowGap, activeSessionID) + args.listGap
	}

	families := args.settled
	compact := true
	keyPrefix := "settled-sess-"
	if s.search.PhoneStatusFilter != kit.PhoneFilterSettled {
		families = s.mergePhoneSessionFamilies(args.recents, args.working, args.scheduled, args.older)
		families = s.KeepActiveSidebarRecentFamilies(activeSessionID, families)
		compact = false
		keyPrefix = "phone-sess-"
	}

	if len(families) == 0 {
		s.renderPhoneSessionEmptyState(c, base, args, curY)
		return
	}
	rowsTopY := curY
	ui.Column(c.Key("sidebar-phone-session-rows")).Gap(rowGap).MinWidth(0).Shrink(0).Children(func() {
		s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{
			t:               base.t,
			p:               base.p,
			m:               base.m,
			tx:              base.tx,
			families:        families,
			activeSessionID: activeSessionID,
			keyPrefix:       keyPrefix,
			compact:         compact,
			trackRecentPos:  !compact,
			previews:        base.previews,
			scrollY:         base.scrollY,
			viewH:           base.viewH,
			rowsTopY:        rowsTopY,
			rowGap:          rowGap,
			drag:            base.drag,
		})
	})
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

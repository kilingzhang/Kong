package sidebar

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (s *Controller) RenderBody(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, topPadding float32) {
	tx := s.h.Tx(c)
	tones := kit.AgentChatTones(s.h.Material(), t, p)
	sideTones := kit.AgentSidebarTextTones(t, p)
	activeSessionID := s.h.ActiveSidebarSessionID()

	s.shelves.HoveredSessionID = ""
	s.shelves.HoveredProjectID = ""

	phoneRoot := s.h.UsesPhoneSessionRoot()
	searching := strings.TrimSpace(*s.searchQuery) != ""
	hasProjects := s.h.HasRemoteHosts() || len(s.h.IndexProjects()) > 0
	// On phone outside active search, keep Search + Filter glass capsules inside
	// the scroll list so Pull-to-Refresh rubber-bands the whole surface cleanly
	// under the top bar and card shadows never clip at side gutters.
	scrollPhoneChrome := phoneRoot && !searching && hasProjects
	bodyPadLeft, bodyPadRight, bodyPadBottom := float32(8), float32(8), float32(6)
	bodyGap := float32(2)
	listGap := float32(1)
	if phoneRoot {
		vp := s.h.Viewport()
		bodyPadLeft = 14 + vp.SafeLeft
		bodyPadRight = 14 + vp.SafeRight
		bodyPadBottom = 0
		bodyGap = 8
		listGap = 6
	}
	outerPadL, outerPadR := bodyPadLeft, bodyPadRight
	if scrollPhoneChrome {
		outerPadL, outerPadR = 0, 0
	}
	ui.Column(c).Grow(1).MinHeight(0).MinWidth(0).Padding(topPadding, outerPadR, bodyPadBottom, outerPadL).Gap(bodyGap).Children(func() {
		if !scrollPhoneChrome {
			s.renderAgentSidebarHeader(c, t, p, m, tx)
			s.renderMobileStatusFilterPills(c, t, p, tx)
		}

		if !hasProjects {
			// The assistant needs no project, so its row shows on a fresh
			// install too.
			if rows, ok := s.botRowsForList(); ok {
				s.renderBotsSection(c, sidebarSectionArgs{
					t: t, p: p, sideTones: sideTones, m: m, tx: tx, activeSessionID: activeSessionID,
				}, rows)
			}
			ui.Column(c.Key("sidebar-no-projects")).Grow(1).Padding(6, 10).Children(func() {
				ui.Text(c, tx.AgentNoProjectsHint()).FontSize(max(12, m.FontSize-1)).TextColor(sideTones.Section)
			})
			if !s.h.PhoneBottomDockActive() {
				s.renderSidebarWorkbenchStrip(c, t, p, m, tx)
				s.renderSidebarRemoteDesktopStrip(c, t, p, m, tx)
				s.renderAgentSidebarFooter(c, t, p, tones, tx)
			}
			return
		}

		if searching {
			s.renderAgentSidebarSearchResults(c, t, p, m, tx, activeSessionID)
			if !s.h.PhoneBottomDockActive() {
				s.renderSidebarWorkbenchStrip(c, t, p, m, tx)
				s.renderSidebarRemoteDesktopStrip(c, t, p, m, tx)
				s.renderAgentSidebarFooter(c, t, p, tones, tx)
			}
			return
		}

		if s.shelves.LastAutoExpandedChildID != "" && s.shelves.LastAutoExpandedChildID != activeSessionID {
			s.shelves.LastAutoExpandedChildID = ""
		}
		working, pinned, recents, scheduled, older, settled, _ := s.FamilyBuckets(c.Now())
		// Phone status filters list running and older threads in the open,
		// so only the full list moves the open thread out of a folded drawer.
		statusFiltered := phoneRoot && s.search.PhoneStatusFilter != kit.PhoneFilterAll
		if !statusFiltered {
			working, recents, older = s.KeepActiveFamilyOutOfFoldedDrawers(activeSessionID, working, recents, older)
		}
		recents = s.KeepActiveSidebarRecentFamilies(activeSessionID, recents)
		if !phoneRoot {
			s.renderDesktopTriageBar(c, t, p, m, tx, s.computeDesktopTriageCounts(working, pinned, recents, scheduled))
		}
		if statusFiltered {
			pinned, recents, working, scheduled, older, settled = s.cachedFilteredPhoneBuckets(
				s.search.PhoneStatusFilter, c.Now(), activeSessionID, recents,
			)
		}
		drag := sidebarDragFrame{isDraggingAny: s.shelves.Drag.SessionID != ""}
		s.renderSidebarListBody(c, sidebarListBodyArgs{
			t: t, p: p, m: m, tx: tx, sideTones: sideTones,
			activeSessionID: activeSessionID, phoneRoot: phoneRoot,
			scrollPhoneChrome: scrollPhoneChrome, topPadding: topPadding,
			bodyPadLeft: bodyPadLeft, bodyPadRight: bodyPadRight,
			bodyGap: bodyGap, listGap: listGap,
			working: working, pinned: pinned, recents: recents,
			scheduled: scheduled, older: older, settled: settled,
			drag: &drag,
		})
		if !s.h.PhoneBottomDockActive() {
			s.renderSidebarWorkbenchStrip(c, t, p, m, tx)
			s.renderSidebarRemoteDesktopStrip(c, t, p, m, tx)
			s.renderAgentSidebarFooter(c, t, p, tones, tx)
		}
	})
}

func (s *Controller) renderAgentSidebarSessionLists(c *ui.Context, args sidebarSessionListsArgs) {
	if s.h.UsesPhoneSessionRoot() {
		s.renderPhoneSessionLists(c, args)
		return
	}
	s.renderDesktopSessionLists(c, args)
}

func (s *Controller) renderDesktopSessionLists(c *ui.Context, args sidebarSessionListsArgs) {
	if s.shelves.Triage.GroupMode == SidebarGroupByProject {
		s.renderDesktopProjectGroupedLists(c, args)
		return
	}
	baseSec := args.baseSec
	m, activeSessionID, listGap := baseSec.m, baseSec.activeSessionID, args.listGap

	switch s.shelves.Triage.Filter {
	case DesktopFilterAttention:
		attention := s.desktopAttentionFamilies(args.working, args.pinned, args.recents, args.scheduled)
		if len(attention) == 0 {
			s.renderDesktopFilterEmptyState(c, baseSec)
			return
		}
		sec := baseSec
		sec.families = attention
		s.renderAgentAttentionShelf(c, sec)
		return
	case DesktopFilterRunning:
		running := s.desktopRunningFamilies(args.working, args.pinned, args.recents, args.scheduled)
		if len(running) == 0 {
			s.renderDesktopFilterEmptyState(c, baseSec)
			return
		}
		sec := baseSec
		sec.families = running
		s.renderDesktopRunningShelf(c, sec, "sidebar-running-filtered")
		return
	}

	if s.isHideIdle() {
		attention, recentlyRead, running := s.desktopFocusedBuckets(c.Now(), args.working, args.pinned, args.recents, args.scheduled, args.older)
		if len(attention) == 0 && len(recentlyRead) == 0 && len(running) == 0 {
			s.renderDesktopFilterEmptyState(c, baseSec)
			return
		}
		curY := baseSec.sectionY
		hdrH := s.sidebarShelfHeaderHeight()
		const shelfGap = float32(2)
		if len(attention) > 0 {
			sec := baseSec
			sec.families, sec.sectionY = attention, curY
			s.renderAgentAttentionShelf(c, sec)
			curY += hdrH + shelfGap + s.sectionFamiliesHeight(c, m, false, attention, shelfGap, activeSessionID) + listGap
		}
		if len(recentlyRead) > 0 {
			sec := baseSec
			sec.families, sec.sectionY = recentlyRead, curY
			s.renderAgentRecentsShelf(c, sec)
			curY += hdrH + shelfGap + s.sectionFamiliesHeight(c, m, false, recentlyRead, shelfGap, activeSessionID) + listGap
		}
		if len(running) > 0 {
			sec := baseSec
			sec.families, sec.sectionY = running, curY
			s.renderDesktopRunningShelf(c, sec, "sidebar-working-focused")
		}
		return
	}

	curY := baseSec.sectionY
	hdrH := s.sidebarShelfHeaderHeight()
	drawerHdrH := s.h.TouchControlSize(c, RowHeight)
	const shelfGap = float32(2)

	if len(args.pinned) > 0 {
		sec := baseSec
		sec.families, sec.sectionY = args.pinned, curY
		s.renderAgentDesktopPinnedDrawer(c, sec)
		curY += 4 + drawerHdrH + listGap
		if s.isPinnedDrawerExpanded() {
			curY += 1 + s.sectionFamiliesHeight(c, m, false, args.pinned, 2, activeSessionID)
		}
	}
	recSec := baseSec
	recSec.families, recSec.sectionY = args.recents, curY
	recSec.showEmptyHint = len(args.pinned)+len(args.working)+len(args.scheduled)+len(args.older)+len(args.settled) == 0
	s.renderAgentRecentsShelf(c, recSec)
	if len(args.recents) > 0 {
		curY += hdrH + shelfGap + s.sectionFamiliesHeight(c, m, false, args.recents, shelfGap, activeSessionID) + listGap
	}
	ui.Spacer(c)
	s.renderDesktopBottomDrawers(c, baseSec, desktopBottomDrawersSpec{
		curY:      curY,
		working:   args.working,
		scheduled: args.scheduled,
		older:     args.older,
		settled:   args.settled,
		listGap:   listGap,
	})
}

type desktopBottomDrawersSpec struct {
	curY      float32
	working   []SessionFamily
	scheduled []SessionFamily
	older     []SessionFamily
	settled   []SessionFamily
	listGap   float32
}

func (s *Controller) renderDesktopBottomDrawers(
	c *ui.Context,
	baseSec sidebarSectionArgs,
	spec desktopBottomDrawersSpec,
) {
	m, activeSessionID := baseSec.m, baseSec.activeSessionID
	curY, listGap := spec.curY, spec.listGap
	drawerHdrH := s.h.TouchControlSize(c, RowHeight)
	if len(spec.working) > 0 {
		sec := baseSec
		sec.families, sec.sectionY = spec.working, curY
		s.renderAgentWorkingDrawer(c, sec)
		curY += 4 + drawerHdrH + listGap
		if s.shelves.WorkingExpanded {
			curY += 1 + s.sectionFamiliesHeight(c, m, false, spec.working, 2, activeSessionID)
		}
	} else {
		s.shelves.WorkingExpanded = false
	}
	if len(spec.scheduled) > 0 {
		sec := baseSec
		sec.families, sec.sectionY = spec.scheduled, curY
		s.renderAgentScheduledDrawer(c, sec)
		curY += 4 + drawerHdrH + listGap
		if s.shelves.ScheduledExpanded {
			curY += 1 + s.sectionFamiliesHeight(c, m, false, spec.scheduled, 2, activeSessionID)
		}
	} else {
		s.shelves.ScheduledExpanded = false
	}
	if len(spec.older) > 0 {
		sec := baseSec
		sec.families, sec.sectionY = spec.older, curY
		s.renderAgentOlderDrawer(c, sec)
		curY += 4 + drawerHdrH + listGap
		if s.shelves.OlderExpanded {
			curY += 1 + s.sectionFamiliesHeight(c, m, false, spec.older, 2, activeSessionID)
		}
	} else {
		s.shelves.OlderExpanded = false
	}
	if len(spec.settled) > 0 || s.shelves.SettledExpanded {
		sec := baseSec
		sec.families, sec.sectionY = spec.settled, curY
		s.renderAgentSettledDrawer(c, sec)
	}
}

type sidebarSessionListsArgs struct {
	baseSec   sidebarSectionArgs
	pinned    []SessionFamily
	recents   []SessionFamily
	working   []SessionFamily
	scheduled []SessionFamily
	older     []SessionFamily
	settled   []SessionFamily
	listGap   float32
}

func (s *Controller) sidebarSessionRowHeight(c *ui.Context, m kit.UIMetrics, compact bool) float32 {
	if compact {
		return s.sidebarSessionRowHeightForDensity(c, m, rowDensityCompactSettled)
	}
	return s.sidebarSessionRowHeightForDensity(c, m, s.activeRowDensity())
}

func (s *Controller) sidebarSessionRowHeightForDensity(c *ui.Context, m kit.UIMetrics, density sidebarRowDensity) float32 {
	phoneRoot := s.h.UsesPhoneSessionRoot()
	switch density {
	case rowDensityCompactSettled:
		h := agentSettledRowHeight(c, m)
		if phoneRoot {
			h = max(48, h)
		}
		return h
	case rowDensityCompact:
		if phoneRoot {
			return max(58, m.FontSize*2+28)
		}
		return kit.WorkspaceControlSize(c, max(28, m.FontSize+15))
	default:
		if phoneRoot {
			return max(58, m.FontSize*2+28)
		}
		return SessionCardHeight(m)
	}
}

func (s *Controller) sidebarShelfHeaderHeight() float32 {
	if s.h.UsesPhoneSessionRoot() {
		return 28
	}
	return 20
}

func (s *Controller) BucketsSignature() uint64 {
	var h uint64 = 14695981039346656037
	mix := func(v uint64) {
		h ^= v
		h *= 1099511628211
	}
	mixStrFast := func(str string) {
		n := len(str)
		mix(uint64(n))
		if n == 0 {
			return
		}
		mix(uint64(str[0]) | (uint64(str[n-1]) << 8) | (uint64(str[n>>1]) << 16))
	}
	mix(uint64(s.h.IndexRevision()))
	mix(uint64(s.h.IndexMutationSeq()))
	mix(uint64(s.h.GatewayStateRev()))
	mix(uint64(s.h.PendingRequestsRev()))
	mix(s.h.GitBranchCacheRev())
	mix(uint64(len(s.h.IndexSessions())))
	mix(uint64(len(s.search.ProjectFilterIDs)))
	mix(uint64(len(s.search.MachineFilterIDs)))
	// Order-independent hash for projectFilterIDs and machineFilterIDs maps.
	var filterXOR uint64
	for pid := range s.search.ProjectFilterIDs {
		var ph uint64 = 14695981039346656037
		for i := 0; i < len(pid); i++ {
			ph ^= uint64(pid[i])
			ph *= 1099511628211
		}
		filterXOR ^= ph
	}
	mix(filterXOR)
	var machineXOR uint64
	for sid := range s.search.MachineFilterIDs {
		var sh uint64 = 14695981039346656037
		for i := 0; i < len(sid); i++ {
			sh ^= uint64(sid[i])
			sh *= 1099511628211
		}
		machineXOR ^= sh
	}
	mix(machineXOR)
	groups := s.h.SidebarSessionGroups()
	mix(uint64(len(groups)))
	var groupsXOR uint64
	for k, v := range groups {
		var gh uint64 = 14695981039346656037
		for i := 0; i < len(k); i++ {
			gh ^= uint64(k[i])
			gh *= 1099511628211
		}
		gh ^= 0xff
		gh *= 1099511628211
		for i := 0; i < len(v); i++ {
			gh ^= uint64(v[i])
			gh *= 1099511628211
		}
		groupsXOR ^= gh
	}
	mix(groupsXOR)
	mix(s.h.ConfirmedOfflineRemoteHostsHash())
	sessions := s.h.IndexSessions()
	for i := range sessions {
		sess := &sessions[i]
		mixStrFast(sess.ID)
		mixStrFast(sess.ProjectID)
		mixStrFast(sess.Status)
		mixStrFast(sess.Title)
		mixStrFast(sess.Branch)
		mixStrFast(sess.WorktreePath)
		mixStrFast(sess.PinOrderKey)
		mixStrFast(sess.ScheduledTaskID)
		mixStrFast(sess.Lineage.Kind)
		mixStrFast(sess.Lineage.ParentSessionID)
		mixStrFast(sess.Lineage.ForkedFromID)
		mixStrFast(sess.Lineage.SpawnedBySessionID)
		mixStrFast(sess.Lineage.WakeParentSessionID)
		mix(uint64(sess.UpdatedAt))
		mix(uint64(sess.CreatedAt))
		mix(uint64(sess.PendingCount))
		mix(uint64(sess.PendingApprovalCount))
		mix(uint64(sess.BackgroundTaskCount))
		mix(uint64(sess.BackgroundTaskStalledSinceMs))
		var flags uint64
		if sess.HasUnread {
			flags |= 1
		}
		if sess.BackgroundWakeupPending {
			flags |= 2
		}
		if sess.PinnedAt != nil {
			flags |= 4
			mix(uint64(*sess.PinnedAt))
		}
		if sess.TitlePending {
			flags |= 8
		}
		if sess.SettledAt != nil {
			flags |= 16
			mix(uint64(*sess.SettledAt))
		}
		if sess.IsHiddenChild() || sess.IsBotChat() {
			flags |= 32
		}
		if sess.TurnStartedAt != nil {
			flags |= 64
			mix(uint64(*sess.TurnStartedAt))
		}
		if sess.TurnStall != nil {
			flags |= 128
			mixStrFast(sess.TurnStall.Kind)
			mix(uint64(sess.TurnStall.SinceMs))
			mix(uint64(sess.TurnStall.ProcessPID))
			mix(uint64(int(sess.TurnStall.CPUPercent)))
			mixStrFast(sess.TurnStall.Command)
		}
		if sess.TopPending != nil {
			mixStrFast(string(sess.TopPending.Kind))
			mixStrFast(string(sess.TopPending.RiskLevel))
			if sess.TopPending.CanQuickApprove {
				flags |= 256
			}
		}
		if sess.LastReadAt != nil {
			flags |= 1024
			mix(uint64(*sess.LastReadAt))
		}
		if sess.Triage != nil {
			if sess.Triage.PlanReady {
				flags |= 512
			}
		}
		mix(flags)
	}
	return h
}

func (s *Controller) cachedFilteredPhoneBuckets(
	filter kit.PhoneSessionFilter,
	now time.Time,
	activeSessionID string,
	recents []SessionFamily,
) ([]SessionFamily, []SessionFamily, []SessionFamily, []SessionFamily, []SessionFamily, []SessionFamily) {
	cache := &s.shelves.SidebarBucketsCache
	sig := cache.Sig ^ (uint64(now.Unix()/60) * 1099511628211)
	sig ^= uint64(s.shelves.SidebarRecentPosition+1) * 1099511628211
	for i := 0; i < len(activeSessionID); i++ {
		sig ^= uint64(activeSessionID[i])
		sig *= 1099511628211
	}
	if cache.FilteredSig == sig && cache.FilterKind == filter {
		return cache.FiltPinned, cache.FiltRecents, cache.FiltWorking, cache.FiltScheduled, cache.FiltOlder, cache.FiltSettled
	}
	fp, fr, fw, fsc, fo, fst := s.filterPhoneSessionBuckets(
		filter, cache.PinnedFamilies, recents, cache.WorkingFamilies, cache.ScheduledFamilies, cache.OlderFamilies, cache.SettledFamilies,
	)
	cache.FilteredSig = sig
	cache.FilterKind = filter
	cache.FiltPinned = fp
	cache.FiltRecents = fr
	cache.FiltWorking = fw
	cache.FiltScheduled = fsc
	cache.FiltOlder = fo
	cache.FiltSettled = fst
	return fp, fr, fw, fsc, fo, fst
}

// FamilyBuckets returns cached sidebar shelf buckets grouped into parent-child families.
func (s *Controller) FamilyBuckets(now time.Time) (working, pinned, recents, scheduled, older, settled []SessionFamily, anyRunning bool) {
	sig := s.BucketsSignature()
	ageMin := now.Unix() / 60
	cache := &s.shelves.SidebarBucketsCache
	if cache.Valid && cache.Sig == sig {
		if cache.AgeMinute != ageMin {
			cache.RecentsFamilies, cache.OlderFamilies = s.SplitRecentsFamiliesByAge(now, cache.RecentsAllFamilies)
			cache.Recents = flattenFamilies(cache.RecentsFamilies)
			cache.Older = flattenFamilies(cache.OlderFamilies)
			cache.AgeMinute = ageMin
		}
		return cache.WorkingFamilies, cache.PinnedFamilies, cache.RecentsFamilies, cache.ScheduledFamilies, cache.OlderFamilies, cache.SettledFamilies, cache.AnyRunning
	}
	working, pinned, recentsAll, scheduled, settled, anyRunning := s.ShelfFamilyBucketsFull()
	recents, older = s.SplitRecentsFamiliesByAge(now, recentsAll)
	*cache = BucketsCacheState{
		Valid:              true,
		Sig:                sig,
		AgeMinute:          ageMin,
		Working:            flattenFamilies(working),
		Pinned:             flattenFamilies(pinned),
		Recents:            flattenFamilies(recents),
		Scheduled:          flattenFamilies(scheduled),
		Older:              flattenFamilies(older),
		Settled:            flattenFamilies(settled),
		WorkingFamilies:    working,
		PinnedFamilies:     pinned,
		RecentsAllFamilies: recentsAll,
		RecentsFamilies:    recents,
		ScheduledFamilies:  scheduled,
		OlderFamilies:      older,
		SettledFamilies:    settled,
		AnyRunning:         anyRunning,
	}
	return working, pinned, recents, scheduled, older, settled, anyRunning
}

// Buckets returns flattened cached sidebar session buckets.
func (s *Controller) Buckets(now time.Time) (working, pinned, recents, scheduled, older, settled []agentproto.Session, anyRunning bool) {
	_, _, _, _, _, _, anyRunning = s.FamilyBuckets(now)
	cache := &s.shelves.SidebarBucketsCache
	return cache.Working, cache.Pinned, cache.Recents, cache.Scheduled, cache.Older, cache.Settled, anyRunning
}

type sidebarListBodyArgs struct {
	t                 *ui.Theme
	p                 kit.Palette
	m                 kit.UIMetrics
	tx                locales.Messages
	sideTones         kit.AgentSidebarTones
	activeSessionID   string
	phoneRoot         bool
	scrollPhoneChrome bool
	topPadding        float32
	bodyPadLeft       float32
	bodyPadRight      float32
	bodyGap           float32
	listGap           float32
	working           []SessionFamily
	pinned            []SessionFamily
	recents           []SessionFamily
	scheduled         []SessionFamily
	older             []SessionFamily
	settled           []SessionFamily
	drag              *sidebarDragFrame
}

// renderSidebarListBody builds the scrollable session list and reconciles drag state.
func (s *Controller) renderSidebarListBody(c *ui.Context, a sidebarListBodyArgs) {
	t, p, m, tx := a.t, a.p, a.m, a.tx
	sideTones, activeSessionID := a.sideTones, a.activeSessionID
	phoneRoot, scrollPhoneChrome := a.phoneRoot, a.scrollPhoneChrome
	topPadding := a.topPadding
	bodyPadLeft, bodyPadRight, bodyGap, listGap := a.bodyPadLeft, a.bodyPadRight, a.bodyGap, a.listGap
	working, pinned, recents, scheduled, older, settled := a.working, a.pinned, a.recents, a.scheduled, a.older, a.settled
	dragFrame := *a.drag
	listWrap := ui.Box(c.Key("sidebar-projects-wrap")).Grow(1).MinHeight(0).MinWidth(0)
	s.attachSidebarListDetachTarget(c, listWrap, &dragFrame)
	listWrap.Children(func() {
		list := agentSidebarScroll(c, "sidebar-projects-scroll", &s.shelves.SidebarListScroll)
		previews := sidebarPreviewRequests{}
		previews.ensureFrame(s, c, t, p)
		scrollGate := false
		if s.h.UseTouchUI(c) {
			scrollGate = s.mobileSwipeScrollGateActive(c, kit.MobileSwipeListStateFor(c))
			previews.initSwipeGate(scrollGate)
		}
		if s.h.UseTouchUI(c) {
			// A refresh indicator pinned to the viewport would draw over
			// rows the list scrolls under it. Release the hold once the
			// list leaves the top; the fetch continues in the background.
			if s.shelves.SidebarRefresh.Refreshing && s.shelves.SidebarListScroll.Y > 1 {
				s.shelves.SidebarRefresh.Refreshing = false
			}
			if list.PullToRefresh(&s.shelves.SidebarRefresh) {
				s.h.TriggerSidebarPullRefresh()
			}
		}
		lastSidebarH := ui.Local(c.Root(), "sidebar-last-viewport-h", func() float32 { return 0 })
		viewportH := list.LayoutBounds().H
		if viewportH > 0 {
			*lastSidebarH = viewportH
		} else if *lastSidebarH > 0 {
			viewportH = *lastSidebarH
		} else if _, winH := c.Size(); winH > topPadding+110 {
			hdrOffset := float32(110)
			if phoneRoot {
				hdrOffset = 148
				if s.h.PhoneBottomDockActive() {
					hdrOffset += kit.PhoneTopSafeInset(s.h.Viewport(), s.h.IsDesktopPlatform())
				}
			}
			if winH > topPadding+hdrOffset {
				viewportH = winH - topPadding - hdrOffset
			}
		}
		scrollY := s.shelves.SidebarListScroll.Y
		listPadBottom := float32(0)
		if kit.UsesTouchControls(c) {
			listPadBottom = 10
		}
		if s.h.PhoneBottomDockActive() {
			hwBottom, kbOpen := kit.PhoneBottomInsets(c, s.h.Viewport())
			listPadBottom = kit.PhoneDockScrollPadBottom(s.h.Viewport(), hwBottom, kbOpen)
		}
		list.Children(func() {
			innerPadT, innerPadR, innerPadL := float32(0), float32(0), float32(0)
			if scrollPhoneChrome {
				innerPadT, innerPadR, innerPadL = 4, bodyPadRight, bodyPadLeft
			}
			ui.Column(c.Key("sidebar-scroll-inner")).MinHeight(viewportH).MinWidth(0).
				Padding(innerPadT, innerPadR, listPadBottom, innerPadL).Gap(bodyGap).Shrink(0).Children(func() {
				if scrollPhoneChrome {
					s.renderAgentSidebarHeader(c, t, p, m, tx)
					s.renderMobileStatusFilterPills(c, t, p, tx)
				}
				// The list column carries the viewport min height so its
				// trailing Spacer still pins the bottom drawers to the bottom.
				// With in-scroll phone chrome the chrome takes that space.
				listMinH := viewportH
				if scrollPhoneChrome {
					listMinH = max(0, viewportH-102)
				}
				listCol := ui.Column(c.Key("sidebar-session-lists")).MinHeight(listMinH).MinWidth(0).Gap(listGap).Shrink(0)
				if phoneRoot && !kit.MotionDisabled(s.h.Motion(), c) && !c.Instant() {
					prevFilter := ui.Local(c.Root(), "phone-status-filter-prev", func() kit.PhoneSessionFilter {
						return s.search.PhoneStatusFilter
					})
					if *prevFilter != s.search.PhoneStatusFilter {
						*prevFilter = s.search.PhoneStatusFilter
						listCol.Jump("phone-filter-fade", 0)
					}
					fp := listCol.AnimateTo("phone-filter-fade", 1, kit.MotionMicroAnim(kit.MotionContextMode(c)))
					if fp < 0.995 {
						listCol.Opacity(0.18+0.82*fp).Translate(0, (1-fp)*6)
					}
				}
				listCol.Children(func() {
					sectionStartY := float32(0)
					if scrollPhoneChrome {
						// 44pt search + 8pt gap + 38pt filter track + 8pt gap + 4pt top pad
						sectionStartY = 102
					}
					baseSec := sidebarSectionArgs{
						t: t, p: p, sideTones: sideTones, m: m, tx: tx,
						activeSessionID: activeSessionID, previews: &previews,
						scrollY: scrollY, viewH: viewportH, sectionY: sectionStartY, drag: &dragFrame,
					}
					if rows, ok := s.botRowsForList(); ok {
						s.renderBotsSection(c, baseSec, rows)
						baseSec.sectionY += s.botsSectionHeight(c, m, rows) + listGap
					}
					s.renderAgentSidebarSessionLists(c, sidebarSessionListsArgs{
						baseSec:   baseSec,
						pinned:    pinned,
						recents:   recents,
						working:   working,
						scheduled: scheduled,
						older:     older,
						settled:   settled,
						listGap:   listGap,
					})
				})
			})
		})
		if phoneRoot {
			pageBg := kit.PhonePageCanvas(t.Dark, p)
			if scrollY > 0.5 {
				edgeAlpha := min(float32(1), scrollY/18)
				kit.RenderMobileTopScrollEdgeOpacity(c, "sidebar-top-edge", pageBg, 28, edgeAlpha, s.h.IsDesktopPlatform(), s.h.Material() == 0)
			}
			if s.h.PhoneBottomDockActive() {
				hwBottom, kbOpen := kit.PhoneBottomInsets(c, s.h.Viewport())
				if !kbOpen {
					dockFadeH := kit.PhoneDockBottomOffset(s.h.Viewport(), hwBottom) + kit.PhoneDockHeightFor(s.h.Viewport())*0.65
					kit.RenderMobileBottomScrollEdge(c, "sidebar-bottom-edge", pageBg, dockFadeH, s.h.IsDesktopPlatform(), s.h.Material() == 0)
				}
			}
		}
		previews.flushTimer(c)
		if !dragFrame.isDraggingAny && dragFrame.activeSessionID == "" {
			s.renderAgentSidebarHoverCard(c, t, p, tx, previews.hover)
		} else {
			s.shelves.HoverCard = SidebarHoverCardState{}
		}
		s.renderSidebarDetachDropZone(c, t, p, m, tx, &dragFrame)
	})
	s.reconcileSidebarDragState(c, &dragFrame)
}

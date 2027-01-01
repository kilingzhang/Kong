package sidebar

import (
	"cmp"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (s *Controller) RenderBody(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, topPadding float32) {
	tx := s.h.Tx(c)
	sideTones := kit.AgentSidebarTextTones(t, p)
	openID := s.h.ActiveSidebarSessionID()
	// The row that has the open chat shows as the open one.
	activeSessionID := cmp.Or(s.h.SessionRows().Row(openID), openID)

	s.shelves.HoveredSessionID = ""
	s.shelves.HoveredProjectID = ""

	if s.h.UsesPhoneSessionRoot() {
		s.renderPhoneBody(c, t, p, tx)
		return
	}
	const bodyGap, listGap = float32(2), float32(1)
	ui.Column(c).Grow(1).MinHeight(0).MinWidth(0).Padding(topPadding, 8, 6, 8).Gap(bodyGap).Children(func() {
		s.renderAgentSidebarHeader(c, t, p, tx)

		if s.h.HasRemoteHosts() || len(s.h.IndexProjects()) > 0 {
			if s.searching() {
				s.renderAgentSidebarSearchResults(c, t, p, tx, openID)
			} else {
				if s.shelves.LastAutoExpandedChildID != "" && s.shelves.LastAutoExpandedChildID != activeSessionID {
					s.shelves.LastAutoExpandedChildID = ""
				}
				working, pinned, recents, scheduled, older, settled, _ := s.FamilyBuckets(c.Now())
				working, recents, older = s.KeepActiveFamilyOutOfFoldedDrawers(activeSessionID, working, recents, older)
				recents = s.KeepActiveSidebarRecentFamilies(activeSessionID, recents)
				s.renderDesktopTriageBar(c, t, p, tx, s.computeDesktopTriageCounts(working, pinned, recents, scheduled))
				s.renderSidebarListBody(c, sidebarListBodyArgs{
					t: t, p: p, tx: tx, sideTones: sideTones, activeSessionID: activeSessionID,
					topPadding: topPadding, bodyGap: bodyGap, listGap: listGap,
					working: working, pinned: pinned, recents: recents, scheduled: scheduled, older: older, settled: settled,
					drag: &sidebarDragFrame{isDraggingAny: s.shelves.Drag.SessionID != ""},
				})
			}
		} else {
			ui.Column(c.Key("sidebar-no-projects")).Grow(1).Padding(6, 10).Children(func() {
				ui.Text(c, tx.AgentNoProjectsHint()).FontSize(kit.FontLabel).TextColor(sideTones.Section)
			})
		}
		s.renderSidebarWorkbenchStrip(c, t, p, tx)
		s.renderSidebarRemoteDesktopStrip(c, t, p, tx)
	})
}

func (s *Controller) renderDesktopSessionLists(c *ui.Context, args sidebarSessionListsArgs) {
	if s.shelves.Triage.GroupMode == SidebarGroupByProject {
		s.renderDesktopProjectGroupedLists(c, args)
		return
	}
	baseSec := args.baseSec
	activeSessionID, listGap := baseSec.activeSessionID, args.listGap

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
		attention, recentlyRead, running := s.focusedBuckets(c.Now(), nil, args.working, args.pinned, args.recents, args.scheduled, args.older)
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
			curY += hdrH + shelfGap + s.sectionFamiliesHeight(c, false, attention, shelfGap, activeSessionID) + listGap
		}
		if len(recentlyRead) > 0 {
			sec := baseSec
			sec.families, sec.sectionY = recentlyRead, curY
			s.renderAgentRecentsShelf(c, sec)
			curY += hdrH + shelfGap + s.sectionFamiliesHeight(c, false, recentlyRead, shelfGap, activeSessionID) + listGap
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
			curY += 1 + s.sectionFamiliesHeight(c, false, args.pinned, 2, activeSessionID)
		}
	}
	recSec := baseSec
	recSec.families, recSec.sectionY = args.recents, curY
	recSec.showEmptyHint = len(args.pinned)+len(args.working)+len(args.scheduled)+len(args.older)+len(args.settled) == 0
	s.renderAgentRecentsShelf(c, recSec)
	if len(args.recents) > 0 {
		curY += hdrH + shelfGap + s.sectionFamiliesHeight(c, false, args.recents, shelfGap, activeSessionID) + listGap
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
	activeSessionID := baseSec.activeSessionID
	curY, listGap := spec.curY, spec.listGap
	drawerHdrH := s.h.TouchControlSize(c, RowHeight)
	if len(spec.working) > 0 {
		sec := baseSec
		sec.families, sec.sectionY = spec.working, curY
		s.renderAgentWorkingDrawer(c, sec)
		curY += 4 + drawerHdrH + listGap
		if s.shelves.WorkingExpanded {
			curY += 1 + s.sectionFamiliesHeight(c, false, spec.working, 2, activeSessionID)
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
			curY += 1 + s.sectionFamiliesHeight(c, false, spec.scheduled, 2, activeSessionID)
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
			curY += 1 + s.sectionFamiliesHeight(c, false, spec.older, 2, activeSessionID)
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

func (s *Controller) sidebarSessionRowHeight(c *ui.Context, compact bool) float32 {
	if compact {
		return s.sidebarSessionRowHeightForDensity(c, rowDensityCompactSettled)
	}
	return s.sidebarSessionRowHeightForDensity(c, s.activeRowDensity())
}

func (s *Controller) sidebarSessionRowHeightForDensity(c *ui.Context, density sidebarRowDensity) float32 {
	phoneRoot := s.h.UsesPhoneSessionRoot()
	switch density {
	case rowDensityCompactSettled:
		h := agentSettledRowHeight(c)
		if phoneRoot {
			h = max(48, h)
		}
		return h
	case rowDensityCompact:
		if phoneRoot {
			return 58
		}
		return kit.WorkspaceControlSize(c, 28)
	default:
		if phoneRoot {
			return 58
		}
		return SessionCardHeight()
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
	mix(s.h.RoomsRev())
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
		mixStrFast(sess.BotID)
		mixStrFast(sess.FlowSteps)
		if seat := sess.Schedulers.Flow; seat != nil {
			mixStrFast(seat.Flow)
			mixStrFast(seat.Schedule)
		}
		if m := sess.ProviderSubagent; m != nil {
			mixStrFast(m.Status)
		}
		mixStrFast(sess.Lineage.Kind)
		mixStrFast(sess.Lineage.ParentSessionID)
		mixStrFast(sess.Lineage.ForkedFromID)
		mixStrFast(sess.Lineage.SpawnedBySessionID)
		mixStrFast(sess.Lineage.WakeParentSessionID)
		mix(uint64(sess.UpdatedAt))
		mix(uint64(sess.CreatedAt))
		mix(uint64(sess.PendingCount))
		mix(uint64(sess.PendingApprovalCount))
		mix(uint64(sess.FlowsWaiting))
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
		if sess.IsHiddenChild() {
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
		if sess.ShowInSessions {
			flags |= 2048
		}
		if sess.Lineage.ReportsBack {
			flags |= 4096
		}
		mix(flags)
	}
	return h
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
	t               *ui.Theme
	p               kit.Palette
	tx              locales.Messages
	sideTones       kit.AgentSidebarTones
	activeSessionID string
	topPadding      float32
	bodyGap         float32
	listGap         float32
	working         []SessionFamily
	pinned          []SessionFamily
	recents         []SessionFamily
	scheduled       []SessionFamily
	older           []SessionFamily
	settled         []SessionFamily
	drag            *sidebarDragFrame
}

// renderSidebarListBody builds the scrollable session list and reconciles drag state.
func (s *Controller) renderSidebarListBody(c *ui.Context, a sidebarListBodyArgs) {
	t, p, tx := a.t, a.p, a.tx
	sideTones, activeSessionID := a.sideTones, a.activeSessionID
	topPadding := a.topPadding
	bodyGap, listGap := a.bodyGap, a.listGap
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
			viewportH = winH - topPadding - 110
		}
		scrollY := s.shelves.SidebarListScroll.Y
		listPadBottom := float32(0)
		if kit.UsesTouchControls(c) {
			listPadBottom = 10
		}
		list.Children(func() {
			ui.Column(c.Key("sidebar-scroll-inner")).MinHeight(viewportH).MinWidth(0).
				Padding(0, 0, listPadBottom, 0).Gap(bodyGap).Shrink(0).Children(func() {
				// The list column carries the viewport min height so its
				// trailing Spacer still pins the bottom drawers to the bottom.
				listCol := ui.Column(c.Key("sidebar-session-lists")).MinHeight(viewportH).MinWidth(0).Gap(listGap).Shrink(0)
				listCol.Children(func() {
					baseSec := sidebarSectionArgs{
						t: t, p: p, sideTones: sideTones, tx: tx,
						activeSessionID: activeSessionID, previews: &previews,
						scrollY: scrollY, viewH: viewportH, drag: &dragFrame,
					}
					s.renderDesktopSessionLists(c, sidebarSessionListsArgs{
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
		previews.flushTimer(c)
		if !dragFrame.isDraggingAny && dragFrame.activeSessionID == "" {
			s.renderAgentSidebarHoverCard(c, t, p, tx, previews.hover)
		} else {
			s.shelves.HoverCard = SidebarHoverCardState{}
		}
		s.renderSidebarDetachDropZone(c, t, p, tx, &dragFrame)
	})
	s.reconcileSidebarDragState(c, &dragFrame)
}

package sidebar

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// SessionFamily aliases agentproto.SessionFamily for sidebar callers.
type SessionFamily = agentproto.SessionFamily

// FamilyStatusSummary summarizes child session states for the sidebar folder toggle bar.
type FamilyStatusSummary struct {
	Total   int
	Running int
	Pending int
	Failed  int
	Unread  int
	Stalled int
}

type familyBucketMetrics struct {
	hasActiveWork bool
	hasPending    bool
	hasUnread     bool
	bestPriority  sidebarSessionPriority
	maxActMs      int64
}

func flattenFamilies(families []SessionFamily) []agentproto.Session {
	if len(families) == 0 {
		return nil
	}
	total := 0
	for i := range families {
		total += 1 + len(families[i].Children)
	}
	out := make([]agentproto.Session, 0, total)
	for i := range families {
		out = append(out, families[i].Parent)
		out = append(out, families[i].Children...)
	}
	return out
}

func familyContainsSession(fam SessionFamily, sessionID string) bool {
	if sessionID == "" {
		return false
	}
	if fam.Parent.ID == sessionID {
		return true
	}
	for i := range fam.Children {
		if fam.Children[i].ID == sessionID {
			return true
		}
	}
	return false
}

func (s *Controller) childSortTier(sess agentproto.Session) int {
	if s.SessionPendingCount(sess) > 0 {
		return 0
	}
	if kit.SessionHasActiveWork(sess) {
		return 1
	}
	if sess.HasUnread {
		return 2
	}
	return 3
}

func (s *Controller) sortFamilyChildren(children []agentproto.Session) {
	if len(children) < 2 {
		return
	}
	slices.SortStableFunc(children, func(a, b agentproto.Session) int {
		ta, tb := s.childSortTier(a), s.childSortTier(b)
		if ta != tb {
			return ta - tb
		}
		if ta <= 1 {
			// Keep pending and active children in stable creation order to prevent jitter while streaming.
			if a.CreatedAt != b.CreatedAt {
				if a.CreatedAt < b.CreatedAt {
					return -1
				}
				return 1
			}
			return strings.Compare(a.ID, b.ID)
		}
		if a.UpdatedAt != b.UpdatedAt {
			if a.UpdatedAt > b.UpdatedAt {
				return -1
			}
			return 1
		}
		if a.CreatedAt != b.CreatedAt {
			if a.CreatedAt > b.CreatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
}

func (s *Controller) summarizeFamilyChildren(fam SessionFamily) FamilyStatusSummary {
	summary := FamilyStatusSummary{Total: len(fam.Children)}
	for i := range fam.Children {
		child := fam.Children[i]
		pending := s.SessionPendingCount(child)
		activeWork := kit.SessionHasActiveWork(child)
		stalled := (child.BackgroundTaskCount > 0 && child.BackgroundTaskStalledSinceMs > 0) ||
			kit.SessionHasActiveTurnStall(child)
		switch {
		case pending > 0:
			summary.Pending++
		case activeWork:
			if stalled {
				summary.Stalled++
			}
			summary.Running++
		case child.HasUnread && child.Status == "error":
			summary.Failed++
		case child.HasUnread:
			summary.Unread++
		}
	}
	return summary
}

func (s *Controller) familyBucketMetrics(fam SessionFamily) familyBucketMetrics {
	metrics := familyBucketMetrics{bestPriority: sidebarOrdinarySession}
	consider := func(sess agentproto.Session) {
		pending := s.SessionPendingCount(sess)
		if pending > 0 {
			metrics.hasPending = true
		}
		if sess.HasUnread {
			metrics.hasUnread = true
		}
		if kit.SessionHasActiveWork(sess) {
			metrics.hasActiveWork = true
		}
		if prio := sidebarPriority(sess, pending); prio < metrics.bestPriority {
			metrics.bestPriority = prio
		}
		if ts := max(sess.UpdatedAt, sess.CreatedAt); ts > metrics.maxActMs {
			metrics.maxActMs = ts
		}
	}
	consider(fam.Parent)
	for i := range fam.Children {
		consider(fam.Children[i])
	}
	return metrics
}

func compareInt64Desc(a, b int64) int {
	if a > b {
		return -1
	}
	if a < b {
		return 1
	}
	return 0
}

// ShelfFamilyBucketsFull partitions visible sessions into grouped parent-child families across sidebar shelves.
func (s *Controller) ShelfFamilyBucketsFull() (working, pinned, recents, scheduled, settled []SessionFamily, anyRunning bool) {
	// Walk the index through pointers: a session is about 1 KB, and copying
	// the whole index into maps and pools on every status change was most of
	// the sidebar's garbage with a large index.
	allSessions := s.h.IndexSessions()
	allByID := make(map[string]*agentproto.Session, len(allSessions))
	activePool := make([]*agentproto.Session, 0, len(allSessions))
	var settledPool []*agentproto.Session
	for i := range allSessions {
		sess := &allSessions[i]
		allByID[sess.ID] = sess
		if sess.IsHiddenChild() || s.h.IsUntouchedEmptySession(*sess) || !s.h.IsSessionInScope(*sess) {
			continue
		}
		if sess.SettledAt != nil {
			settledPool = append(settledPool, sess)
			continue
		}
		activePool = append(activePool, sess)
	}

	overrides := s.h.SidebarSessionGroups()
	activePool, overrides = s.addRoomParents(allByID, activePool, overrides)
	activeFamilies := agentproto.BuildSessionFamilies(activePool, allByID, overrides, true)
	// Settled sessions are history entries, not working folders. Show each one as a
	// standalone row so completed families never keep a folder toggle in the sidebar.
	settled = make([]SessionFamily, 0, len(settledPool))
	for _, sess := range settledPool {
		settled = append(settled, SessionFamily{Parent: *sess})
	}

	const (
		shelfRecents = iota
		shelfPinned
		shelfScheduled
		shelfWorking
	)
	metricsByRoot := make(map[string]familyBucketMetrics, len(activeFamilies)+len(settled))
	shelves := make([]uint8, len(activeFamilies))
	var shelfCounts [4]int
	for i := range activeFamilies {
		s.sortFamilyChildren(activeFamilies[i].Children)
		m := s.familyBucketMetrics(activeFamilies[i])
		metricsByRoot[activeFamilies[i].Parent.ID] = m
		anyRunning = anyRunning || m.hasActiveWork
		shelf := uint8(shelfRecents)
		switch {
		case activeFamilies[i].Parent.PinnedAt != nil:
			shelf = shelfPinned
		case strings.TrimSpace(activeFamilies[i].Parent.ScheduledTaskID) != "":
			shelf = shelfScheduled
		case m.hasActiveWork:
			shelf = shelfWorking
		}
		shelves[i] = shelf
		shelfCounts[shelf]++
	}
	recents = make([]SessionFamily, 0, shelfCounts[shelfRecents])
	pinned = make([]SessionFamily, 0, shelfCounts[shelfPinned])
	scheduled = make([]SessionFamily, 0, shelfCounts[shelfScheduled])
	working = make([]SessionFamily, 0, shelfCounts[shelfWorking])
	for i := range activeFamilies {
		switch shelves[i] {
		case shelfPinned:
			pinned = append(pinned, activeFamilies[i])
		case shelfScheduled:
			scheduled = append(scheduled, activeFamilies[i])
		case shelfWorking:
			working = append(working, activeFamilies[i])
		default:
			recents = append(recents, activeFamilies[i])
		}
	}
	for i := range settled {
		s.sortFamilyChildren(settled[i].Children)
		metricsByRoot[settled[i].Parent.ID] = s.familyBucketMetrics(settled[i])
	}

	slices.SortStableFunc(working, func(a, b SessionFamily) int {
		ma, mb := metricsByRoot[a.Parent.ID], metricsByRoot[b.Parent.ID]
		if cmp := compareInt64Desc(ma.maxActMs, mb.maxActMs); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Parent.ID, b.Parent.ID)
	})
	// Order keys are scoped to the host that stores them.
	slices.SortStableFunc(pinned, func(a, b SessionFamily) int {
		ah, _ := kit.SplitServerEntityID(a.Parent.ID)
		bh, _ := kit.SplitServerEntityID(b.Parent.ID)
		switch {
		case ah == bh:
			return agentproto.ComparePinnedSessions(a.Parent, b.Parent)
		case ah == kit.LocalServerID:
			return -1
		case bh == kit.LocalServerID:
			return 1
		default:
			return strings.Compare(ah, bh)
		}
	})
	slices.SortStableFunc(recents, func(a, b SessionFamily) int {
		ma, mb := metricsByRoot[a.Parent.ID], metricsByRoot[b.Parent.ID]
		if ma.bestPriority != mb.bestPriority {
			return int(ma.bestPriority - mb.bestPriority)
		}
		if cmp := compareInt64Desc(ma.maxActMs, mb.maxActMs); cmp != 0 {
			return cmp
		}
		if cmp := compareInt64Desc(a.Parent.CreatedAt, b.Parent.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Parent.ID, b.Parent.ID)
	})
	slices.SortStableFunc(scheduled, func(a, b SessionFamily) int {
		ma, mb := metricsByRoot[a.Parent.ID], metricsByRoot[b.Parent.ID]
		if ma.hasActiveWork != mb.hasActiveWork {
			if ma.hasActiveWork {
				return -1
			}
			return 1
		}
		if ma.bestPriority != mb.bestPriority {
			return int(ma.bestPriority - mb.bestPriority)
		}
		if cmp := compareInt64Desc(ma.maxActMs, mb.maxActMs); cmp != 0 {
			return cmp
		}
		if cmp := compareInt64Desc(a.Parent.CreatedAt, b.Parent.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Parent.ID, b.Parent.ID)
	})
	slices.SortStableFunc(settled, func(a, b SessionFamily) int {
		var sa, sb int64
		if a.Parent.SettledAt != nil {
			sa = *a.Parent.SettledAt
		}
		if b.Parent.SettledAt != nil {
			sb = *b.Parent.SettledAt
		}
		if cmp := compareInt64Desc(sa, sb); cmp != 0 {
			return cmp
		}
		ma, mb := metricsByRoot[a.Parent.ID], metricsByRoot[b.Parent.ID]
		if cmp := compareInt64Desc(ma.maxActMs, mb.maxActMs); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Parent.ID, b.Parent.ID)
	})
	return working, pinned, recents, scheduled, settled, anyRunning
}

// SplitRecentsFamiliesByAge splits idle, read, >24h-old families into the Older drawer.
func (s *Controller) SplitRecentsFamiliesByAge(now time.Time, recents []SessionFamily) (recent, older []SessionFamily) {
	isOlder := make([]bool, len(recents))
	olderCount := 0
	for i := range recents {
		m := s.familyBucketMetrics(recents[i])
		if m.maxActMs > 0 && !m.hasPending && !m.hasUnread && now.Sub(time.UnixMilli(m.maxActMs)) >= 24*time.Hour {
			isOlder[i] = true
			olderCount++
		}
	}
	if olderCount > 0 {
		older = make([]SessionFamily, 0, olderCount)
	}
	if olderCount < len(recents) {
		recent = make([]SessionFamily, 0, len(recents)-olderCount)
	}
	for i := range recents {
		if isOlder[i] {
			older = append(older, recents[i])
		} else {
			recent = append(recent, recents[i])
		}
	}
	return recent, older
}

// liftedFamilyKey identifies the drawer view KeepActiveFamilyOutOfFoldedDrawers
// cached: the buckets it was built from and the family it surfaced.
type liftedFamilyKey struct {
	sig       uint64
	ageMinute int64
	familyID  string
	fromOlder bool
}

// KeepActiveFamilyOutOfFoldedDrawers keeps the open thread in view. When its
// family would sit in the folded Working or Older drawer, as a new task does
// the moment it starts running, the family also appears at the top of Recents
// while Working is folded without removing it from Working; once Working
// unfolds it displays solely inside Working. An Older family moves into Recents
// and stays there while open even after Older unfolds. A thread opened from
// inside an unfolded drawer stays where it was clicked.
// KeepActiveSidebarRecentFamilies then returns a surfaced family to its
// earlier Recents position, if it had one. The inputs are cached buckets and
// are left untouched.
func (s *Controller) KeepActiveFamilyOutOfFoldedDrawers(activeID string, working, recents, older []SessionFamily) ([]SessionFamily, []SessionFamily, []SessionFamily) {
	sh := s.shelves
	if activeID == "" {
		sh.LiftedFamilyID = ""
		return working, recents, older
	}
	holds := func(fam SessionFamily) bool { return familyContainsSession(fam, activeID) }
	famID, fromOlder := "", false
	var lifted SessionFamily
	if i := slices.IndexFunc(working, holds); i >= 0 {
		famID = working[i].Parent.ID
		lifted = working[i]
	} else if i := slices.IndexFunc(older, holds); i >= 0 {
		famID, fromOlder = older[i].Parent.ID, true
		lifted = older[i]
	} else {
		if i := slices.IndexFunc(recents, holds); i < 0 || recents[i].Parent.ID != sh.LiftedFamilyID {
			sh.LiftedFamilyID = ""
		}
		return working, recents, older
	}
	if fromOlder {
		if sh.OlderExpanded && sh.LiftedFamilyID != famID {
			sh.LiftedFamilyID = ""
			return working, recents, older
		}
		sh.LiftedFamilyID = famID
	} else {
		// Keep Working complete: only surface the open running thread in Recents
		// while Working is folded, and let unfolding show it inside Working.
		sh.LiftedFamilyID = ""
		if sh.WorkingExpanded {
			return working, recents, older
		}
	}

	cache := &sh.SidebarBucketsCache
	key := liftedFamilyKey{sig: cache.Sig, ageMinute: cache.AgeMinute, familyID: famID, fromOlder: fromOlder}
	if cache.Valid && cache.LiftKey == key {
		return cache.LiftWorking, cache.LiftRecents, cache.LiftOlder
	}
	outOlder := older
	if fromOlder {
		outOlder = make([]SessionFamily, 0, len(older)-1)
		for i := range older {
			if older[i].Parent.ID != famID {
				outOlder = append(outOlder, older[i])
			}
		}
	}
	liftedRecents := make([]SessionFamily, 0, len(recents)+1)
	liftedRecents = append(append(liftedRecents, lifted), recents...)
	if cache.Valid {
		cache.LiftKey = key
		cache.LiftWorking = working
		cache.LiftRecents = liftedRecents
		cache.LiftOlder = outOlder
	}
	return working, liftedRecents, outOlder
}

// KeepActiveSidebarRecentFamilies keeps the active family anchored in place while still in Recents.
func (s *Controller) KeepActiveSidebarRecentFamilies(activeID string, recents []SessionFamily) []SessionFamily {
	if activeID == "" {
		s.shelves.SidebarRecentSessionID = ""
		return recents
	}
	recentIndex := slices.IndexFunc(recents, func(fam SessionFamily) bool {
		return familyContainsSession(fam, activeID)
	})
	if recentIndex < 0 {
		s.shelves.SidebarRecentSessionID = ""
		return recents
	}
	famID := recents[recentIndex].Parent.ID
	if s.shelves.SidebarRecentSessionID != famID && !familyContainsSession(recents[recentIndex], s.shelves.SidebarRecentSessionID) {
		s.shelves.SidebarRecentSessionID = famID
		s.shelves.SidebarRecentPosition = recentIndex
		return recents
	}
	s.shelves.SidebarRecentSessionID = famID
	if position := s.shelves.SidebarRecentPosition; position != recentIndex {
		cloned := slices.Clone(recents)
		fam := cloned[recentIndex]
		cloned = slices.Delete(cloned, recentIndex, recentIndex+1)
		return slices.Insert(cloned, min(position, len(cloned)), fam)
	}
	return recents
}

func (s *Controller) isFamilyExpanded(fam SessionFamily, activeSessionID string) bool {
	if len(fam.Children) == 0 {
		return false
	}
	activeIsChild := false
	for i := range fam.Children {
		if fam.Children[i].ID == activeSessionID {
			activeIsChild = true
			break
		}
	}
	if activeIsChild && s.shelves.LastAutoExpandedChildID != activeSessionID {
		s.shelves.LastAutoExpandedChildID = activeSessionID
		if s.shelves.FamilyExpanded == nil {
			s.shelves.FamilyExpanded = make(map[string]bool)
		}
		s.shelves.FamilyExpanded[fam.Parent.ID] = true
		return true
	}
	if s.shelves.FamilyExpanded != nil {
		if expanded, ok := s.shelves.FamilyExpanded[fam.Parent.ID]; ok {
			return expanded
		}
	}
	// A room's member chats stay folded: the room's row already says how
	// its members are doing and what waits on the person (hive.md 7.3).
	if _, room := s.roomRow(fam.Parent.ID); room {
		return false
	}
	for i := range fam.Children {
		child := fam.Children[i]
		if child.ID == activeSessionID ||
			kit.SessionHasActiveWork(child) ||
			s.SessionPendingCount(child) > 0 ||
			(!kit.SessionHasActiveWork(child) && child.HasUnread && child.Status == "error") {
			return true
		}
	}
	return false
}

func (s *Controller) splitFamilyVisibleChildren(fam SessionFamily, activeSessionID string) (visible []agentproto.Session, foldedQuiet int) {
	if len(fam.Children) < 5 {
		return fam.Children, 0
	}
	if s.shelves.Triage.FamilyQuietExpanded != nil && s.shelves.Triage.FamilyQuietExpanded[fam.Parent.ID] {
		return fam.Children, 0
	}
	shown := make([]agentproto.Session, 0, len(fam.Children))
	for i := range fam.Children {
		ch := fam.Children[i]
		if ch.ID == activeSessionID || s.childSortTier(ch) <= 2 {
			shown = append(shown, ch)
		}
	}
	folded := len(fam.Children) - len(shown)
	if len(shown) > 0 && folded >= 3 {
		return shown, folded
	}
	return fam.Children, 0
}

func (s *Controller) sidebarFamilyQuietBarHeight(c *ui.Context, m kit.UIMetrics, compact bool) float32 {
	if s.h.UsesPhoneSessionRoot() {
		return 28
	}
	if compact {
		return kit.WorkspaceControlSize(c, max(20, m.FontSize+7))
	}
	return max(22, m.FontSize+9)
}

func (s *Controller) sidebarFamilyBarHeight(c *ui.Context, m kit.UIMetrics, compact bool) float32 {
	phoneRoot := s.h.UsesPhoneSessionRoot()
	if compact {
		if phoneRoot {
			return 28
		}
		return kit.WorkspaceControlSize(c, max(22, m.FontSize+9))
	}
	if phoneRoot {
		return 32
	}
	return max(24, m.FontSize+11)
}

func (s *Controller) familyCardMetricsForDensity(c *ui.Context, m kit.UIMetrics, density sidebarRowDensity) (cardPad, childTopPad, childGap, barH, rowH float32) {
	phoneRoot := s.h.UsesPhoneSessionRoot()
	compact := density != rowDensityFull
	cardPad = 2
	childTopPad = 2
	childGap = 2
	if phoneRoot {
		cardPad = 4
		childTopPad = 4
		childGap = 4
	}
	if compact {
		childGap = 1
	}
	barH = s.sidebarFamilyBarHeight(c, m, compact)
	rowH = s.sidebarSessionRowHeightForDensity(c, m, density)
	return cardPad, childTopPad, childGap, barH, rowH
}

func (s *Controller) estimateFamilyHeightWithDensity(c *ui.Context, m kit.UIMetrics, density sidebarRowDensity, fam SessionFamily, activeSessionID string) float32 {
	rowH := s.sidebarSessionRowHeightForDensity(c, m, density)
	if len(fam.Children) == 0 {
		return rowH
	}
	compact := density != rowDensityFull
	cardPad, childTopPad, childGap, barH, childRowH := s.familyCardMetricsForDensity(c, m, density)
	h := 2*cardPad + rowH + 2 + barH
	if s.isFamilyExpanded(fam, activeSessionID) {
		visible, folded := s.splitFamilyVisibleChildren(fam, activeSessionID)
		n := len(visible)
		h += childTopPad + float32(n)*childRowH + float32(max(0, n-1))*childGap
		if folded > 0 {
			h += childGap + s.sidebarFamilyQuietBarHeight(c, m, compact)
		}
	}
	return h
}

func (s *Controller) sectionFamiliesHeight(c *ui.Context, m kit.UIMetrics, compact bool, families []SessionFamily, rowGap float32, activeSessionID string) float32 {
	density := s.activeRowDensity()
	if compact {
		density = rowDensityCompactSettled
	}
	return s.sectionFamiliesHeightForDensity(c, m, density, families, rowGap, activeSessionID)
}

func (s *Controller) sectionFamiliesHeightForDensity(c *ui.Context, m kit.UIMetrics, density sidebarRowDensity, families []SessionFamily, rowGap float32, activeSessionID string) float32 {
	if len(families) == 0 {
		return 0
	}
	var total float32
	for i := range families {
		if i > 0 {
			total += rowGap
		}
		total += s.estimateFamilyHeightWithDensity(c, m, density, families[i], activeSessionID)
	}
	return total
}

type agentSidebarFamilyRowsArgs struct {
	t               *ui.Theme
	p               kit.Palette
	m               kit.UIMetrics
	tx              locales.Messages
	families        []SessionFamily
	activeSessionID string
	keyPrefix       string
	previews        *sidebarPreviewRequests
	scrollY         float32
	viewH           float32
	rowsTopY        float32
	rowGap          float32
	compact         bool
	hideProjectMeta bool
	trackRecentPos  bool
	drag            *sidebarDragFrame
}

func (s *Controller) renderFamilySlot(c *ui.Context, args agentSidebarFamilyRowsArgs, fam SessionFamily, recentPos int) {
	if len(fam.Children) == 0 {
		s.renderAgentSessionRow(c, agentSidebarSessionRowSpec{
			t:               args.t,
			p:               args.p,
			m:               args.m,
			tx:              args.tx,
			sess:            fam.Parent,
			active:          fam.Parent.ID == args.activeSessionID,
			keyPrefix:       args.keyPrefix,
			recentPosition:  recentPos,
			previews:        args.previews,
			rowRole:         rowStandalone,
			drag:            args.drag,
			hideProjectMeta: args.hideProjectMeta,
		})
		return
	}
	s.renderAgentSessionFamilyCard(c, agentSidebarFamilyCardSpec{
		t:               args.t,
		p:               args.p,
		m:               args.m,
		tx:              args.tx,
		fam:             fam,
		activeSessionID: args.activeSessionID,
		keyPrefix:       args.keyPrefix,
		compact:         args.compact,
		hideProjectMeta: args.hideProjectMeta,
		recentPosition:  recentPos,
		previews:        args.previews,
		drag:            args.drag,
	})
}

func (s *Controller) renderAgentSidebarFamilyRows(c *ui.Context, args agentSidebarFamilyRowsArgs) {
	n := len(args.families)
	if n == 0 {
		return
	}
	touchUI := s.h.UseTouchUI(c)
	virtThresh := 20
	if touchUI {
		virtThresh = 10
	}
	canVirtualize := n > virtThresh && args.viewH > 0 && s.shelves.Drag.SessionID == ""
	if canVirtualize && s.search.RenamingSessionID != "" {
		for i := range args.families {
			if familyContainsSession(args.families[i], s.search.RenamingSessionID) {
				canVirtualize = false
				break
			}
		}
	}
	if !canVirtualize {
		for i := range args.families {
			pos := -1
			if args.trackRecentPos {
				pos = i
			}
			s.renderFamilySlot(c, args, args.families[i], pos)
		}
		return
	}

	if cap(s.shelves.virtTopsBuf) < n {
		s.shelves.virtTopsBuf = make([]float32, n)
	}
	if cap(s.shelves.virtHeightsBuf) < n {
		s.shelves.virtHeightsBuf = make([]float32, n)
	}
	tops := s.shelves.virtTopsBuf[:n]
	heights := s.shelves.virtHeightsBuf[:n]
	density := s.activeRowDensity()
	if args.compact {
		density = rowDensityCompactSettled
	}
	var cur float32
	for i := range args.families {
		if i > 0 {
			cur += args.rowGap
		}
		tops[i] = cur
		heights[i] = s.estimateFamilyHeightWithDensity(c, args.m, density, args.families[i], args.activeSessionID)
		cur += heights[i]
	}
	totalH := cur
	overscan := max(float32(280), args.viewH*0.55)
	if touchUI {
		overscan = max(float32(140), args.viewH*0.25)
	}
	relTop := args.scrollY - args.rowsTopY - overscan
	relBot := args.scrollY + args.viewH - args.rowsTopY + overscan
	if relBot <= 0 || relTop >= totalH {
		if totalH > 0 {
			ui.Box(c.Key(args.keyPrefix + "vpad-all")).FillWidth().Height(totalH).Shrink(0)
		}
		return
	}
	first := 0
	for first < n && tops[first]+heights[first] < relTop {
		first++
	}
	last := first
	for last < n && tops[last] <= relBot {
		last++
	}
	if first >= last {
		if totalH > 0 {
			ui.Box(c.Key(args.keyPrefix + "vpad-all")).FillWidth().Height(totalH).Shrink(0)
		}
		return
	}
	var topH float32
	if first > 0 {
		topH = max(0, tops[first]-args.rowGap)
	}
	var botH float32
	if last < n {
		lastEnd := tops[last-1] + heights[last-1]
		botH = max(0, totalH-lastEnd-args.rowGap)
	}
	if topH > 0 {
		ui.Box(c.Key(args.keyPrefix + "vpad-top")).FillWidth().Height(topH).Shrink(0)
	}
	for i := first; i < last; i++ {
		pos := -1
		if args.trackRecentPos {
			pos = i
		}
		s.renderFamilySlot(c, args, args.families[i], pos)
	}
	if botH > 0 {
		ui.Box(c.Key(args.keyPrefix + "vpad-bot")).FillWidth().Height(botH).Shrink(0)
	}
}

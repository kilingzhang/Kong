package sidebar

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// SessionFamily groups a visible parent session with its grouped visible child sessions.
type SessionFamily struct {
	Parent   agentproto.Session
	Children []agentproto.Session
}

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

func stepParentID(cur agentproto.Session, overrides map[string]string, rawToFullID map[string]string) string {
	if cur.IsHiddenChild() {
		if pid := strings.TrimSpace(cur.Lineage.ParentSessionID); pid != "" && pid != cur.ID {
			return pid
		}
		return cur.SidebarGroupParentID()
	}
	rawCur := rawSessionID(cur.ID)
	if ov, hasOv := overrides[rawCur]; hasOv {
		ov = strings.TrimSpace(ov)
		if ov == "" || ov == kongproto.SidebarSessionGroupDetached {
			return ""
		}
		rawTarget := rawSessionID(ov)
		if rawTarget == "" || rawTarget == rawCur {
			return ""
		}
		if fullID, ok := rawToFullID[rawTarget]; ok && fullID != cur.ID {
			return fullID
		}
		return ""
	}
	return cur.SidebarGroupParentID()
}

func buildFamiliesForPool(pool []agentproto.Session, allByID map[string]agentproto.Session, overrides map[string]string, detachPinnedChild bool) []SessionFamily {
	if len(pool) == 0 {
		return nil
	}
	inPool := make(map[string]agentproto.Session, len(pool))
	rawToFullID := make(map[string]string, len(allByID))
	for id, sess := range allByID {
		raw := rawSessionID(id)
		if raw == "" {
			continue
		}
		if existingID, ok := rawToFullID[raw]; ok {
			if existing := allByID[existingID]; !existing.IsHiddenChild() && sess.IsHiddenChild() {
				continue
			}
		}
		rawToFullID[raw] = id
	}
	for _, sess := range pool {
		inPool[sess.ID] = sess
		if raw := rawSessionID(sess.ID); raw != "" {
			rawToFullID[raw] = sess.ID
		}
	}
	resolveRoot := func(sess agentproto.Session) string {
		path := []string{sess.ID}
		visited := map[string]bool{sess.ID: true}
		cur := sess
		for {
			pid := stepParentID(cur, overrides, rawToFullID)
			if pid == "" || visited[pid] {
				break
			}
			visited[pid] = true
			if _, ok := inPool[pid]; ok {
				path = append(path, pid)
			}
			parentSess, ok := allByID[pid]
			if !ok {
				break
			}
			cur = parentSess
		}
		rootID := path[len(path)-1]
		if detachPinnedChild && inPool[rootID].PinnedAt == nil {
			for i := len(path) - 2; i >= 0; i-- {
				if inPool[path[i]].PinnedAt != nil {
					return path[i]
				}
			}
		}
		return rootID
	}

	rootIDs := make([]string, 0, len(pool))
	byRoot := make(map[string]*SessionFamily, len(pool))
	ensureRoot := func(rootSess agentproto.Session) *SessionFamily {
		if fam, ok := byRoot[rootSess.ID]; ok {
			return fam
		}
		fam := &SessionFamily{Parent: rootSess}
		byRoot[rootSess.ID] = fam
		rootIDs = append(rootIDs, rootSess.ID)
		return fam
	}

	for _, sess := range pool {
		rootID := resolveRoot(sess)
		fam := ensureRoot(inPool[rootID])
		if rootID != sess.ID {
			fam.Children = append(fam.Children, sess)
		}
	}

	out := make([]SessionFamily, 0, len(rootIDs))
	for _, rid := range rootIDs {
		out = append(out, *byRoot[rid])
	}
	return out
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
	allSessions := s.h.IndexSessions()
	allByID := make(map[string]agentproto.Session, len(allSessions))
	activePool := make([]agentproto.Session, 0, len(allSessions))
	settledPool := make([]agentproto.Session, 0, 16)
	for _, sess := range allSessions {
		allByID[sess.ID] = sess
		if sess.IsHiddenChild() || s.h.IsUntouchedEmptySession(sess) || !s.h.IsSessionInScope(sess) {
			continue
		}
		if sess.SettledAt != nil {
			settledPool = append(settledPool, sess)
			continue
		}
		activePool = append(activePool, sess)
	}

	overrides := s.h.SidebarSessionGroups()
	activeFamilies := buildFamiliesForPool(activePool, allByID, overrides, true)
	settled = buildFamiliesForPool(settledPool, allByID, overrides, false)

	metricsByRoot := make(map[string]familyBucketMetrics, len(activeFamilies)+len(settled))
	for i := range activeFamilies {
		s.sortFamilyChildren(activeFamilies[i].Children)
		m := s.familyBucketMetrics(activeFamilies[i])
		metricsByRoot[activeFamilies[i].Parent.ID] = m
		anyRunning = anyRunning || m.hasActiveWork
		switch {
		case activeFamilies[i].Parent.PinnedAt != nil:
			pinned = append(pinned, activeFamilies[i])
		case strings.TrimSpace(activeFamilies[i].Parent.ScheduledTaskID) != "":
			scheduled = append(scheduled, activeFamilies[i])
		case m.hasActiveWork:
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
	for _, fam := range recents {
		m := s.familyBucketMetrics(fam)
		if m.maxActMs > 0 && !m.hasPending && !m.hasUnread && now.Sub(time.UnixMilli(m.maxActMs)) >= 24*time.Hour {
			older = append(older, fam)
			continue
		}
		recent = append(recent, fam)
	}
	return recent, older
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

func (s *Controller) familyCardMetrics(c *ui.Context, m kit.UIMetrics, compact bool) (cardPad, childTopPad, childGap, barH, rowH float32) {
	phoneRoot := s.h.UsesPhoneSessionRoot()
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
	rowH = s.sidebarSessionRowHeight(c, m, compact)
	return cardPad, childTopPad, childGap, barH, rowH
}

func (s *Controller) estimateFamilyHeight(c *ui.Context, m kit.UIMetrics, compact bool, fam SessionFamily, activeSessionID string) float32 {
	rowH := s.sidebarSessionRowHeight(c, m, compact)
	if len(fam.Children) == 0 {
		return rowH
	}
	cardPad, childTopPad, childGap, barH, _ := s.familyCardMetrics(c, m, compact)
	h := 2*cardPad + rowH + 2 + barH
	if s.isFamilyExpanded(fam, activeSessionID) {
		h += childTopPad + float32(len(fam.Children))*rowH + float32(max(0, len(fam.Children)-1))*childGap
	}
	return h
}

func (s *Controller) sectionFamiliesHeight(c *ui.Context, m kit.UIMetrics, compact bool, families []SessionFamily, rowGap float32, activeSessionID string) float32 {
	if len(families) == 0 {
		return 0
	}
	var total float32
	for i := range families {
		if i > 0 {
			total += rowGap
		}
		total += s.estimateFamilyHeight(c, m, compact, families[i], activeSessionID)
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
	trackRecentPos  bool
	drag            *sidebarDragFrame
}

func (s *Controller) renderFamilySlot(c *ui.Context, args agentSidebarFamilyRowsArgs, fam SessionFamily, recentPos int) {
	if len(fam.Children) == 0 {
		s.renderAgentSessionRow(c, agentSidebarSessionRowSpec{
			t:              args.t,
			p:              args.p,
			m:              args.m,
			tx:             args.tx,
			sess:           fam.Parent,
			active:         fam.Parent.ID == args.activeSessionID,
			keyPrefix:      args.keyPrefix,
			recentPosition: recentPos,
			previews:       args.previews,
			rowRole:        rowStandalone,
			drag:           args.drag,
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
	canVirtualize := n > 20 && args.viewH > 0 && s.shelves.Drag.SessionID == ""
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

	tops := make([]float32, n)
	heights := make([]float32, n)
	var cur float32
	for i := range args.families {
		if i > 0 {
			cur += args.rowGap
		}
		tops[i] = cur
		heights[i] = s.estimateFamilyHeight(c, args.m, args.compact, args.families[i], args.activeSessionID)
		cur += heights[i]
	}
	totalH := cur
	overscan := max(float32(280), args.viewH*0.55)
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

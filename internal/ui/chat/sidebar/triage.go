package sidebar

import (
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// DrawerAlertSummary aggregates status counts inside a sidebar drawer or project group.
type DrawerAlertSummary struct {
	Pending int
	Stalled int
	Failed  int
	Unread  int
	Running int
}

type desktopTriageCounts struct {
	AttentionCount      int
	RunningCount        int
	AttentionHasPending bool
	AttentionHasStall   bool
	AttentionHasFailed  bool
}

const (
	sidebarAttentionPendingApproval = iota
	sidebarAttentionAwaitingInput
	sidebarAttentionStall
	sidebarAttentionError
	sidebarAttentionPlanReady
	sidebarAttentionUnread
	sidebarAttentionNone = 99
)

const sidebarRecentlyReadWindow = 30 * time.Minute

func (ctl *Controller) sessionStalled(sess agentproto.Session) bool {
	return (sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0) ||
		kit.SessionHasActiveTurnStall(sess)
}

// sessionAttentionRank is the call of a row on the user. A hive speaks for its
// chat: only what waits for the user counts there, not what its agents wrote.
func (ctl *Controller) sessionAttentionRank(sess agentproto.Session) (int, bool) {
	if pending, approvals := ctl.SessionPendingCounts(sess); pending > 0 {
		if ctl.rowAsksApproval(sess, pending, approvals) {
			return sidebarAttentionPendingApproval, true
		}
		return sidebarAttentionAwaitingInput, true
	}
	if _, room := ctl.roomRow(sess.ID); room {
		return sidebarAttentionNone, false
	}
	unread := ctl.RowUnread(sess)
	switch {
	case ctl.sessionStalled(sess):
		return sidebarAttentionStall, true
	case unread && sess.Status == "error":
		return sidebarAttentionError, true
	case unread && kit.SessionHasPlanReady(sess):
		return sidebarAttentionPlanReady, true
	case unread:
		return sidebarAttentionUnread, true
	}
	return sidebarAttentionNone, false
}

func (ctl *Controller) familyAttentionRank(fam SessionFamily) (int, bool) {
	best, _ := ctl.sessionAttentionRank(fam.Parent)
	for i := range fam.Children {
		rank, _ := ctl.sessionAttentionRank(fam.Children[i])
		best = min(best, rank)
	}
	return best, best != sidebarAttentionNone
}

func (ctl *Controller) summarizeBucketAlerts(families []SessionFamily) DrawerAlertSummary {
	var sum DrawerAlertSummary
	add := func(sess agentproto.Session) {
		switch prio := ctl.rowPriority(sess); {
		case prio == sidebarNeedsInput:
			sum.Pending++
		case ctl.sessionStalled(sess):
			sum.Stalled++
		case ctl.RowWorks(sess):
			sum.Running++
		case prio == sidebarUnreadFailure:
			sum.Failed++
		case prio == sidebarUnreadResult:
			sum.Unread++
		}
	}
	for i := range families {
		add(families[i].Parent)
		for j := range families[i].Children {
			add(families[i].Children[j])
		}
	}
	return sum
}

func (ctl *Controller) sessionNeedsAttention(sess agentproto.Session) bool {
	_, ok := ctl.sessionAttentionRank(sess)
	return ok
}

func (ctl *Controller) sessionRecentlyReadAt(sess agentproto.Session, now time.Time) bool {
	if sess.LastReadAt == nil {
		return false
	}
	if now.UnixMilli()-*sess.LastReadAt >= sidebarRecentlyReadWindow.Milliseconds() {
		return false
	}
	if sess.HasUnread || sess.SettledAt != nil || ctl.RowWorks(sess) || ctl.sessionNeedsAttention(sess) {
		return false
	}
	return true
}

func (ctl *Controller) sessionIsFocusedAt(sess agentproto.Session, now time.Time) bool {
	return ctl.RowWorks(sess) || ctl.sessionNeedsAttention(sess) || ctl.sessionRecentlyReadAt(sess, now)
}

func familyLastReadAtMs(fam SessionFamily) int64 {
	var ts int64
	consider := func(sess agentproto.Session) {
		if sess.LastReadAt != nil && *sess.LastReadAt > ts {
			ts = *sess.LastReadAt
		}
	}
	consider(fam.Parent)
	for i := range fam.Children {
		consider(fam.Children[i])
	}
	return ts
}

func (ctl *Controller) filterFamiliesBySession(pred func(agentproto.Session) bool, buckets ...[]SessionFamily) []SessionFamily {
	var out []SessionFamily
	seen := make(map[string]bool)
	for _, bucket := range buckets {
		for _, fam := range bucket {
			parentSeen := seen[fam.Parent.ID]
			seen[fam.Parent.ID] = true
			keepParent := !parentSeen && pred(fam.Parent)
			var keptChildren []agentproto.Session
			for i := range fam.Children {
				ch := fam.Children[i]
				if seen[ch.ID] {
					continue
				}
				seen[ch.ID] = true
				if pred(ch) {
					keptChildren = append(keptChildren, ch)
				}
			}
			if keepParent {
				out = append(out, SessionFamily{Parent: fam.Parent, Children: keptChildren})
				continue
			}
			for i := range keptChildren {
				out = append(out, SessionFamily{Parent: keptChildren[i]})
			}
		}
	}
	return out
}

func (ctl *Controller) sortAttentionFamilies(families []SessionFamily) []SessionFamily {
	type rankedFamily struct {
		fam      SessionFamily
		rank     int
		maxActMs int64
	}
	var attnRanked []rankedFamily
	seen := make(map[string]bool, len(families))
	for _, fam := range families {
		if seen[fam.Parent.ID] {
			continue
		}
		seen[fam.Parent.ID] = true
		if rank, ok := ctl.familyAttentionRank(fam); ok {
			attnRanked = append(attnRanked, rankedFamily{
				fam:      fam,
				rank:     rank,
				maxActMs: ctl.familyBucketMetrics(fam).maxActMs,
			})
		}
	}

	slices.SortStableFunc(attnRanked, func(a, b rankedFamily) int {
		if a.rank != b.rank {
			return a.rank - b.rank
		}
		if cmp := compareInt64Desc(a.maxActMs, b.maxActMs); cmp != 0 {
			return cmp
		}
		if cmp := compareInt64Desc(a.fam.Parent.CreatedAt, b.fam.Parent.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.fam.Parent.ID, b.fam.Parent.ID)
	})
	attention := make([]SessionFamily, len(attnRanked))
	for i := range attnRanked {
		attention[i] = attnRanked[i].fam
	}
	return attention
}

func (ctl *Controller) desktopAttentionFamilies(working, pinned, recents, scheduled []SessionFamily) []SessionFamily {
	if ctl.isHideIdle() {
		return ctl.sortAttentionFamilies(ctl.filterFamiliesBySession(ctl.sessionNeedsAttention, pinned, working, recents, scheduled))
	}
	cands := make([]SessionFamily, 0, len(pinned)+len(working)+len(recents)+len(scheduled))
	for _, bucket := range [][]SessionFamily{pinned, working, recents, scheduled} {
		cands = append(cands, bucket...)
	}
	return ctl.sortAttentionFamilies(cands)
}

// focusedBuckets sorts what the Pulse button of the desktop and the phone's
// Pulse leave in the list: what needs the user, what was read a short while ago
// and what is at work. Sessions skip names are left out.
func (ctl *Controller) focusedBuckets(now time.Time, skip func(agentproto.Session) bool, working, pinned, recents, scheduled, older []SessionFamily) (attention, recentlyRead, running []SessionFamily) {
	focused := ctl.filterFamiliesBySession(func(sess agentproto.Session) bool {
		return (skip == nil || !skip(sess)) && ctl.sessionIsFocusedAt(sess, now)
	}, pinned, working, recents, scheduled, older)
	var attnCands, recentCands []SessionFamily
	for _, fam := range focused {
		if _, ok := ctl.familyAttentionRank(fam); ok {
			attnCands = append(attnCands, fam)
			continue
		}
		if !ctl.familyBucketMetrics(fam).hasActiveWork {
			recentCands = append(recentCands, fam)
			continue
		}
		running = append(running, fam)
	}
	attention = ctl.sortAttentionFamilies(attnCands)
	slices.SortStableFunc(recentCands, func(a, b SessionFamily) int {
		ra, rb := familyLastReadAtMs(a), familyLastReadAtMs(b)
		if ra != rb {
			return compareInt64Desc(ra, rb)
		}
		ma, mb := ctl.familyBucketMetrics(a), ctl.familyBucketMetrics(b)
		if cmp := compareInt64Desc(ma.maxActMs, mb.maxActMs); cmp != 0 {
			return cmp
		}
		if cmp := compareInt64Desc(a.Parent.CreatedAt, b.Parent.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Parent.ID, b.Parent.ID)
	})
	slices.SortStableFunc(running, func(a, b SessionFamily) int {
		ma, mb := ctl.familyBucketMetrics(a), ctl.familyBucketMetrics(b)
		if cmp := compareInt64Desc(ma.maxActMs, mb.maxActMs); cmp != 0 {
			return cmp
		}
		if cmp := compareInt64Desc(a.Parent.CreatedAt, b.Parent.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Parent.ID, b.Parent.ID)
	})
	return attention, recentCands, running
}

func (ctl *Controller) desktopRunningFamilies(working, pinned, recents, scheduled []SessionFamily) []SessionFamily {
	type rankedSession struct {
		sess     agentproto.Session
		priority sidebarSessionPriority
		actMs    int64
	}
	var out []rankedSession
	seen := make(map[string]bool)
	addSession := func(sess agentproto.Session) {
		if seen[sess.ID] || !ctl.RowWorks(sess) {
			return
		}
		seen[sess.ID] = true
		out = append(out, rankedSession{
			sess:     sess,
			priority: ctl.rowPriority(sess),
			actMs:    max(sess.UpdatedAt, sess.CreatedAt),
		})
	}
	for _, bucket := range [][]SessionFamily{working, pinned, recents, scheduled} {
		for _, fam := range bucket {
			addSession(fam.Parent)
			for i := range fam.Children {
				addSession(fam.Children[i])
			}
		}
	}
	slices.SortStableFunc(out, func(a, b rankedSession) int {
		if a.priority != b.priority {
			return int(a.priority - b.priority)
		}
		if cmp := compareInt64Desc(a.actMs, b.actMs); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.sess.ID, b.sess.ID)
	})
	res := make([]SessionFamily, len(out))
	for i := range out {
		res[i] = SessionFamily{Parent: out[i].sess}
	}
	return res
}

func (ctl *Controller) recentsSettleableIDs(recents []SessionFamily) []string {
	var ids []string
	for _, fam := range recents {
		if fam.Parent.PinnedAt != nil || fam.Parent.SettledAt != nil {
			continue
		}
		m := ctl.familyBucketMetrics(fam)
		if m.hasActiveWork || m.hasPending || m.hasUnread {
			continue
		}
		if ctl.summarizeBucketAlerts([]SessionFamily{fam}).Stalled > 0 {
			continue
		}
		ids = append(ids, fam.Parent.ID)
	}
	return ids
}

func (ctl *Controller) isPinnedDrawerExpanded() bool {
	return ctl.shelves.Triage.PinnedToggle != DrawerCollapsed
}

func (ctl *Controller) togglePinnedDrawer() {
	if ctl.isPinnedDrawerExpanded() {
		ctl.shelves.Triage.PinnedToggle = DrawerCollapsed
		return
	}
	ctl.shelves.Triage.PinnedToggle = DrawerExpanded
}

func (ctl *Controller) isCompactRows() bool {
	return !ctl.h.UsesPhoneSessionRoot() && ctl.shelves.Triage.CompactRows
}

func (ctl *Controller) toggleCompactRows() {
	ctl.shelves.Triage.CompactRows = !ctl.shelves.Triage.CompactRows
}

func (ctl *Controller) isHideIdle() bool {
	return !ctl.h.UsesPhoneSessionRoot() && ctl.shelves.Triage.HideIdle
}

func (ctl *Controller) toggleHideIdle() {
	next := !ctl.shelves.Triage.HideIdle
	ctl.shelves.Triage.HideIdle = next
	if next && ctl.shelves.Triage.Filter != DesktopFilterAll {
		ctl.shelves.Triage.Filter = DesktopFilterAll
	}
	ctl.shelves.SidebarListScroll.ScrollTo(0, 0)
}

func (ctl *Controller) toggleDesktopGroupMode() {
	if ctl.shelves.Triage.GroupMode == SidebarGroupByProject {
		ctl.shelves.Triage.GroupMode = SidebarGroupByStatus
	} else {
		ctl.shelves.Triage.GroupMode = SidebarGroupByProject
	}
	ctl.shelves.SidebarListScroll.ScrollTo(0, 0)
}

func (ctl *Controller) computeDesktopTriageCounts(working, pinned, recents, scheduled []SessionFamily) desktopTriageCounts {
	var counts desktopTriageCounts
	seenFam := make(map[string]bool)
	seenSess := make(map[string]bool)
	considerRunning := func(sess agentproto.Session) {
		if seenSess[sess.ID] {
			return
		}
		seenSess[sess.ID] = true
		if ctl.RowWorks(sess) {
			counts.RunningCount++
		}
	}
	for _, bucket := range [][]SessionFamily{working, pinned, recents, scheduled} {
		for _, fam := range bucket {
			if !seenFam[fam.Parent.ID] {
				seenFam[fam.Parent.ID] = true
				if rank, ok := ctl.familyAttentionRank(fam); ok {
					counts.AttentionCount++
					switch rank {
					case sidebarAttentionPendingApproval, sidebarAttentionAwaitingInput:
						counts.AttentionHasPending = true
					case sidebarAttentionStall:
						counts.AttentionHasStall = true
					case sidebarAttentionError:
						counts.AttentionHasFailed = true
					}
				}
			}
			considerRunning(fam.Parent)
			for i := range fam.Children {
				considerRunning(fam.Children[i])
			}
		}
	}
	return counts
}

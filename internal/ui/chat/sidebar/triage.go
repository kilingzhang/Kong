package sidebar

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type sidebarTriageMatchKey struct{}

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

func (s *Controller) sessionStalled(sess agentproto.Session) bool {
	return (sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0) ||
		kit.SessionHasActiveTurnStall(sess)
}

func (s *Controller) sessionAttentionRank(sess agentproto.Session) (int, bool) {
	pending, approvals := s.SessionPendingCounts(sess)
	if pending > 0 {
		if kit.SessionHasPendingApproval(sess, pending, approvals) {
			return sidebarAttentionPendingApproval, true
		}
		return sidebarAttentionAwaitingInput, true
	}
	if s.sessionStalled(sess) {
		return sidebarAttentionStall, true
	}
	if !kit.SessionHasActiveWork(sess) && sess.HasUnread && sess.Status == "error" {
		return sidebarAttentionError, true
	}
	if kit.SessionHasPlanReady(sess) {
		return sidebarAttentionPlanReady, true
	}
	if !kit.SessionHasActiveWork(sess) && sess.HasUnread {
		return sidebarAttentionUnread, true
	}
	return sidebarAttentionNone, false
}

func (s *Controller) familyAttentionRank(fam SessionFamily) (int, bool) {
	if r, room := s.roomRow(fam.Parent.ID); room {
		return s.roomAttentionRank(fam, r)
	}
	best := sidebarAttentionNone
	found := false
	check := func(sess agentproto.Session) {
		if r, ok := s.sessionAttentionRank(sess); ok && r < best {
			best = r
			found = true
		}
	}
	check(fam.Parent)
	for i := range fam.Children {
		check(fam.Children[i])
	}
	return best, found
}

// roomAttentionRank is a room's call on the person: a question waiting on
// them, or a member asking for an approval. A member that finished, failed or
// has unread replies does not count; the room speaks for its members.
func (s *Controller) roomAttentionRank(fam SessionFamily, r RoomRow) (int, bool) {
	for i := range fam.Children {
		pending, approvals := s.SessionPendingCounts(fam.Children[i])
		if pending > 0 && kit.SessionHasPendingApproval(fam.Children[i], pending, approvals) {
			return sidebarAttentionPendingApproval, true
		}
	}
	if r.Waiting > 0 {
		return sidebarAttentionAwaitingInput, true
	}
	return sidebarAttentionNone, false
}

func (s *Controller) summarizeBucketAlerts(families []SessionFamily) DrawerAlertSummary {
	var sum DrawerAlertSummary
	add := func(sess agentproto.Session) {
		if s.SessionPendingCount(sess) > 0 {
			sum.Pending++
			return
		}
		if s.sessionStalled(sess) {
			sum.Stalled++
			return
		}
		if kit.SessionHasActiveWork(sess) {
			sum.Running++
			return
		}
		if sess.HasUnread && sess.Status == "error" {
			sum.Failed++
			return
		}
		if sess.HasUnread {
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

func (s *Controller) sessionNeedsAttention(sess agentproto.Session) bool {
	_, ok := s.sessionAttentionRank(sess)
	return ok
}

func (s *Controller) sessionRecentlyReadAt(sess agentproto.Session, now time.Time) bool {
	if sess.LastReadAt == nil {
		return false
	}
	if now.UnixMilli()-*sess.LastReadAt >= sidebarRecentlyReadWindow.Milliseconds() {
		return false
	}
	if sess.HasUnread || sess.SettledAt != nil || kit.SessionHasActiveWork(sess) || s.sessionNeedsAttention(sess) {
		return false
	}
	return true
}

func (s *Controller) sessionIsFocusedAt(sess agentproto.Session, now time.Time) bool {
	return kit.SessionHasActiveWork(sess) || s.sessionNeedsAttention(sess) || s.sessionRecentlyReadAt(sess, now)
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

func (s *Controller) filterFamiliesBySession(pred func(agentproto.Session) bool, buckets ...[]SessionFamily) []SessionFamily {
	var out []SessionFamily
	seen := make(map[string]bool)
	for _, bucket := range buckets {
		for _, fam := range bucket {
			parentSeen := seen[fam.Parent.ID]
			seen[fam.Parent.ID] = true
			// A room stays whole: its members fold under it, never beside it.
			// A question of its own counts too, though none of them has it.
			if r, room := s.roomRow(fam.Parent.ID); room {
				if !parentSeen && (r.Waiting > 0 || pred(fam.Parent) || slices.ContainsFunc(fam.Children, pred)) {
					out = append(out, fam)
				}
				for i := range fam.Children {
					seen[fam.Children[i].ID] = true
				}
				continue
			}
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

func (s *Controller) sortAttentionFamilies(families []SessionFamily) []SessionFamily {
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
		if rank, ok := s.familyAttentionRank(fam); ok {
			attnRanked = append(attnRanked, rankedFamily{
				fam:      fam,
				rank:     rank,
				maxActMs: s.familyBucketMetrics(fam).maxActMs,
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

func (s *Controller) desktopAttentionFamilies(working, pinned, recents, scheduled []SessionFamily) []SessionFamily {
	if s.isHideIdle() {
		return s.sortAttentionFamilies(s.filterFamiliesBySession(s.sessionNeedsAttention, pinned, working, recents, scheduled))
	}
	cands := make([]SessionFamily, 0, len(pinned)+len(working)+len(recents)+len(scheduled))
	for _, bucket := range [][]SessionFamily{pinned, working, recents, scheduled} {
		cands = append(cands, bucket...)
	}
	return s.sortAttentionFamilies(cands)
}

// focusedBuckets sorts what the Pulse button of the desktop and the phone's
// Pulse leave in the list: what needs the user, what was read a short while ago
// and what is at work. Sessions skip names are left out, unless they belong to a
// hive, which stays whole.
func (s *Controller) focusedBuckets(now time.Time, skip func(agentproto.Session) bool, working, pinned, recents, scheduled, older []SessionFamily) (attention, recentlyRead, running []SessionFamily) {
	focused := s.filterFamiliesBySession(func(sess agentproto.Session) bool {
		return (skip == nil || !skip(sess)) && s.sessionIsFocusedAt(sess, now)
	}, pinned, working, recents, scheduled, older)
	var attnCands, recentCands []SessionFamily
	for _, fam := range focused {
		if _, ok := s.familyAttentionRank(fam); ok {
			attnCands = append(attnCands, fam)
			continue
		}
		if !s.familyBucketMetrics(fam).hasActiveWork {
			recentCands = append(recentCands, fam)
			continue
		}
		running = append(running, fam)
	}
	attention = s.sortAttentionFamilies(attnCands)
	slices.SortStableFunc(recentCands, func(a, b SessionFamily) int {
		ra, rb := familyLastReadAtMs(a), familyLastReadAtMs(b)
		if ra != rb {
			return compareInt64Desc(ra, rb)
		}
		ma, mb := s.familyBucketMetrics(a), s.familyBucketMetrics(b)
		if cmp := compareInt64Desc(ma.maxActMs, mb.maxActMs); cmp != 0 {
			return cmp
		}
		if cmp := compareInt64Desc(a.Parent.CreatedAt, b.Parent.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Parent.ID, b.Parent.ID)
	})
	slices.SortStableFunc(running, func(a, b SessionFamily) int {
		ma, mb := s.familyBucketMetrics(a), s.familyBucketMetrics(b)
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

func (s *Controller) desktopRunningFamilies(working, pinned, recents, scheduled []SessionFamily) []SessionFamily {
	type rankedSession struct {
		sess     agentproto.Session
		priority sidebarSessionPriority
		actMs    int64
	}
	var out []rankedSession
	seen := make(map[string]bool)
	addSession := func(sess agentproto.Session) {
		if seen[sess.ID] || !kit.SessionHasActiveWork(sess) {
			return
		}
		seen[sess.ID] = true
		out = append(out, rankedSession{
			sess:     sess,
			priority: sidebarPriority(sess, s.SessionPendingCount(sess)),
			actMs:    max(sess.UpdatedAt, sess.CreatedAt),
		})
	}
	rooms := map[string]SessionFamily{}
	for _, bucket := range [][]SessionFamily{working, pinned, recents, scheduled} {
		for _, fam := range bucket {
			// A busy room shows as one row with its members under it.
			if _, room := s.roomRow(fam.Parent.ID); room {
				if _, dup := rooms[fam.Parent.ID]; !dup && slices.ContainsFunc(fam.Children, kit.SessionHasActiveWork) {
					rooms[fam.Parent.ID] = fam
					out = append(out, rankedSession{sess: fam.Parent, priority: sidebarPriority(fam.Parent, 0), actMs: max(fam.Parent.UpdatedAt, fam.Parent.CreatedAt)})
				}
				for i := range fam.Children {
					seen[fam.Children[i].ID] = true
				}
				continue
			}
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
		if fam, room := rooms[out[i].sess.ID]; room {
			res[i] = fam
			continue
		}
		res[i] = SessionFamily{Parent: out[i].sess}
	}
	return res
}

func (s *Controller) recentsSettleableIDs(recents []SessionFamily) []string {
	var ids []string
	for _, fam := range recents {
		if fam.Parent.PinnedAt != nil || fam.Parent.SettledAt != nil {
			continue
		}
		m := s.familyBucketMetrics(fam)
		if m.hasActiveWork || m.hasPending || m.hasUnread {
			continue
		}
		if s.summarizeBucketAlerts([]SessionFamily{fam}).Stalled > 0 {
			continue
		}
		ids = append(ids, fam.Parent.ID)
	}
	return ids
}

func (s *Controller) isPinnedDrawerExpanded() bool {
	return s.shelves.Triage.PinnedToggle != DrawerCollapsed
}

func (s *Controller) togglePinnedDrawer() {
	if s.isPinnedDrawerExpanded() {
		s.shelves.Triage.PinnedToggle = DrawerCollapsed
		return
	}
	s.shelves.Triage.PinnedToggle = DrawerExpanded
}

func (s *Controller) isCompactRows() bool {
	return !s.h.UsesPhoneSessionRoot() && s.shelves.Triage.CompactRows
}

func (s *Controller) toggleCompactRows() {
	s.shelves.Triage.CompactRows = !s.shelves.Triage.CompactRows
}

func (s *Controller) activeRowDensity() sidebarRowDensity {
	if s.isCompactRows() {
		return rowDensityCompact
	}
	return rowDensityFull
}

func (s *Controller) isHideIdle() bool {
	return !s.h.UsesPhoneSessionRoot() && s.shelves.Triage.HideIdle
}

func (s *Controller) toggleHideIdle() {
	next := !s.shelves.Triage.HideIdle
	s.shelves.Triage.HideIdle = next
	if next && s.shelves.Triage.Filter != DesktopFilterAll {
		s.shelves.Triage.Filter = DesktopFilterAll
	}
	s.shelves.SidebarListScroll.Y = 0
}

func (s *Controller) toggleDesktopGroupMode() {
	if s.shelves.Triage.GroupMode == SidebarGroupByProject {
		s.shelves.Triage.GroupMode = SidebarGroupByStatus
	} else {
		s.shelves.Triage.GroupMode = SidebarGroupByProject
	}
	s.shelves.SidebarListScroll.Y = 0
}

func (s *Controller) computeDesktopTriageCounts(working, pinned, recents, scheduled []SessionFamily) desktopTriageCounts {
	var counts desktopTriageCounts
	seenFam := make(map[string]bool)
	seenSess := make(map[string]bool)
	considerRunning := func(sess agentproto.Session) {
		if seenSess[sess.ID] {
			return
		}
		seenSess[sess.ID] = true
		if kit.SessionHasActiveWork(sess) {
			counts.RunningCount++
		}
	}
	for _, bucket := range [][]SessionFamily{working, pinned, recents, scheduled} {
		for _, fam := range bucket {
			if !seenFam[fam.Parent.ID] {
				seenFam[fam.Parent.ID] = true
				if rank, ok := s.familyAttentionRank(fam); ok {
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
			if _, room := s.roomRow(fam.Parent.ID); room {
				// The Running list shows a busy room as one row.
				if !seenSess[fam.Parent.ID] && slices.ContainsFunc(fam.Children, kit.SessionHasActiveWork) {
					counts.RunningCount++
				}
				seenSess[fam.Parent.ID] = true
				for i := range fam.Children {
					seenSess[fam.Children[i].ID] = true
				}
				continue
			}
			considerRunning(fam.Parent)
			for i := range fam.Children {
				considerRunning(fam.Children[i])
			}
		}
	}
	return counts
}

func (s *Controller) renderDesktopTriageBar(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	counts desktopTriageCounts,
) {
	if s.h.UsesPhoneSessionRoot() || strings.TrimSpace(*s.searchQuery) != "" {
		return
	}
	if !s.h.HasRemoteHosts() && len(s.h.IndexProjects()) == 0 {
		return
	}
	sideTones := kit.AgentSidebarTextTones(t, p)
	surf := s.h.AgentSurfaces(t, p)
	statusColors := kit.SidebarSessionStatusColors(t.Dark)
	disableMotion := kit.MotionDisabled(s.h.Motion(), c)

	type pillSpec struct {
		key    string
		kind   DesktopStatusFilter
		label  string
		count  int
		dot    ui.Color
		hasDot bool
		tint   ui.Color
		tintBg ui.Color
	}
	attnColor := statusColors.Completed
	switch {
	case counts.AttentionHasPending || counts.AttentionHasStall:
		attnColor = statusColors.Pending
	case counts.AttentionHasFailed:
		attnColor = statusColors.Failed
	}
	pills := [3]pillSpec{
		{
			key:   "sidebar-triage-all",
			kind:  DesktopFilterAll,
			label: tx.SidebarFilterAll(),
			tint:  p.Text,
		},
		{
			key:    "sidebar-triage-attention",
			kind:   DesktopFilterAttention,
			label:  tx.SidebarFilterAttention(),
			count:  counts.AttentionCount,
			dot:    attnColor,
			hasDot: counts.AttentionCount > 0,
			tint:   attnColor,
			tintBg: attnColor.Alpha(0.14),
		},
		{
			key:    "sidebar-triage-running",
			kind:   DesktopFilterRunning,
			label:  tx.SidebarFilterRunning(),
			count:  counts.RunningCount,
			tint:   statusColors.Running,
			tintBg: statusColors.Running.Alpha(0.14),
		},
	}

	pillFont := kit.FontCaption
	ui.Row(c.Key("sidebar-desktop-triage-bar")).
		FillWidth().Height(26).Shrink(0).Padding(1, 2).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Gap(3).AlignItems(ui.Center).Children(func() {
			for _, item := range pills {
				spec := item
				active := s.shelves.Triage.Filter == spec.kind
				btn := ui.ButtonBase(c.Key(spec.key)).
					Height(22).Padding(0, 7).Radius(7).Gap(4).
					AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
					Role(ui.RoleTab).AccessSelected(active).Label(spec.label)
				fg := sideTones.Section
				weight := kit.WeightRegular
				activeBg := surf.RowSelected
				if active {
					weight = kit.WeightMedium
					if spec.tintBg.A > 0 {
						activeBg = spec.tintBg
						fg = spec.tint
					} else {
						fg = p.Text
					}
				} else if btn.Pressed() {
					btn.Background(p.Pressed)
					fg = p.Text
				} else if btn.Hovered() {
					btn.Background(surf.RowHover)
					fg = p.Text
				}
				kit.ApplyHoverColorTransition(c, btn)
				kit.ApplyTouchPressScale(c, btn, 0.96, disableMotion)
				kit.HoldSelection(c, btn, func() {
					if active {
						glideBg := ui.Box(c.Key("sidebar-triage-glide-" + spec.key)).
							Absolute().Fill().ZIndex(-1).Radius(7).Background(activeBg).IgnoreInput(true)
						kit.ApplySharedSelectionMatch(c, glideBg, sidebarTriageMatchKey{})
					}
					if spec.hasDot {
						ui.Box(c).Size(5, 5).Radius(2.5).Background(spec.dot).Shrink(0)
					}
					ui.Text(c, spec.label).FontSize(pillFont).FontWeight(weight).TextColor(fg).SingleLine()
					if spec.count > 0 {
						cntColor := fg
						if !active {
							cntColor = sideTones.Meta
						}
						kit.ApplyNumericRollTransition(c, ui.Text(c, strconv.Itoa(spec.count)).
							FontSize(pillFont).FontWeight(kit.WeightMedium).
							FontFeatures("tnum").TextColor(cntColor).SingleLine(), false)
					}
				})
				btn.OnClick(func() {
					s.h.TouchHapticSelection(c)
					if s.shelves.Triage.Filter == spec.kind {
						if spec.kind != DesktopFilterAll {
							s.shelves.Triage.Filter = DesktopFilterAll
							s.shelves.SidebarListScroll.Y = 0
						}
						return
					}
					s.shelves.Triage.Filter = spec.kind
					s.shelves.SidebarListScroll.Y = 0
				})
			}
		})

		byProj := s.shelves.Triage.GroupMode == SidebarGroupByProject
		grpLabel := tx.SidebarGroupByProject()
		if byProj {
			grpLabel = tx.SidebarGroupByStatus()
		}
		grpBtn := ui.ButtonBase(c.Key("sidebar-group-mode-toggle")).
			Size(24, 22).Radius(6).Center().Shrink(0).
			AccessSelected(byProj).Label(grpLabel).Tooltip(grpLabel)
		grpTone := kit.SidebarChromeIconTone(s.h.Material(), t, p, grpBtn.Hovered() || grpBtn.Pressed())
		if byProj {
			grpTone = sidebarToggleOnTone(p, grpBtn)
		} else if grpBtn.Pressed() {
			grpBtn.Background(p.Pressed)
		} else if grpBtn.Hovered() {
			grpBtn.Background(surf.RowHover)
		}
		kit.ApplyHoverColorTransition(c, grpBtn)
		kit.ApplyTouchPressScale(c, grpBtn, 0.94, disableMotion)
		grpBtn.Children(func() {
			kit.AgentFolderIcon.StandardView(c, grpTone)
		})
		grpBtn.OnClick(func() {
			s.h.TouchHapticSelection(c)
			s.toggleDesktopGroupMode()
		})
	})
}

func (s *Controller) renderAgentAttentionShelf(c *ui.Context, sec sidebarSectionArgs) {
	const rowGap = float32(2)
	rowsTopY := sec.sectionY + s.sidebarShelfHeaderHeight() + rowGap
	kit.HoldSelection(c, ui.Column(c.Key("sidebar-attention-section")).Gap(rowGap).MinWidth(0).Shrink(0), func() {
		s.renderDesktopShelfHeaderWithCount(c, sec, "sidebar-attention-hdr", sec.tx.SidebarAttentionShelf(), len(sec.families), nil)
		s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{
			t:               sec.t,
			p:               sec.p,
			tx:              sec.tx,
			families:        sec.families,
			activeSessionID: sec.activeSessionID,
			keyPrefix:       "attn-sess-",
			trackRecentPos:  true,
			previews:        sec.previews,
			scrollY:         sec.scrollY,
			viewH:           sec.viewH,
			rowsTopY:        rowsTopY,
			rowGap:          rowGap,
			drag:            sec.drag,
		})
	})
}

func (s *Controller) renderDesktopRunningShelf(c *ui.Context, sec sidebarSectionArgs, key string) {
	const shelfGap = float32(2)
	rowsTopY := sec.sectionY + s.sidebarShelfHeaderHeight() + shelfGap
	kit.HoldSelection(c, ui.Column(c.Key(key)).Gap(shelfGap).MinWidth(0).Shrink(0), func() {
		s.renderDesktopShelfHeaderWithCount(c, sec, "sidebar-working-hdr", sec.tx.SidebarWorkingShelf(), len(sec.families), nil)
		s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{
			t:               sec.t,
			p:               sec.p,
			tx:              sec.tx,
			families:        sec.families,
			activeSessionID: sec.activeSessionID,
			keyPrefix:       "work-sess-",
			previews:        sec.previews,
			scrollY:         sec.scrollY,
			viewH:           sec.viewH,
			rowsTopY:        rowsTopY,
			rowGap:          shelfGap,
			drag:            sec.drag,
		})
	})
}

func (s *Controller) renderAgentDesktopPinnedDrawer(c *ui.Context, sec sidebarSectionArgs) {
	const rowGap = float32(2)
	pinned := sec.families
	expanded := s.isPinnedDrawerExpanded()
	group := s.agentSidebarDrawer(c, sec.p, "sidebar-pinned-section")
	prog := kit.Progress(group, "pin-open", expanded, s.h.Motion(), c)
	rowsTopY := sec.sectionY + 3 + s.h.TouchControlSize(c, RowHeight) + 1
	alerts := DrawerAlertSummary{}
	if !expanded {
		alerts = s.summarizeBucketAlerts(pinned)
	}
	kit.HoldSelection(c, group, func() {
		s.renderAgentDrawerHeader(c, sec, agentSidebarDrawerHeaderSpec{
			key:      "sidebar-pinned-hdr",
			label:    sec.tx.SidebarPinnedShelf(),
			count:    len(pinned),
			prog:     prog,
			alerts:   alerts,
			onToggle: s.togglePinnedDrawer,
		})
		if expanded || prog > 0.005 {
			clip := ui.Column(c.Key("sidebar-pinned-rows")).MinWidth(0).Shrink(0)
			var content ui.Element
			kit.HoldSelection(c, clip, func() {
				content = ui.Column(c.Key("sidebar-pinned-content")).FillWidth().MinWidth(0).Gap(rowGap).Shrink(0)
				kit.HoldSelection(c, content, func() {
					s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{
						t:               sec.t,
						p:               sec.p,
						tx:              sec.tx,
						families:        pinned,
						activeSessionID: sec.activeSessionID,
						keyPrefix:       "pin-sess-",
						previews:        sec.previews,
						scrollY:         sec.scrollY,
						viewH:           sec.viewH,
						rowsTopY:        rowsTopY,
						rowGap:          rowGap,
						drag:            sec.drag,
					})
				})
			})
			if prog < 0.999 {
				contentH := max(content.LayoutBounds().H, s.sectionFamiliesHeight(c, false, pinned, rowGap, sec.activeSessionID))
				clip.Height(max(0, contentH*prog)).ClipY().Opacity(max(0, prog)).IgnoreInput(!expanded)
			}
		}
	})
}

func (s *Controller) renderDesktopFilterEmptyState(c *ui.Context, sec sidebarSectionArgs) {
	tx, p, sideTones := sec.tx, sec.p, sec.sideTones
	surf := s.h.AgentSurfaces(sec.t, p)
	msg := tx.SidebarFilterAttentionEmpty()
	switch {
	case s.shelves.Triage.Filter == DesktopFilterRunning:
		msg = tx.SidebarFilterRunningEmpty()
	case s.shelves.Triage.Filter == DesktopFilterAll && s.isHideIdle():
		msg = tx.SidebarHideIdleEmpty()
	}
	showAll := tx.SidebarShowAllSessions()
	ui.Column(c.Key("sidebar-desktop-filter-empty")).FillWidth().Padding(24, 8).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, msg).FontSize(kit.FontLabel).TextColor(sideTones.Section).TextAlign(ui.Center)
		btn := ui.ButtonBase(c.Key("sidebar-desktop-filter-reset")).
			Height(24).Radius(6).Padding(0, 10).Center().Shrink(0).
			Border(0.5, p.Border).Label(showAll)
		tone := sideTones.TitleRecede
		if btn.Pressed() {
			btn.Background(p.Pressed)
			tone = p.Text
		} else if btn.Hovered() {
			btn.Background(surf.RowHover)
			tone = p.Text
		}
		btn.Children(func() {
			ui.Text(c, showAll).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tone).SingleLine()
		})
		btn.OnClick(func() {
			s.h.TouchHapticSelection(c)
			s.shelves.Triage.Filter = DesktopFilterAll
			s.shelves.Triage.HideIdle = false
			s.shelves.SidebarListScroll.Y = 0
		})
	})
}

package sidebar

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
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

func (s *Controller) sessionStalled(sess agentproto.Session) bool {
	return (sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0) ||
		kit.SessionHasActiveTurnStall(sess)
}

func (s *Controller) sessionAttentionRank(sess agentproto.Session) (int, bool) {
	if s.SessionPendingCount(sess) > 0 {
		return 0, true
	}
	if (sess.Triage != nil && sess.Triage.LoopAlert != nil) || s.sessionStalled(sess) {
		return 1, true
	}
	if !kit.SessionHasActiveWork(sess) && sess.HasUnread && sess.Status == "error" {
		return 2, true
	}
	if !kit.SessionHasActiveWork(sess) && sess.HasUnread {
		if sess.Triage != nil && sess.Triage.Tier == agentproto.TriageTierFYI {
			return 99, false
		}
		if sess.Triage != nil && sess.Triage.Tier == agentproto.TriageTierReview {
			return 4, true
		}
		return 3, true
	}
	return 99, false
}

func (s *Controller) familyAttentionRank(fam SessionFamily) (int, bool) {
	best := 99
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

func (s *Controller) summarizeBucketAlerts(families []SessionFamily) DrawerAlertSummary {
	var sum DrawerAlertSummary
	add := func(sess agentproto.Session) {
		if s.SessionPendingCount(sess) > 0 {
			sum.Pending++
			return
		}
		if (sess.Triage != nil && sess.Triage.LoopAlert != nil) || s.sessionStalled(sess) {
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
			if sess.Triage != nil && sess.Triage.Tier == agentproto.TriageTierFYI {
				return
			}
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

func (s *Controller) partitionDesktopStatusView(
	working, pinned, recents, scheduled []SessionFamily,
) (attention, remWorking, remPinned, remRecents, remScheduled []SessionFamily) {
	type rankedFamily struct {
		fam      SessionFamily
		rank     int
		maxActMs int64
	}
	var attnRanked []rankedFamily
	extract := func(src []SessionFamily) []SessionFamily {
		if len(src) == 0 {
			return nil
		}
		var kept []SessionFamily
		for _, fam := range src {
			if rank, ok := s.familyAttentionRank(fam); ok {
				attnRanked = append(attnRanked, rankedFamily{
					fam:      fam,
					rank:     rank,
					maxActMs: s.familyBucketMetrics(fam).maxActMs,
				})
				continue
			}
			kept = append(kept, fam)
		}
		return kept
	}
	remPinned = extract(pinned)
	remWorking = extract(working)
	remRecents = extract(recents)
	remScheduled = extract(scheduled)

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
	attention = make([]SessionFamily, len(attnRanked))
	for i := range attnRanked {
		attention[i] = attnRanked[i].fam
	}
	return attention, remWorking, remPinned, remRecents, remScheduled
}

func (s *Controller) desktopRunningFamilies(working, pinned, scheduled []SessionFamily) []SessionFamily {
	type rankedFamily struct {
		fam     SessionFamily
		metrics familyBucketMetrics
	}
	var out []rankedFamily
	seen := make(map[string]bool)
	for _, bucket := range [][]SessionFamily{working, pinned, scheduled} {
		for _, fam := range bucket {
			if seen[fam.Parent.ID] {
				continue
			}
			m := s.familyBucketMetrics(fam)
			if !m.hasActiveWork {
				continue
			}
			seen[fam.Parent.ID] = true
			out = append(out, rankedFamily{fam: fam, metrics: m})
		}
	}
	slices.SortStableFunc(out, func(a, b rankedFamily) int {
		if a.metrics.bestPriority != b.metrics.bestPriority {
			return int(a.metrics.bestPriority - b.metrics.bestPriority)
		}
		if cmp := compareInt64Desc(a.metrics.maxActMs, b.metrics.maxActMs); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.fam.Parent.ID, b.fam.Parent.ID)
	})
	res := make([]SessionFamily, len(out))
	for i := range out {
		res[i] = out[i].fam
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

func (s *Controller) isPinnedCompact(count int) bool {
	switch s.shelves.Triage.PinnedDensity {
	case DrawerExpanded:
		return false
	case DrawerCollapsed:
		return true
	default:
		return count >= 4
	}
}

func (s *Controller) togglePinnedDensity(count int) {
	if s.isPinnedCompact(count) {
		s.shelves.Triage.PinnedDensity = DrawerExpanded
		return
	}
	s.shelves.Triage.PinnedDensity = DrawerCollapsed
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
	seen := make(map[string]bool)
	for _, bucket := range [][]SessionFamily{working, pinned, recents, scheduled} {
		for _, fam := range bucket {
			if seen[fam.Parent.ID] {
				continue
			}
			seen[fam.Parent.ID] = true
			if rank, ok := s.familyAttentionRank(fam); ok {
				counts.AttentionCount++
				switch rank {
				case 0:
					counts.AttentionHasPending = true
				case 1:
					counts.AttentionHasStall = true
				case 2:
					counts.AttentionHasFailed = true
				}
			}
			if s.familyBucketMetrics(fam).hasActiveWork {
				counts.RunningCount++
			}
		}
	}
	return counts
}

func (s *Controller) renderDesktopTriageBar(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	m kit.UIMetrics,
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
		key      string
		kind     DesktopStatusFilter
		label    string
		count    int
		dot      ui.Color
		hasDot   bool
		tint     ui.Color
		tintBg   ui.Color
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

	pillFont := max(float32(11), m.FontSize-2)
	ui.Row(c.Key("sidebar-desktop-triage-bar")).
		FillWidth().Height(26).Shrink(0).Padding(1, 2).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Gap(3).AlignItems(ui.Center).Children(func() {
			for _, item := range pills {
				spec := item
				active := s.shelves.Triage.Filter == spec.kind
				btn := ui.ButtonBase(c.Key(spec.key)).
					Height(22).Padding(0, 7).Radius(6).Gap(4).
					AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
					Role(ui.RoleTab).AccessSelected(active).Label(spec.label)
				fg := sideTones.Section
				weight := 400
				if active {
					weight = 500
					if spec.tintBg.A > 0 {
						btn.Background(spec.tintBg)
						fg = spec.tint
					} else {
						btn.Background(surf.RowSelected)
						fg = p.Text
					}
				} else if btn.Pressed() {
					btn.Background(p.Pressed)
					fg = p.Text
				} else if btn.Hovered() {
					btn.Background(surf.RowHover)
					fg = p.Text
				}
				kit.ApplyTouchPressScale(c, btn, 0.96, disableMotion)
				btn.Children(func() {
					if spec.hasDot {
						ui.Box(c).Size(5, 5).Radius(2.5).Background(spec.dot).Shrink(0)
					}
					ui.Text(c, spec.label).FontSize(pillFont).FontWeight(weight).TextColor(fg).SingleLine()
					if spec.count > 0 {
						cntColor := fg
						if !active {
							cntColor = sideTones.Meta
						}
						ui.Text(c, strconv.Itoa(spec.count)).
							FontSize(max(10.5, pillFont-0.5)).FontWeight(500).
							FontFeatures("tnum").TextColor(cntColor).SingleLine()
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
		grpTone := kit.SidebarChromeIconTone(s.h.Material(), t, p, grpBtn.Hovered() || grpBtn.Pressed() || byProj)
		if byProj {
			grpBtn.Background(p.Accent.Alpha(0.14))
			grpTone = p.Accent
		} else if grpBtn.Pressed() {
			grpBtn.Background(p.Pressed)
		} else if grpBtn.Hovered() {
			grpBtn.Background(surf.RowHover)
		}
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
	deckAction := func(hdrHovered bool) {
		tip := sec.tx.SidebarOpenDecisionDeck()
		if sc := s.h.ShortcutDisplayFor("session.decision_deck"); sc != "" {
			tip += " (" + sc + ")"
		}
		btn := ui.ButtonBase(c.Key("sidebar-open-decision-deck")).
			Height(18).Padding(0, 6).Radius(5).Gap(3).
			AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
			Label(sec.tx.SidebarOpenDecisionDeck()).Tooltip(tip)
		tone := sec.sideTones.Meta
		if hdrHovered {
			tone = sec.sideTones.TitleRecede
		}
		if btn.Pressed() {
			btn.Background(sec.p.Pressed)
			tone = sec.p.Text
		} else if btn.Hovered() {
			btn.Background(sec.p.Hover)
			tone = sec.p.Text
		}
		btn.Children(func() {
			ui.Text(c, sec.tx.SidebarOpenDecisionDeck()).
				FontSize(max(10.5, sec.m.FontSize-2.5)).FontWeight(500).
				TextColor(tone).SingleLine().Shrink(0)
		})
		btn.OnClick(func() {
			s.h.TouchHapticSelection(c)
			s.OpenDecisionDeck()
		})
	}
	ui.Column(c.Key("sidebar-attention-section")).Gap(rowGap).MinWidth(0).Shrink(0).Children(func() {
		s.renderDesktopShelfHeaderWithCount(c, sec, "sidebar-attention-hdr", sec.tx.SidebarAttentionShelf(), len(sec.families), deckAction)
		s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{
			t:               sec.t,
			p:               sec.p,
			m:               sec.m,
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

func (s *Controller) renderAgentDesktopPinnedDrawer(c *ui.Context, sec sidebarSectionArgs) {
	const rowGap = float32(2)
	pinned := sec.families
	expanded := s.isPinnedDrawerExpanded()
	compactPinned := s.isPinnedCompact(len(pinned))
	group := s.agentSidebarDrawer(c, sec.p, "sidebar-pinned-section")
	prog := kit.Progress(group, "pin-open", expanded, s.h.Motion(), c)
	rowsTopY := sec.sectionY + 3 + s.h.TouchControlSize(c, RowHeight) + 1
	alerts := DrawerAlertSummary{}
	if !expanded {
		alerts = s.summarizeBucketAlerts(pinned)
	}
	densityToggle := func(hdrHovered bool) {
		showToggle := hdrHovered || len(pinned) >= 4 || s.shelves.Triage.PinnedDensity != DrawerAuto
		if !showToggle {
			return
		}
		tip := sec.tx.SidebarPinnedCompact()
		icon := kit.UnzoomIcon
		if compactPinned {
			tip = sec.tx.SidebarPinnedComfortable()
			icon = kit.ZoomIcon
		}
		btn := ui.ButtonBase(c.Key("sidebar-pinned-density-toggle")).
			Size(20, 20).Radius(5).Center().Shrink(0).
			Label(tip).Tooltip(tip)
		tone := sec.sideTones.Meta
		if btn.Pressed() {
			btn.Background(sec.p.Pressed)
			tone = sec.p.Text
		} else if btn.Hovered() {
			btn.Background(sec.p.Hover)
			tone = sec.p.Text
		}
		btn.Children(func() {
			icon.DrawView(c, 12, tone, 0, true)
		})
		btn.OnClick(func() {
			s.h.TouchHapticSelection(c)
			s.togglePinnedDensity(len(pinned))
		})
	}
	group.Children(func() {
		s.renderAgentDrawerHeader(c, sec, agentSidebarDrawerHeaderSpec{
			key:            "sidebar-pinned-hdr",
			label:          sec.tx.SidebarPinnedShelf(),
			count:          len(pinned),
			prog:           prog,
			alerts:         alerts,
			trailingAction: densityToggle,
			onToggle:       s.togglePinnedDrawer,
		})
		if expanded || prog > 0.005 {
			clip := ui.Column(c.Key("sidebar-pinned-rows")).MinWidth(0).Shrink(0)
			var content ui.Element
			clip.Children(func() {
				content = ui.Column(c.Key("sidebar-pinned-content")).FillWidth().MinWidth(0).Gap(rowGap).Shrink(0)
				content.Children(func() {
					s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{
						t:               sec.t,
						p:               sec.p,
						m:               sec.m,
						tx:              sec.tx,
						families:        pinned,
						activeSessionID: sec.activeSessionID,
						keyPrefix:       "pin-sess-",
						compactPinned:   compactPinned,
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
				density := rowDensityFull
				if compactPinned {
					density = rowDensityCompactPinned
				}
				contentH := max(content.LayoutBounds().H, s.sectionFamiliesHeightForDensity(c, sec.m, density, pinned, rowGap, sec.activeSessionID))
				clip.Height(max(0, contentH*prog)).ClipY().Opacity(max(0, prog)).IgnoreInput(!expanded)
			}
		}
	})
}

func (s *Controller) renderDesktopFilterEmptyState(c *ui.Context, sec sidebarSectionArgs) {
	tx, p, sideTones := sec.tx, sec.p, sec.sideTones
	msg := tx.SidebarFilterAttentionEmpty()
	if s.shelves.Triage.Filter == DesktopFilterRunning {
		msg = tx.SidebarFilterRunningEmpty()
	}
	ui.Column(c.Key("sidebar-desktop-filter-empty")).FillWidth().Padding(18, 12).Gap(8).AlignItems(ui.Start).Children(func() {
		ui.Text(c, msg).FontSize(max(12, sec.m.FontSize-1)).TextColor(sideTones.Section)
		btn := ui.Button(c.Key("sidebar-desktop-filter-reset"), tx.SidebarShowAllSessions()).
			Height(24).Radius(6).Padding(0, 10).FontSize(max(11.5, sec.m.FontSize-1.5))
		if btn.Hovered() {
			btn.Background(p.Hover)
		}
		btn.OnClick(func() {
			s.shelves.Triage.Filter = DesktopFilterAll
			s.shelves.SidebarListScroll.Y = 0
		})
	})
}

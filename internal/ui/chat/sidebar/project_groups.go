package sidebar

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

type projectSidebarGroup struct {
	id        string
	title     string
	monoName  string
	hostLabel string
	families  []SessionFamily
	alerts    DrawerAlertSummary
	maxActMs  int64
}

func (s *Controller) projectGroupMatchesFilter(fam SessionFamily) bool {
	if s.shelves.Triage.Filter == DesktopFilterAttention {
		_, ok := s.familyAttentionRank(fam)
		return ok
	}
	return true
}

func (s *Controller) buildDesktopProjectGroups(now time.Time, args sidebarSessionListsArgs) []projectSidebarGroup {
	tx := args.baseSec.tx
	byProj := make(map[string]*projectSidebarGroup)
	addFamily := func(fam SessionFamily) {
		pid := fam.Parent.ProjectID
		grp := byProj[pid]
		if grp == nil {
			title := tx.AgentProjectFolder()
			mono := title
			if proj, ok := s.h.FindProject(pid); ok {
				title = kit.ProjectDisplayName(tx, proj)
				if name := strings.TrimSpace(proj.Name); name != "" {
					mono = name
				} else {
					mono = title
				}
			}
			hostLbl := ""
			if sid := kit.AgentSessionServerID(fam.Parent); sid != kit.LocalServerID && len(s.search.MachineFilterIDs) != 1 {
				hostLbl = kit.DisplayHostLabel(s.h.ServerLabel(sid))
			}
			grp = &projectSidebarGroup{
				id:        pid,
				title:     title,
				monoName:  mono,
				hostLabel: hostLbl,
			}
			byProj[pid] = grp
		}
		grp.families = append(grp.families, fam)
		if act := s.familyBucketMetrics(fam).maxActMs; act > grp.maxActMs {
			grp.maxActMs = act
		}
	}

	if s.shelves.Triage.Filter == DesktopFilterRunning {
		for _, fam := range s.desktopRunningFamilies(args.working, args.pinned, args.recents, args.scheduled) {
			addFamily(fam)
		}
	} else if s.isHideIdle() {
		var focused []SessionFamily
		if s.shelves.Triage.Filter == DesktopFilterAttention {
			focused = s.desktopAttentionFamilies(args.working, args.pinned, args.recents, args.scheduled)
		} else {
			focused = s.filterFamiliesBySession(func(sess agentproto.Session) bool {
				return s.sessionIsFocusedAt(sess, now)
			}, args.pinned, args.working, args.recents, args.scheduled, args.older)
		}
		for _, fam := range focused {
			addFamily(fam)
		}
	} else {
		seen := make(map[string]bool)
		for _, bucket := range [][]SessionFamily{args.pinned, args.working, args.recents, args.scheduled} {
			for _, fam := range bucket {
				if seen[fam.Parent.ID] {
					continue
				}
				seen[fam.Parent.ID] = true
				if !s.projectGroupMatchesFilter(fam) {
					continue
				}
				addFamily(fam)
			}
		}
	}

	groups := make([]projectSidebarGroup, 0, len(byProj))
	for _, grp := range byProj {
		s.sortProjectGroupFamilies(grp.families)
		grp.alerts = s.summarizeBucketAlerts(grp.families)
		groups = append(groups, *grp)
	}
	slices.SortStableFunc(groups, func(a, b projectSidebarGroup) int {
		pa, pb := projectGroupSortTier(a.alerts), projectGroupSortTier(b.alerts)
		if pa != pb {
			return pa - pb
		}
		if cmp := compareInt64Desc(a.maxActMs, b.maxActMs); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(strings.ToLower(a.title), strings.ToLower(b.title)); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.id, b.id)
	})
	return groups
}

func projectGroupSortTier(a DrawerAlertSummary) int {
	switch {
	case a.Pending > 0 || a.Stalled > 0:
		return 0
	case a.Failed > 0:
		return 1
	case a.Running > 0:
		return 2
	case a.Unread > 0:
		return 3
	default:
		return 4
	}
}

func (s *Controller) sortProjectGroupFamilies(families []SessionFamily) {
	if len(families) < 2 {
		return
	}
	slices.SortStableFunc(families, func(a, b SessionFamily) int {
		ra, aAttn := s.familyAttentionRank(a)
		rb, bAttn := s.familyAttentionRank(b)
		if aAttn != bAttn {
			if aAttn {
				return -1
			}
			return 1
		}
		if aAttn && ra != rb {
			return ra - rb
		}
		ma, mb := s.familyBucketMetrics(a), s.familyBucketMetrics(b)
		if ma.hasActiveWork != mb.hasActiveWork {
			if ma.hasActiveWork {
				return -1
			}
			return 1
		}
		pa, pb := a.Parent.PinnedAt != nil, b.Parent.PinnedAt != nil
		if pa != pb {
			if pa {
				return -1
			}
			return 1
		}
		if cmp := compareInt64Desc(ma.maxActMs, mb.maxActMs); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Parent.ID, b.Parent.ID)
	})
}

func (s *Controller) isProjectGroupCollapsed(projID string) bool {
	if s.shelves.Triage.ProjectCollapsed == nil {
		return false
	}
	return s.shelves.Triage.ProjectCollapsed[projID]
}

func (s *Controller) toggleProjectGroup(projID string) {
	if s.shelves.Triage.ProjectCollapsed == nil {
		s.shelves.Triage.ProjectCollapsed = make(map[string]bool)
	}
	s.shelves.Triage.ProjectCollapsed[projID] = !s.shelves.Triage.ProjectCollapsed[projID]
}

func (s *Controller) renderDesktopProjectGroupedLists(c *ui.Context, args sidebarSessionListsArgs) {
	baseSec := args.baseSec
	groups := s.buildDesktopProjectGroups(c.Now(), args)
	if len(groups) == 0 {
		if s.shelves.Triage.Filter != DesktopFilterAll || s.isHideIdle() {
			s.renderDesktopFilterEmptyState(c, baseSec)
			return
		}
		if len(args.older)+len(args.settled) == 0 {
			recSec := baseSec
			recSec.showEmptyHint = true
			s.renderAgentRecentsShelf(c, recSec)
			return
		}
	}

	curY := baseSec.sectionY
	hdrH := s.h.TouchControlSize(c, RowHeight)
	const rowGap = float32(2)
	for i := range groups {
		grp := groups[i]
		collapsed := s.isProjectGroupCollapsed(grp.id)
		grpCol := s.agentSidebarDrawer(c, baseSec.p, "sidebar-proj-grp-"+grp.id)
		prog := kit.Progress(grpCol, "proj-open-"+grp.id, !collapsed, s.h.Motion(), c)
		rowsTopY := curY + 3 + hdrH + 1
		kit.HoldSelection(c, grpCol, func() {
			s.renderDesktopProjectGroupHeader(c, baseSec, grp, prog)
			if !collapsed || prog > 0.005 {
				clip := ui.Column(c.Key("sidebar-proj-rows-" + grp.id)).MinWidth(0).Shrink(0)
				var content ui.Element
				kit.HoldSelection(c, clip, func() {
					content = ui.Column(c.Key("sidebar-proj-content-" + grp.id)).FillWidth().MinWidth(0).Gap(rowGap).Shrink(0)
					kit.HoldSelection(c, content, func() {
						s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{
							t:               baseSec.t,
							p:               baseSec.p,
							m:               baseSec.m,
							tx:              baseSec.tx,
							families:        grp.families,
							activeSessionID: baseSec.activeSessionID,
							keyPrefix:       "proj-sess-",
							hideProjectMeta: true,
							previews:        baseSec.previews,
							scrollY:         baseSec.scrollY,
							viewH:           baseSec.viewH,
							rowsTopY:        rowsTopY,
							rowGap:          rowGap,
							drag:            baseSec.drag,
						})
					})
				})
				if prog < 0.999 {
					contentH := max(content.LayoutBounds().H, s.sectionFamiliesHeight(c, baseSec.m, false, grp.families, rowGap, baseSec.activeSessionID))
					clip.Height(max(0, contentH*prog)).ClipY().Opacity(max(0, prog)).IgnoreInput(collapsed)
				}
			}
		})
		curY += 4 + hdrH + args.listGap
		if !collapsed {
			curY += 1 + s.sectionFamiliesHeight(c, baseSec.m, false, grp.families, rowGap, baseSec.activeSessionID)
		}
	}

	if s.shelves.Triage.Filter == DesktopFilterAll && !s.isHideIdle() {
		ui.Spacer(c)
		s.renderDesktopBottomDrawers(c, baseSec, desktopBottomDrawersSpec{
			curY:    curY,
			older:   args.older,
			settled: args.settled,
			listGap: args.listGap,
		})
	}
}

func (s *Controller) renderDesktopProjectGroupHeader(
	c *ui.Context,
	sec sidebarSectionArgs,
	grp projectSidebarGroup,
	prog float32,
) {
	t, p, sideTones, m := sec.t, sec.p, sec.sideTones, sec.m
	hdrH := s.h.TouchControlSize(c, RowHeight)
	hdr := ui.ButtonBase(c.Key("sidebar-proj-hdr-"+grp.id)).
		FillWidth().Height(hdrH).Radius(8).Padding(0, 8).Gap(6).
		AlignItems(ui.Center).Justify(ui.Start).Label(grp.title)
	tone := sideTones.TitleRecede
	if hdr.Pressed() {
		hdr.Background(p.Pressed)
		tone = p.Text
	} else if kit.TouchHover(c, hdr) {
		hdr.Background(s.h.AgentSurfaces(t, p).RowHover)
		tone = p.Text
	}
	kit.ApplyTouchPressScale(c, hdr, 0.98, kit.MotionDisabled(s.h.Motion(), c))
	hdr.Children(func() {
		kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{
			Dark: t.Dark, P: p, Name: grp.monoName, Size: 15, Radius: 4, FontSize: 7.5,
		})
		ui.Row(c).Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, grp.title).FontSize(max(11.5, m.FontSize-1)).FontWeight(600).
				TextColor(tone).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			if grp.hostLabel != "" {
				ui.Text(c, grp.hostLabel).FontSize(max(10.5, m.FontSize-2.5)).FontWeight(400).
					TextColor(sideTones.Meta).SingleLine().Ellipsis("…").Shrink(2).MinWidth(0)
			}
		})
		s.renderDrawerAlertBadges(c, sec, grp.alerts, true)
		ui.Text(c, strconv.Itoa(len(grp.families))).
			FontSize(max(11, m.FontSize-1.5)).FontWeight(400).FontFeatures("tnum").
			TextColor(sideTones.Meta).SingleLine().Shrink(0)
		kit.RenderDisclosureChevron(c, 16, 0.78, prog*90, sideTones.Meta)
	})
	hdr.OnClick(func() {
		s.h.TouchHapticSelection(c)
		s.toggleProjectGroup(grp.id)
	})
	if proj, ok := s.h.FindProject(grp.id); ok && strings.TrimSpace(proj.RootPath) != "" {
		pSID, _ := kit.SplitServerEntityID(proj.ID)
		folderIc := kit.AgentFolderIcon
		s.h.AttachAdaptiveContextMenu(c, p, hdr, "sidebar-proj-ctx-"+grp.id, grp.title, []kit.ActionSheetItem{
			{
				Label: sec.tx.WorkbenchOpenHere(),
				Icon:  &folderIc,
				Run: func() {
					s.h.SetCompactSidebarOpen(false)
					s.h.OpenDirWorkbench(kit.NormalizeServerID(pSID), proj.RootPath, "")
				},
			},
		})
	}
}

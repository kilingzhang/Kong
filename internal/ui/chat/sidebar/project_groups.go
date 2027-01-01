package sidebar

import (
	"slices"
	"strings"
	"time"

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

func (ctl *Controller) projectGroupMatchesFilter(fam SessionFamily) bool {
	if ctl.shelves.Triage.Filter == DesktopFilterAttention {
		_, ok := ctl.familyAttentionRank(fam)
		return ok
	}
	return true
}

func (ctl *Controller) buildDesktopProjectGroups(now time.Time, of shelves) []projectSidebarGroup {
	tx := ctl.h.Tx()
	byProj := make(map[string]*projectSidebarGroup)
	addFamily := func(fam SessionFamily) {
		pid := fam.Parent.ProjectID
		grp := byProj[pid]
		if grp == nil {
			title := tx.AgentProjectFolder()
			mono := title
			if proj, ok := ctl.h.FindProject(pid); ok {
				title = kit.ProjectDisplayName(tx, proj)
				if name := strings.TrimSpace(proj.Name); name != "" {
					mono = name
				} else {
					mono = title
				}
			}
			hostLbl := ""
			if sid, _ := kit.SplitServerEntityID(pid); sid != kit.LocalServerID && len(ctl.search.MachineFilterIDs) != 1 {
				hostLbl = kit.DisplayHostLabel(ctl.h.ServerLabel(sid))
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
		if act := ctl.familyBucketMetrics(fam).maxActMs; act > grp.maxActMs {
			grp.maxActMs = act
		}
	}

	if ctl.shelves.Triage.Filter == DesktopFilterRunning {
		for _, fam := range ctl.desktopRunningFamilies(of.working, of.pinned, of.recents, of.scheduled) {
			addFamily(fam)
		}
	} else if ctl.isHideIdle() {
		var focused []SessionFamily
		if ctl.shelves.Triage.Filter == DesktopFilterAttention {
			focused = ctl.desktopAttentionFamilies(of.working, of.pinned, of.recents, of.scheduled)
		} else {
			focused = ctl.filterFamiliesBySession(func(sess agentproto.Session) bool {
				return ctl.sessionIsFocusedAt(sess, now)
			}, of.pinned, of.working, of.recents, of.scheduled, of.older)
		}
		for _, fam := range focused {
			addFamily(fam)
		}
	} else {
		seen := make(map[string]bool)
		for _, bucket := range [][]SessionFamily{of.pinned, of.working, of.recents, of.scheduled} {
			for _, fam := range bucket {
				if seen[fam.Parent.ID] {
					continue
				}
				seen[fam.Parent.ID] = true
				if !ctl.projectGroupMatchesFilter(fam) {
					continue
				}
				addFamily(fam)
			}
		}
	}

	groups := make([]projectSidebarGroup, 0, len(byProj))
	for _, grp := range byProj {
		ctl.sortProjectGroupFamilies(grp.families)
		grp.alerts = ctl.summarizeBucketAlerts(grp.families)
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

func (ctl *Controller) sortProjectGroupFamilies(families []SessionFamily) {
	if len(families) < 2 {
		return
	}
	slices.SortStableFunc(families, func(a, b SessionFamily) int {
		ra, aAttn := ctl.familyAttentionRank(a)
		rb, bAttn := ctl.familyAttentionRank(b)
		if aAttn != bAttn {
			if aAttn {
				return -1
			}
			return 1
		}
		if aAttn && ra != rb {
			return ra - rb
		}
		ma, mb := ctl.familyBucketMetrics(a), ctl.familyBucketMetrics(b)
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

func (ctl *Controller) isProjectGroupCollapsed(projID string) bool {
	if ctl.shelves.Triage.ProjectCollapsed == nil {
		return false
	}
	return ctl.shelves.Triage.ProjectCollapsed[projID]
}

func (ctl *Controller) toggleProjectGroup(projID string) {
	if ctl.shelves.Triage.ProjectCollapsed == nil {
		ctl.shelves.Triage.ProjectCollapsed = make(map[string]bool)
	}
	ctl.shelves.Triage.ProjectCollapsed[projID] = !ctl.shelves.Triage.ProjectCollapsed[projID]
}

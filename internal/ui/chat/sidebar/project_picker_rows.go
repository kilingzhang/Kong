package sidebar

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// projectPickerRecentLimit is how many projects the picker's Recent list
// shows. Pinned projects stay in it even when they are more.
const projectPickerRecentLimit = 8

// projectPickerRow is one project in the picker, on the device that holds it.
type projectPickerRow struct {
	proj agentproto.Project
	host *agentProjectPickerHost
}

func (r projectPickerRow) offline() bool { return !r.host.connected }

// projectPickerUse is when the user last used each project: picked it, sent a
// message in it, or started a chat in it, also from another device. What an
// agent does on its own does not count.
func projectPickerUse(noted map[string]int64, sessions ...[]agentproto.Session) map[string]int64 {
	used := maps.Clone(noted)
	if used == nil {
		used = make(map[string]int64)
	}
	for _, list := range sessions {
		for i := range list {
			sess := &list[i]
			if sess.IsHiddenChild() || sess.Lineage.SpawnedBySessionID != "" || agentproto.OwnerOf(sess).Kind != agentproto.OwnerUser {
				continue
			}
			used[sess.ProjectID] = max(used[sess.ProjectID], sess.CreatedAt)
		}
	}
	return used
}

// recentProjectOrder caches when each project was last used, for lists drawn
// every frame.
type recentProjectOrder struct {
	valid          bool
	idxRev, idxMut uint64
	newest         int64
	used           map[string]int64
}

// ProjectsByRecentUse returns projects with the ones used last first. Those
// never used keep their order at the end.
func (ctl *Controller) ProjectsByRecentUse(projects []agentproto.Project) []agentproto.Project {
	noted, newest := ctl.h.ProjectUsedAt(), int64(0)
	for _, at := range noted {
		newest = max(newest, at)
	}
	o := &ctl.recentProjects
	if idxRev, idxMut := ctl.h.IndexRevision(), ctl.h.IndexMutationSeq(); !o.valid || o.idxRev != idxRev || o.idxMut != idxMut || o.newest != newest {
		*o = recentProjectOrder{valid: true, idxRev: idxRev, idxMut: idxMut, newest: newest,
			used: projectPickerUse(noted, ctl.h.IndexSessions(), ctl.h.IndexArchivedSessions())}
	}
	out := slices.Clone(projects)
	slices.SortStableFunc(out, func(a, b agentproto.Project) int {
		return cmp.Compare(o.used[b.ID], o.used[a.ID])
	})
	return out
}

func allProjectPickerRows(hosts []agentProjectPickerHost) []projectPickerRow {
	var rows []projectPickerRow
	for i := range hosts {
		for _, proj := range hosts[i].projects {
			rows = append(rows, projectPickerRow{proj: proj, host: &hosts[i]})
		}
	}
	return rows
}

// sortProjectPickerRows puts the current project first, then the others by
// last use. Projects never used keep their order at the end.
func sortProjectPickerRows(rows []projectPickerRow, used map[string]int64, currentID string) {
	slices.SortStableFunc(rows, func(a, b projectPickerRow) int {
		if a.proj.ID == currentID || b.proj.ID == currentID {
			if a.proj.ID == b.proj.ID {
				return 0
			}
			if a.proj.ID == currentID {
				return -1
			}
			return 1
		}
		return cmp.Compare(used[b.proj.ID], used[a.proj.ID])
	})
}

// recentProjectPickerRows is the Recent list: the current project, the ones
// used last, and every pinned one. The kept ones stay as if pinned. With no
// use on record yet it shows the first projects there are.
func recentProjectPickerRows(hosts []agentProjectPickerHost, used map[string]int64, kept map[string]bool, currentID string) []projectPickerRow {
	stays := func(r projectPickerRow) bool { return r.proj.PinnedAt != nil || kept[r.proj.ID] }
	rows := allProjectPickerRows(hosts)
	sortProjectPickerRows(rows, used, currentID)
	anyUsed := slices.ContainsFunc(rows, func(r projectPickerRow) bool {
		return r.proj.ID != currentID && used[r.proj.ID] > 0
	})
	pinned := 0
	for _, r := range rows {
		if stays(r) {
			pinned++
		}
	}
	room := projectPickerRecentLimit - pinned
	return slices.DeleteFunc(rows, func(r projectPickerRow) bool {
		if stays(r) {
			return false
		}
		if r.proj.ID != currentID && (room <= 0 || anyUsed && used[r.proj.ID] == 0) {
			return true
		}
		room--
		return false
	})
}

// projectPickerRows is what the picker lists: every match of a search on all
// devices, the projects of the device picked on the left, or the recent ones.
// With a single device there is nothing to pick on the left, so it lists all
// projects, the recent ones first.
func projectPickerRows(tx locales.Messages, hosts []agentProjectPickerHost, st *agentProjectPickerState, multiHost bool, currentID, query string) []projectPickerRow {
	q := strings.ToLower(strings.TrimSpace(query))
	switch {
	case q != "":
		rows := slices.DeleteFunc(allProjectPickerRows(hosts), func(r projectPickerRow) bool {
			for _, text := range []string{r.host.label, kit.ProjectDisplayName(tx, r.proj), r.proj.Name, r.proj.RootPath} {
				if strings.Contains(strings.ToLower(text), q) {
					return false
				}
			}
			return true
		})
		sortProjectPickerRows(rows, st.used, "")
		// Return opens the first match, so it is one that can be opened.
		slices.SortStableFunc(rows, func(a, b projectPickerRow) int {
			switch {
			case a.offline() == b.offline():
				return 0
			case b.offline():
				return -1
			}
			return 1
		})
		return rows
	case st.scopeServerID != "":
		for i := range hosts {
			if hosts[i].id == st.scopeServerID {
				return allProjectPickerRows(hosts[i : i+1])
			}
		}
		return nil
	case multiHost:
		return recentProjectPickerRows(hosts, st.used, st.kept, currentID)
	default:
		rows := allProjectPickerRows(hosts)
		sortProjectPickerRows(rows, st.used, currentID)
		return rows
	}
}

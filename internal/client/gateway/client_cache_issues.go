package gateway

import (
	"slices"
	"time"

	"kong/internal/agentproto"
	"kong/internal/clientcache"
	"kong/internal/pathfmt"
)

// The copy of each computer's tasks on this device: while a computer is out of
// reach, its tasks show as they were last seen (docs/specs/tasks.md 7).

// maxCachedClosedIssues is how many closed tasks of a computer the copy keeps,
// the last changed ones. All open ones are kept.
const maxCachedClosedIssues = 200

// issuesTimerKey names the pending save of a computer's tasks among the timers
// of the indexes, so it ends with them.
func issuesTimerKey(sid string) string { return "issues\x00" + sid }

// loadCachedIssues hands the copies to the app.
func (g *Manager) loadCachedIssues(st clientcache.Store, deliver func(func())) {
	all, err := st.LoadNodeIssues()
	if err != nil || len(all) == 0 {
		return
	}
	deliver(func() {
		for sid, issues := range all {
			g.host.ApplyCachedIssues(sid, issues)
		}
		g.host.InvalidateAllWindows()
	})
}

// SaveIssues keeps a copy of a computer's tasks, a moment after the last of
// several changes.
func (g *Manager) SaveIssues(serverID string, all []agentproto.IssueSummary) {
	if g == nil {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	g.rt.Cache.Mu.Lock()
	defer g.rt.Cache.Mu.Unlock()
	if g.rt.Cache.Store == nil {
		return
	}
	if g.rt.Cache.IndexTimers == nil {
		g.rt.Cache.IndexTimers = make(map[string]*time.Timer)
	}
	key := issuesTimerKey(sid)
	if prev := g.rt.Cache.IndexTimers[key]; prev != nil {
		prev.Stop()
	}
	g.rt.Cache.IndexTimers[key] = time.AfterFunc(clientCacheIndexSaveDebounce, func() {
		g.rt.Cache.Mu.Lock()
		st := g.rt.Cache.Store
		delete(g.rt.Cache.IndexTimers, key)
		g.rt.Cache.Mu.Unlock()
		if st != nil {
			_ = st.SaveNodeIssues(sid, issuesToCache(all))
		}
	})
}

// issuesToCache leaves out the closed tasks beyond maxCachedClosedIssues.
func issuesToCache(all []agentproto.IssueSummary) []agentproto.IssueSummary {
	sorted := slices.SortedFunc(slices.Values(all), func(a, b agentproto.IssueSummary) int { return int(b.UpdatedAtMs - a.UpdatedAtMs) })
	closed := 0
	return slices.DeleteFunc(sorted, func(s agentproto.IssueSummary) bool {
		if s.State == agentproto.IssueOpenState && s.DeletedAtMs == 0 && s.MovedTo == "" {
			return false
		}
		closed++
		return closed > maxCachedClosedIssues
	})
}

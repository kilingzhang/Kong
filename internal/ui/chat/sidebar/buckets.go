package sidebar

import (
	"time"

	"kong/internal/agentproto"
)

func (ctl *Controller) BucketsSignature() uint64 {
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
	mix(uint64(ctl.h.IndexRevision()))
	mix(uint64(ctl.h.IndexMutationSeq()))
	mix(uint64(ctl.h.GatewayStateRev()))
	mix(uint64(ctl.h.PendingRequestsRev()))
	mix(ctl.h.GitBranchCacheRev())
	mix(ctl.h.RoomsRev())
	mix(uint64(len(ctl.h.IndexSessions())))
	mix(uint64(len(ctl.search.ProjectFilterIDs)))
	mix(uint64(len(ctl.search.MachineFilterIDs)))
	// Order-independent hash for projectFilterIDs and machineFilterIDs maps.
	var filterXOR uint64
	for pid := range ctl.search.ProjectFilterIDs {
		var ph uint64 = 14695981039346656037
		for i := 0; i < len(pid); i++ {
			ph ^= uint64(pid[i])
			ph *= 1099511628211
		}
		filterXOR ^= ph
	}
	mix(filterXOR)
	var machineXOR uint64
	for sid := range ctl.search.MachineFilterIDs {
		var sh uint64 = 14695981039346656037
		for i := 0; i < len(sid); i++ {
			sh ^= uint64(sid[i])
			sh *= 1099511628211
		}
		machineXOR ^= sh
	}
	mix(machineXOR)
	groups := ctl.h.SidebarSessionGroups()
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
	mix(ctl.h.ConfirmedOfflineRemoteHostsHash())
	sessions := ctl.h.IndexSessions()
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
func (ctl *Controller) FamilyBuckets(now time.Time) (working, pinned, recents, scheduled, older, settled []SessionFamily, anyRunning bool) {
	sig := ctl.BucketsSignature()
	ageMin := now.Unix() / 60
	cache := &ctl.shelves.SidebarBucketsCache
	if cache.Valid && cache.Sig == sig {
		if cache.AgeMinute != ageMin {
			cache.RecentsFamilies, cache.OlderFamilies = ctl.SplitRecentsFamiliesByAge(now, cache.RecentsAllFamilies)
			cache.Recents = flattenFamilies(cache.RecentsFamilies)
			cache.Older = flattenFamilies(cache.OlderFamilies)
			cache.AgeMinute = ageMin
		}
		return cache.WorkingFamilies, cache.PinnedFamilies, cache.RecentsFamilies, cache.ScheduledFamilies, cache.OlderFamilies, cache.SettledFamilies, cache.AnyRunning
	}
	working, pinned, recentsAll, scheduled, settled, anyRunning := ctl.ShelfFamilyBucketsFull()
	recents, older = ctl.SplitRecentsFamiliesByAge(now, recentsAll)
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
func (ctl *Controller) Buckets(now time.Time) (working, pinned, recents, scheduled, older, settled []agentproto.Session, anyRunning bool) {
	_, _, _, _, _, _, anyRunning = ctl.FamilyBuckets(now)
	cache := &ctl.shelves.SidebarBucketsCache
	return cache.Working, cache.Pinned, cache.Recents, cache.Scheduled, cache.Older, cache.Settled, anyRunning
}

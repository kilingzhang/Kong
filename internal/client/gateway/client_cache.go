package gateway

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pathfmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/clientcache"
)

const (
	clientCacheIndexSaveDebounce     = 1500 * time.Millisecond
	clientCacheSessionSaveDebounce   = 800 * time.Millisecond
	clientCacheStreamingSaveDebounce = 4 * time.Second
	// cachedHistoryBytes is how much of a chat its copy on this device holds:
	// the newest turns, up to this much. Older ones load again as the person
	// scrolls up, and a chat opened from its copy shows at once.
	cachedHistoryBytes = 4 << 20
)

type ClientCacheRuntime struct {
	Mu            sync.Mutex
	Store         clientcache.Store
	IndexTimers   map[string]*time.Timer
	SessionTimers map[string]*time.Timer
}

func (g *Manager) HasClientCacheStore() bool {
	if g == nil {
		return false
	}
	g.rt.Cache.Mu.Lock()
	ok := g.rt.Cache.Store != nil
	g.rt.Cache.Mu.Unlock()
	return ok
}

func (g *Manager) InitClientCache() {
	if g == nil || g.host.IsTestProcess() || g.IsInlineTestGateway() {
		return
	}
	dir := strings.TrimSpace(ClientDataDir())
	if dir == "" {
		return
	}
	dbPath := filepath.Join(dir, clientcache.FileName)
	if !g.host.IsDesktopPlatform() && g.host.IsRuntimeReady() {
		go g.initClientCacheAsync(dbPath)
		return
	}
	g.InitClientCacheAt(dbPath)
}

func (g *Manager) initClientCacheAsync(dbPath string) {
	if g == nil || strings.TrimSpace(dbPath) == "" {
		return
	}
	st, err := clientcache.Open(dbPath)
	if err != nil {
		return
	}
	if g.host.IsAllowQuit() {
		_ = st.Close()
		return
	}
	g.rt.Cache.Mu.Lock()
	if g.rt.Cache.Store != nil {
		_ = g.rt.Cache.Store.Close()
	}
	g.rt.Cache.Store = st
	g.rt.Cache.Mu.Unlock()

	g.loadCachedIssues(st, g.host.PostHubUIUpdate)
	entries, err := st.LoadNodeIndexes()
	if err != nil || len(entries) == 0 || g.host.IsAllowQuit() {
		return
	}
	g.host.PostHubUIUpdate(func() {
		if g.host.IsAllowQuit() {
			return
		}
		if g.applyLoadedNodeIndexes(entries) {
			g.RebuildMergedAgentIndex()
			g.host.SetAgentIndexLoaded(true)
			g.host.InvalidateAllWindows()
		}
	})
}

func (g *Manager) InitClientCacheAt(dbPath string) {
	if g == nil || strings.TrimSpace(dbPath) == "" {
		return
	}
	st, err := clientcache.Open(dbPath)
	if err != nil {
		return
	}
	g.rt.Cache.Mu.Lock()
	if g.rt.Cache.Store != nil {
		_ = g.rt.Cache.Store.Close()
	}
	g.rt.Cache.Store = st
	g.rt.Cache.Mu.Unlock()

	g.loadCachedIssues(st, func(apply func()) { apply() })
	entries, err := st.LoadNodeIndexes()
	if err != nil || len(entries) == 0 {
		return
	}
	if g.applyLoadedNodeIndexes(entries) {
		g.RebuildMergedAgentIndex()
		g.host.SetAgentIndexLoaded(true)
	}
}

func (g *Manager) applyLoadedNodeIndexes(entries []clientcache.CachedNodeIndex) bool {
	loadedAny := false
	var stale []string
	g.rt.Mu.Lock()
	if g.rt.Nodes == nil {
		g.rt.Nodes = make(map[string]*MeshNodeState, len(entries))
	}
	liveAuthoritative := g.rt.MeshSnapshotApplied
	var hostKeep map[string]bool
	if liveAuthoritative {
		hostKeep = make(map[string]bool, len(g.rt.Hosts))
		for _, h := range g.rt.Hosts {
			if hid := pathfmt.NormalizeServerID(h.ID); hid != "" && hid != LocalServerID {
				hostKeep[hid] = true
			}
		}
	}
	for _, entry := range entries {
		id := pathfmt.NormalizeServerID(entry.NodeID)
		if entry.Revision == 0 && len(entry.AgentIndex.Projects) == 0 && len(entry.AgentIndex.Sessions) == 0 {
			continue
		}
		if id == LocalServerID {
			if g.rt.LocalAgentIndex.Revision == 0 && len(g.rt.LocalAgentIndex.Projects) == 0 && len(g.rt.LocalAgentIndex.Sessions) == 0 {
				g.rt.LocalAgentIndex = entry.AgentIndex
				g.rt.LocalAgentInstance = strings.TrimSpace(entry.InstanceID)
				if strings.TrimSpace(g.srv.Status.InstanceID) == "" && strings.TrimSpace(entry.InstanceID) != "" {
					g.srv.Status.InstanceID = strings.TrimSpace(entry.InstanceID)
				}
				loadedAny = true
			}
			continue
		}
		node := g.rt.Nodes[id]
		if node == nil {
			if liveAuthoritative && !hostKeep[id] {
				stale = append(stale, id)
				continue
			}
			node = &MeshNodeState{ServerConnState: ServerConnState{Gen: 1}}
			g.rt.Nodes[id] = node
		}
		if node.AgentIndex.Revision == 0 && len(node.AgentIndex.Projects) == 0 && len(node.AgentIndex.Sessions) == 0 {
			node.AgentIndex = QualifyAgentIndex(id, entry.AgentIndex)
			if strings.TrimSpace(node.Summary.ID) == "" {
				node.Summary.ID = id
			}
			if strings.TrimSpace(node.Summary.InstanceID) == "" && strings.TrimSpace(entry.InstanceID) != "" {
				node.Summary.InstanceID = strings.TrimSpace(entry.InstanceID)
			}
			loadedAny = true
		}
	}
	g.rt.Mu.Unlock()
	if len(stale) > 0 {
		g.DeleteClientCacheNodes(stale...)
	}
	return loadedAny
}

// DeleteClientCacheNodes cancels any pending debounced saves for nodeIDs and
// removes their cached node indexes and sessions from client-cache.db.
func (g *Manager) DeleteClientCacheNodes(nodeIDs ...string) {
	if g == nil || len(nodeIDs) == 0 {
		return
	}
	ids := make([]string, 0, len(nodeIDs))
	seen := make(map[string]bool, len(nodeIDs))
	for _, raw := range nodeIDs {
		sid := pathfmt.NormalizeServerID(raw)
		if sid == "" || seen[sid] {
			continue
		}
		seen[sid] = true
		ids = append(ids, sid)
	}
	if len(ids) == 0 {
		return
	}
	g.rt.Cache.Mu.Lock()
	for _, sid := range ids {
		for _, key := range []string{sid, issuesTimerKey(sid)} {
			if t := g.rt.Cache.IndexTimers[key]; t != nil {
				t.Stop()
				delete(g.rt.Cache.IndexTimers, key)
			}
		}
	}
	for sessID, t := range g.rt.Cache.SessionTimers {
		ownerSID, _ := pathfmt.SplitServerEntityID(sessID)
		if seen[pathfmt.NormalizeServerID(ownerSID)] {
			if t != nil {
				t.Stop()
			}
			delete(g.rt.Cache.SessionTimers, sessID)
		}
	}
	st := g.rt.Cache.Store
	g.rt.Cache.Mu.Unlock()
	if st == nil {
		return
	}
	go func() {
		for _, sid := range ids {
			_ = st.DeleteNodeIndex(sid)
		}
	}()
}

func (g *Manager) CloseClientCache() {
	if g == nil {
		return
	}
	// Sessions with a pending debounced save are written synchronously before
	// the store closes, so quitting the app does not drop the latest view.
	g.rt.Cache.Mu.Lock()
	pending := make([]string, 0, len(g.rt.Cache.SessionTimers))
	for sid := range g.rt.Cache.SessionTimers {
		pending = append(pending, sid)
	}
	g.rt.Cache.Mu.Unlock()
	sort.Strings(pending)
	for _, sid := range pending {
		g.flushClientCacheSaveSessionOnMain(sid, true)
	}
	g.rt.Cache.Mu.Lock()
	for k, t := range g.rt.Cache.IndexTimers {
		if t != nil {
			t.Stop()
		}
		delete(g.rt.Cache.IndexTimers, k)
	}
	for k, t := range g.rt.Cache.SessionTimers {
		if t != nil {
			t.Stop()
		}
		delete(g.rt.Cache.SessionTimers, k)
	}
	st := g.rt.Cache.Store
	g.rt.Cache.Store = nil
	g.rt.Cache.Mu.Unlock()
	if st != nil {
		_ = st.Close()
	}
}

func (g *Manager) CurrentServerInstanceIDFor(serverID string) string {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == LocalServerID {
		return strings.TrimSpace(g.srv.Status.InstanceID)
	}
	g.rt.Mu.RLock()
	defer g.rt.Mu.RUnlock()
	if st := g.rt.Nodes[sid]; st != nil {
		return strings.TrimSpace(st.Summary.InstanceID)
	}
	return ""
}

func (g *Manager) ScheduleClientCacheSaveNodeIndex(serverID, instanceID string, snap agentproto.IndexSnapshot) {
	if g == nil || (snap.Revision == 0 && len(snap.Projects) == 0 && len(snap.Sessions) == 0) {
		return
	}
	g.rt.Cache.Mu.Lock()
	st := g.rt.Cache.Store
	if st == nil {
		g.rt.Cache.Mu.Unlock()
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if g.rt.Cache.IndexTimers == nil {
		g.rt.Cache.IndexTimers = make(map[string]*time.Timer)
	}
	if prev := g.rt.Cache.IndexTimers[sid]; prev != nil {
		prev.Stop()
	}
	inst := strings.TrimSpace(instanceID)
	g.rt.Cache.IndexTimers[sid] = time.AfterFunc(clientCacheIndexSaveDebounce, func() {
		g.rt.Cache.Mu.Lock()
		curStore := g.rt.Cache.Store
		delete(g.rt.Cache.IndexTimers, sid)
		g.rt.Cache.Mu.Unlock()
		if curStore == nil {
			return
		}
		wire := agentproto.ProjectIndexForWire(unqualifyAgentIndexForCache(sid, snap))
		wire.ArchivedSessions = nil
		_ = curStore.SaveNodeIndex(clientcache.CachedNodeIndex{
			NodeID:      sid,
			InstanceID:  inst,
			Revision:    wire.Revision,
			AgentIndex:  wire,
			UpdatedAtMs: time.Now().UnixMilli(),
		})
		// The list names every chat of that computer but the archived ones.
		// Copies of chats it no longer names go: most were deleted from
		// another device.
		listed := make(map[string]bool, len(wire.Sessions))
		for _, s := range wire.Sessions {
			listed[pathfmt.QualifyServerEntityID(sid, s.ID)] = true
		}
		if wire.Revision > 0 {
			_ = curStore.KeepSessions(sid, listed)
		}
	})
	g.rt.Cache.Mu.Unlock()
}

func unqualifyAgentIndexForCache(sid string, snap agentproto.IndexSnapshot) agentproto.IndexSnapshot {
	if sid == LocalServerID {
		return snap
	}
	out := snap
	if len(snap.Projects) > 0 {
		out.Projects = make([]agentproto.Project, len(snap.Projects))
		for i, p := range snap.Projects {
			_, p.ID = pathfmt.SplitServerEntityID(p.ID)
			out.Projects[i] = p
		}
	}
	if len(snap.Sessions) > 0 {
		out.Sessions = make([]agentproto.Session, len(snap.Sessions))
		for i, s := range snap.Sessions {
			_, s.ID = pathfmt.SplitServerEntityID(s.ID)
			_, s.ProjectID = pathfmt.SplitServerEntityID(s.ProjectID)
			if s.Lineage.ForkedFromID != "" {
				_, s.Lineage.ForkedFromID = pathfmt.SplitServerEntityID(s.Lineage.ForkedFromID)
			}
			if s.Lineage.ParentSessionID != "" {
				_, s.Lineage.ParentSessionID = pathfmt.SplitServerEntityID(s.Lineage.ParentSessionID)
			}
			if s.Lineage.SpawnedBySessionID != "" {
				_, s.Lineage.SpawnedBySessionID = pathfmt.SplitServerEntityID(s.Lineage.SpawnedBySessionID)
			}
			if s.Lineage.WakeParentSessionID != "" {
				_, s.Lineage.WakeParentSessionID = pathfmt.SplitServerEntityID(s.Lineage.WakeParentSessionID)
			}
			if s.SideChat != nil && s.SideChat.MergeBackSourceSessionID != "" {
				sc := s.SideChat.Clone()
				_, sc.MergeBackSourceSessionID = pathfmt.SplitServerEntityID(sc.MergeBackSourceSessionID)
				s.SideChat = sc
			}
			out.Sessions[i] = s
		}
	}
	return out
}

func (g *Manager) HydrateSessionFromClientCache(sessionID string) bool {
	if g == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	g.rt.Cache.Mu.Lock()
	st := g.rt.Cache.Store
	g.rt.Cache.Mu.Unlock()
	if st == nil {
		return false
	}
	cached, ok, err := st.LoadSession(sessionID)
	if err != nil || !ok || cached.Hydrate.Session.ID == "" {
		return false
	}
	hyd, repairTurns := sanitizeHydrateTransientOverlays(cached.Hydrate)
	return g.applyCachedSessionHydrate(sessionID, cached, hyd, repairTurns)
}

func (g *Manager) HydrateSessionFromClientCacheAsync(sessionID string, onDone func(hydrated bool)) {
	if g == nil || strings.TrimSpace(sessionID) == "" {
		if onDone != nil {
			onDone(false)
		}
		return
	}
	g.rt.Cache.Mu.Lock()
	st := g.rt.Cache.Store
	g.rt.Cache.Mu.Unlock()
	if st == nil {
		if onDone != nil {
			onDone(false)
		}
		return
	}
	sid := sessionID
	go func() {
		cached, ok, err := st.LoadSession(sid)
		if err != nil || !ok || cached.Hydrate.Session.ID == "" {
			g.host.PostHubUIUpdate(func() {
				if onDone != nil {
					onDone(false)
				}
			})
			return
		}
		hyd, repairTurns := sanitizeHydrateTransientOverlays(cached.Hydrate)
		g.host.PostHubUIUpdate(func() {
			sv := g.host.LookupSessionCore(sid)
			if sv != nil && sv.Hydration.Hydrated {
				if onDone != nil {
					onDone(true)
				}
				return
			}
			applied := g.applyCachedSessionHydrate(sid, cached, hyd, repairTurns)
			if onDone != nil {
				onDone(applied)
			}
		})
	}()
}

func (g *Manager) applyCachedSessionHydrate(sessionID string, cached clientcache.CachedSessionHydrate, hyd agentproto.HydrateResult, repairTurns map[string]bool) bool {
	if liveSess, ok := g.host.FindSession(sessionID); ok && liveSess.Status != "" && !liveSess.HasActiveWork() {
		// The live server index already reports this session settled; do not
		// flash a stale running state from an older mid-turn disk snapshot while
		// attach/replay catches up.
		if hyd.Session.Status == "running" || hyd.ActiveTurnID != "" {
			hyd.Session.Status = liveSess.Status
			hyd.Session.LastError = liveSess.LastError
			hyd.Session.LastErrorActionURL = liveSess.LastErrorActionURL
			hyd.Session.TurnStartedAt = nil
			hyd.Session.BackgroundTaskCount = 0
			hyd.Session.BackgroundWakeupPending = false
			hyd.Session.BackgroundTaskItemID = ""
			hyd.ActiveTurnID = ""
		}
	}
	cachedInst := strings.TrimSpace(cached.InstanceID)
	ownerSID, _ := pathfmt.SplitServerEntityID(sessionID)
	curInst := g.CurrentServerInstanceIDFor(ownerSID)
	sameEpoch := curInst != "" && curInst == cachedInst
	if !sameEpoch {
		hyd.LastSeq = 0
	}
	g.host.ApplyAgentHydrateResultWithOptions(hyd, false, true)
	sv := g.host.EnsureSessionCore(sessionID)
	sv.TurnCache.CachedServerInstanceID = cachedInst
	if sameEpoch && cached.LastSeq > 0 {
		sv.Hydration.NeedsHydrate = false
	} else {
		// Cached turns render immediately while attach runs with known_turns so
		// the server skips all unchanged settled turns.
		sv.Hydration.NeedsHydrate = true
	}
	if len(repairTurns) > 0 {
		// A transient overlay (for example an in-flight translation) cannot
		// resume from disk. Re-fetch those turns instead of letting known-turn
		// fingerprints trim them away and strand the stale state forever.
		if sv.Hydration.RepairTurns == nil {
			sv.Hydration.RepairTurns = make(map[string]bool, len(repairTurns))
		}
		for turnID := range repairTurns {
			sv.Hydration.RepairTurns[turnID] = true
		}
		sv.Hydration.NeedsHydrate = true
	}
	return true
}

// TransientOverlayStatus reports whether an overlay is a live progress marker
// that cannot outlive the process that produced it. Only in-flight translation
// emits one today.
func TransientOverlayStatus(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "translating")
}

// stripTransientOverlaysFromMap removes transient overlays from a cloned or
// mutable overlay map and reports whether any entry was removed.
func stripTransientOverlaysFromMap(m map[string]*agentproto.TurnItemOverlay) (map[string]*agentproto.TurnItemOverlay, bool) {
	if len(m) == 0 {
		return m, false
	}
	removed := false
	for pid, ov := range m {
		if ov == nil || !TransientOverlayStatus(ov.Status) {
			continue
		}
		delete(m, pid)
		removed = true
	}
	if len(m) == 0 {
		return nil, removed
	}
	return m, removed
}

// stripTransientOverlaysFromTurnItem removes transient overlays from a TurnItem
// copy that is about to be persisted or restored from disk. Returns whether any entry was removed.
func stripTransientOverlaysFromTurnItem(it *agentproto.TurnItem) bool {
	if it == nil {
		return false
	}
	var removedItem, removedAnswered bool
	it.ExtensionOverlays, removedItem = stripTransientOverlaysFromMap(it.ExtensionOverlays)
	if it.AnsweredInput != nil {
		it.AnsweredInput.ExtensionOverlays, removedAnswered = stripTransientOverlaysFromMap(it.AnsweredInput.ExtensionOverlays)
	}
	return removedItem || removedAnswered
}

// sanitizeHydrateTransientOverlays drops transient overlays from a disk-cached
// hydrate result and reports which turns must be re-fetched from the server so
// their authoritative overlay state replaces the discarded progress marker.
func sanitizeHydrateTransientOverlays(res agentproto.HydrateResult) (agentproto.HydrateResult, map[string]bool) {
	var repair map[string]bool
	for ti := range res.Turns {
		turn := &res.Turns[ti]
		for ii := range turn.Items {
			it := &turn.Items[ii]
			if !stripTransientOverlaysFromTurnItem(it) {
				continue
			}
			if repair == nil {
				repair = make(map[string]bool)
			}
			if turn.TurnID != "" {
				repair[turn.TurnID] = true
			}
		}
	}
	for i := range res.AnsweredInputs {
		res.AnsweredInputs[i].ExtensionOverlays, _ = stripTransientOverlaysFromMap(res.AnsweredInputs[i].ExtensionOverlays)
	}
	return res, repair
}

func (g *Manager) ScheduleClientCacheSaveSession(sessionID string) {
	if g == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	g.rt.Cache.Mu.Lock()
	if g.rt.Cache.Store == nil {
		g.rt.Cache.Mu.Unlock()
		return
	}
	if g.rt.Cache.SessionTimers == nil {
		g.rt.Cache.SessionTimers = make(map[string]*time.Timer)
	}
	if prev := g.rt.Cache.SessionTimers[sessionID]; prev != nil {
		prev.Stop()
	}
	sid := sessionID
	debounce := clientCacheSessionSaveDebounce
	if sv := g.host.LookupSessionCore(sid); sv != nil && (sv.Status == "running" || sv.ActiveTurnID != "") {
		debounce = clientCacheStreamingSaveDebounce
	}
	g.rt.Cache.SessionTimers[sid] = time.AfterFunc(debounce, func() {
		g.RunHubUIUpdate(func() {
			g.FlushClientCacheSaveSessionOnMain(sid)
		})
	})
	g.rt.Cache.Mu.Unlock()
}

func (g *Manager) FlushClientCacheSaveSessionOnMain(sessionID string) {
	g.flushClientCacheSaveSessionOnMain(sessionID, false)
}

// flushClientCacheSaveSessionOnMain persists one session view. syncWrite saves
// on the calling goroutine so CloseClientCache can finish before the store
// closes; otherwise the save runs in the background and a failure restores the
// dirty flag so the next flush retries it.
func (g *Manager) flushClientCacheSaveSessionOnMain(sessionID string, syncWrite bool) {
	g.rt.Cache.Mu.Lock()
	st := g.rt.Cache.Store
	timer := g.rt.Cache.SessionTimers[sessionID]
	if timer != nil {
		timer.Stop()
		delete(g.rt.Cache.SessionTimers, sessionID)
	}
	g.rt.Cache.Mu.Unlock()
	if st == nil {
		return
	}
	sv := g.host.LookupSessionCore(sessionID)
	if sv == nil || !sv.Hydration.Hydrated || len(sv.Items) == 0 || (timer == nil && !sv.CacheDirty) {
		return
	}
	sess, ok := g.host.FindSession(sessionID)
	if !ok || sess.ID == "" {
		return
	}
	hyd := buildCachedHydrateResultFromView(sv, sess)
	if len(hyd.Turns) == 0 {
		return
	}
	sv.CacheDirty = false
	ownerSID, _ := pathfmt.SplitServerEntityID(sessionID)
	inst := g.CurrentServerInstanceIDFor(ownerSID)
	entry := clientcache.CachedSessionHydrate{
		SessionID:   sessionID,
		ServerID:    ownerSID,
		InstanceID:  inst,
		LastSeq:     sv.LastSeq,
		UpdatedAtMs: time.Now().UnixMilli(),
		Hydrate:     hyd,
	}
	if syncWrite {
		if err := st.SaveSession(entry); err != nil {
			sv.CacheDirty = true
		}
		return
	}
	go func() {
		if err := st.SaveSession(entry); err != nil {
			g.RunHubUIUpdate(func() {
				if cur := g.host.LookupSessionCore(sessionID); cur != nil {
					cur.CacheDirty = true
				}
			})
		}
	}()
}

func (g *Manager) DeleteSessionFromClientCache(sessionID string) {
	if g == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	g.rt.Cache.Mu.Lock()
	if t := g.rt.Cache.SessionTimers[sessionID]; t != nil {
		t.Stop()
		delete(g.rt.Cache.SessionTimers, sessionID)
	}
	st := g.rt.Cache.Store
	g.rt.Cache.Mu.Unlock()
	if st != nil {
		go func() { _ = st.DeleteSession(sessionID) }()
	}
}

// firstCachedItem is where the copy of a chat begins: with the oldest turn that
// is still among its newest cachedHistoryBytes. Turns stay whole.
func firstCachedItem(items []*agentchat.RenderItem) int {
	first, turnID, size := 0, "", 0
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it == nil {
			continue
		}
		if it.TurnID != "" {
			if it.TurnID != turnID && size > cachedHistoryBytes {
				return first
			}
			first, turnID = i, it.TurnID
		}
		size += agentchat.HistoryItemBytes(it)
	}
	return 0
}

func buildCachedHydrateResultFromView(sv *agentchat.SessionCore, sess agentproto.Session) agentproto.HydrateResult {
	var turns []agentproto.HydrateTurn
	byTurn := make(map[string]int)
	var early []agentproto.TurnItem // events before the first turn
	first := firstCachedItem(sv.Items)
	for _, ri := range sv.Items[first:] {
		if ri == nil || ri.Optimistic {
			continue
		}
		if strings.TrimSpace(ri.TurnID) == "" {
			// What happened between two turns, such as an answered card, joins
			// the turn before it.
			switch item := turnItemFromRenderItem(ri); {
			case ri.Kind != "scheduler_event":
			case len(turns) == 0:
				early = append(early, item)
			default:
				turns[len(turns)-1].Items = append(turns[len(turns)-1].Items, item)
			}
			continue
		}
		idx, ok := byTurn[ri.TurnID]
		if !ok {
			status := ""
			if sv.TurnStatus != nil {
				status = sv.TurnStatus[ri.TurnID]
			}
			if status == "" {
				if ri.TurnID == sv.ActiveTurnID || !ri.Completed || ri.Status == "running" {
					status = "inProgress"
				} else {
					status = "completed"
				}
			}
			t := agentproto.HydrateTurn{
				TurnID:        ri.TurnID,
				Status:        status,
				StartedAtMs:   sv.Disclosures.TurnStartedAtMs[ri.TurnID],
				CompletedAtMs: sv.Disclosures.TurnCompletedAtMs[ri.TurnID],
				DurationMs:    sv.Disclosures.TurnDurationMs[ri.TurnID],
			}
			if state := sv.OlderPull.EarlierSteps[ri.TurnID]; state != nil {
				t.EarlierStepsBefore, t.ItemCount = state.Before, sv.TurnServerItemCount[ri.TurnID]
			}
			t.Items, early = early, nil
			idx = len(turns)
			byTurn[ri.TurnID] = idx
			turns = append(turns, t)
		}
		item := turnItemFromRenderItem(ri)
		stripTransientOverlaysFromTurnItem(&item)
		turns[idx].Items = append(turns[idx].Items, item)
	}
	hasEarlier := sv.Truncated || first > 0
	return agentproto.HydrateResult{
		Session:         sess,
		Turns:           turns,
		Truncated:       hasEarlier,
		HasEarlierTurns: &hasEarlier,
		ActiveTurnID:    sv.ActiveTurnID,
		LastSeq:         sv.LastSeq,
		AnsweredInputs:  answeredInputsFromView(sv),
		TokenUsage:      sv.TokenUsage,
		TurnDiff:        sv.TurnDiff,
		Goal:            agentchat.CloneThreadGoal(sv.Goal),
		Warnings:        slices.Clone(sv.Warnings),
		ModelReroute:    sv.ModelReroute,
	}
}

func answeredInputsFromView(sv *agentchat.SessionCore) []agentproto.AnsweredInputRecord {
	if sv == nil || len(sv.Disclosures.AnsweredUserInputs) == 0 {
		return nil
	}
	out := make([]agentproto.AnsweredInputRecord, 0, len(sv.Disclosures.AnsweredUserInputs))
	for id, rec := range sv.Disclosures.AnsweredUserInputs {
		var atMs int64
		if !rec.At.IsZero() {
			atMs = rec.At.UnixMilli()
		}
		var qsCopy []agentproto.PendingQuestion
		if len(rec.Questions) > 0 {
			qsCopy = make([]agentproto.PendingQuestion, len(rec.Questions))
			for i, q := range rec.Questions {
				qCopy := q
				if len(q.Options) > 0 {
					qCopy.Options = slices.Clone(q.Options)
				}
				qsCopy[i] = qCopy
			}
		}
		var ansCopy map[string][]string
		if len(rec.Answers) > 0 {
			ansCopy = make(map[string][]string, len(rec.Answers))
			for k, vals := range rec.Answers {
				ansCopy[k] = slices.Clone(vals)
			}
		}
		ovs, _ := stripTransientOverlaysFromMap(agentproto.CloneOverlayMap(rec.ExtensionOverlays))
		out = append(out, agentproto.AnsweredInputRecord{
			ID:                id,
			TurnID:            rec.TurnID,
			ItemID:            rec.ItemID,
			AtMs:              atMs,
			Questions:         qsCopy,
			Answers:           ansCopy,
			ExtensionOverlays: ovs,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AtMs != out[j].AtMs {
			return out[i].AtMs < out[j].AtMs
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func turnItemFromRenderItem(ri *agentchat.RenderItem) agentproto.TurnItem {
	var exitCode *int32
	if ri.ExitCode != nil {
		v := *ri.ExitCode
		exitCode = &v
	}
	return agentproto.TurnItem{
		ID:                  ri.ID,
		Kind:                ri.Kind,
		Phase:               ri.Phase,
		Source:              ri.Source,
		ProcessID:           ri.ProcessID,
		Text:                ri.Text,
		ThoughtSummary:      ri.ThoughtSummary,
		ThoughtText:         ri.ThoughtText,
		Command:             ri.Command,
		Cwd:                 ri.Cwd,
		Output:              ri.Output,
		ExitCode:            exitCode,
		Actions:             append([]agentproto.CommandActionMeta(nil), ri.Actions...),
		Changes:             append([]agentproto.FileChangeMeta(nil), ri.Changes...),
		ToolServer:          ri.ToolServer,
		ToolName:            ri.ToolName,
		McpApp:              ri.McpApp.Clone(),
		Query:               ri.Query,
		Status:              ri.Status,
		StartedAtMs:         ri.StartedAtMs,
		CompletedAtMs:       ri.CompletedAtMs,
		DurationMs:          ri.DurationMs,
		Attachments:         agentchat.CloneStrings(ri.Attachments),
		Media:               agentchat.CloneMedia(ri.Media),
		Skills:              agentchat.CloneSkills(ri.Skills),
		Mentions:            agentchat.CloneMentions(ri.Mentions),
		Citations:           agentchat.CloneCitations(ri.Citations),
		Subagents:           agentchat.CloneSubagents(ri.Subagents),
		SystemEvents:        agentproto.ClonePendingSystemEventSlice(ri.SystemEvents),
		ApprovalOutcome:     ri.ApprovalOutcome,
		HandlerAttribution:  ri.HandlerAttribution,
		CompactedFromTokens: ri.DetailMeta.CompactedFromTokens,
		CompactedToTokens:   ri.DetailMeta.CompactedToTokens,
		ScheduledTaskID:     ri.DetailMeta.ScheduledTaskID,
		ScheduledTaskTitle:  ri.DetailMeta.ScheduledTaskTitle,
		FreshContext:        ri.DetailMeta.FreshContext,
		DetailTruncated:     ri.DetailMeta.DetailTruncated,
		HasDetail:           ri.DetailMeta.HasDetail,
		FoundCount:          ri.DetailMeta.FoundCount,
		SchedulerEvent:      agentchat.CloneSchedulerEventMeta(ri.SchedulerEvent),
		AnsweredInput:       agentchat.CloneAnsweredInputRecord(ri.AnsweredInput),
		ExtensionOverlays:   agentproto.CloneOverlayMap(ri.ExtensionOverlays),
		ClientMessageID:     ri.ClientMessageID,
	}
}

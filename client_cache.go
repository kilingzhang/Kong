package main

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/client/cloudmesh"
	"kong/internal/clientcache"
)

const (
	clientCacheIndexSaveDebounce   = 1500 * time.Millisecond
	clientCacheSessionSaveDebounce = 800 * time.Millisecond
)

type clientCacheRuntime struct {
	mu            sync.Mutex
	store         clientcache.Store
	indexTimers   map[string]*time.Timer
	sessionTimers map[string]*time.Timer
}

func (a *app) initClientCache() {
	if a == nil || cloudmesh.IsGoTestProcess() || a.isInlineTestGateway() {
		return
	}
	dir := strings.TrimSpace(clientDataDir())
	if dir == "" {
		return
	}
	a.initClientCacheAt(filepath.Join(dir, clientcache.FileName))
}

func (a *app) initClientCacheAt(dbPath string) {
	if a == nil || strings.TrimSpace(dbPath) == "" {
		return
	}
	st, err := clientcache.Open(dbPath)
	if err != nil {
		return
	}
	a.gw.cache.mu.Lock()
	if a.gw.cache.store != nil {
		_ = a.gw.cache.store.Close()
	}
	a.gw.cache.store = st
	a.gw.cache.mu.Unlock()

	entries, err := st.LoadNodeIndexes()
	if err != nil || len(entries) == 0 {
		return
	}
	loadedAny := false
	a.gw.mu.Lock()
	if a.gw.nodes == nil {
		a.gw.nodes = make(map[string]*meshNodeState, len(entries))
	}
	for _, entry := range entries {
		id := normalizeServerID(entry.NodeID)
		if entry.Revision == 0 && len(entry.AgentIndex.Projects) == 0 && len(entry.AgentIndex.Sessions) == 0 {
			continue
		}
		if id == localServerID {
			if a.gw.localAgentIndex.Revision == 0 {
				a.gw.localAgentIndex = entry.AgentIndex
				if strings.TrimSpace(a.server.status.InstanceID) == "" && strings.TrimSpace(entry.InstanceID) != "" {
					a.server.status.InstanceID = strings.TrimSpace(entry.InstanceID)
				}
				loadedAny = true
			}
			continue
		}
		node := a.gw.nodes[id]
		if node == nil {
			node = &meshNodeState{serverConnState: serverConnState{gen: 1}}
			a.gw.nodes[id] = node
		}
		if node.agentIndex.Revision == 0 {
			node.agentIndex = qualifyAgentIndex(id, entry.AgentIndex)
			if strings.TrimSpace(node.Summary.ID) == "" {
				node.Summary.ID = id
			}
			if strings.TrimSpace(node.Summary.InstanceID) == "" && strings.TrimSpace(entry.InstanceID) != "" {
				node.Summary.InstanceID = strings.TrimSpace(entry.InstanceID)
			}
			loadedAny = true
		}
	}
	a.gw.mu.Unlock()
	if loadedAny {
		a.rebuildMergedAgentIndex()
		a.agent.indexLoaded = true
	}
}

func (a *app) closeClientCache() {
	if a == nil {
		return
	}
	a.gw.cache.mu.Lock()
	for k, t := range a.gw.cache.indexTimers {
		if t != nil {
			t.Stop()
		}
		delete(a.gw.cache.indexTimers, k)
	}
	for k, t := range a.gw.cache.sessionTimers {
		if t != nil {
			t.Stop()
		}
		delete(a.gw.cache.sessionTimers, k)
	}
	st := a.gw.cache.store
	a.gw.cache.store = nil
	a.gw.cache.mu.Unlock()
	if st != nil {
		_ = st.Close()
	}
}

func (a *app) currentServerInstanceIDFor(serverID string) string {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return strings.TrimSpace(a.server.status.InstanceID)
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if st := a.gw.nodes[sid]; st != nil {
		return strings.TrimSpace(st.Summary.InstanceID)
	}
	return ""
}

func (a *app) scheduleClientCacheSaveNodeIndex(serverID, instanceID string, snap agentproto.IndexSnapshot) {
	if a == nil || (snap.Revision == 0 && len(snap.Projects) == 0 && len(snap.Sessions) == 0) {
		return
	}
	a.gw.cache.mu.Lock()
	st := a.gw.cache.store
	if st == nil {
		a.gw.cache.mu.Unlock()
		return
	}
	sid := normalizeServerID(serverID)
	if a.gw.cache.indexTimers == nil {
		a.gw.cache.indexTimers = make(map[string]*time.Timer)
	}
	if prev := a.gw.cache.indexTimers[sid]; prev != nil {
		prev.Stop()
	}
	inst := strings.TrimSpace(instanceID)
	a.gw.cache.indexTimers[sid] = time.AfterFunc(clientCacheIndexSaveDebounce, func() {
		a.gw.cache.mu.Lock()
		curStore := a.gw.cache.store
		delete(a.gw.cache.indexTimers, sid)
		a.gw.cache.mu.Unlock()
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
	})
	a.gw.cache.mu.Unlock()
}

func unqualifyAgentIndexForCache(sid string, snap agentproto.IndexSnapshot) agentproto.IndexSnapshot {
	if sid == localServerID {
		return snap
	}
	out := snap
	if len(snap.Projects) > 0 {
		out.Projects = make([]agentproto.Project, len(snap.Projects))
		for i, p := range snap.Projects {
			_, p.ID = splitServerEntityID(p.ID)
			out.Projects[i] = p
		}
	}
	if len(snap.Sessions) > 0 {
		out.Sessions = make([]agentproto.Session, len(snap.Sessions))
		for i, s := range snap.Sessions {
			_, s.ID = splitServerEntityID(s.ID)
			_, s.ProjectID = splitServerEntityID(s.ProjectID)
			if s.Lineage.ForkedFromID != "" {
				_, s.Lineage.ForkedFromID = splitServerEntityID(s.Lineage.ForkedFromID)
			}
			if s.Lineage.ParentSessionID != "" {
				_, s.Lineage.ParentSessionID = splitServerEntityID(s.Lineage.ParentSessionID)
			}
			if s.SideChat != nil && s.SideChat.MergeBackSourceSessionID != "" {
				sc := s.SideChat.Clone()
				_, sc.MergeBackSourceSessionID = splitServerEntityID(sc.MergeBackSourceSessionID)
				s.SideChat = sc
			}
			out.Sessions[i] = s
		}
	}
	return out
}

func (a *app) hydrateSessionFromClientCache(sessionID string) bool {
	if a == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	a.gw.cache.mu.Lock()
	st := a.gw.cache.store
	a.gw.cache.mu.Unlock()
	if st == nil {
		return false
	}
	cached, ok, err := st.LoadSession(sessionID)
	if err != nil || !ok || cached.Hydrate.Session.ID == "" {
		return false
	}
	hyd, repairTurns := sanitizeHydrateTransientOverlays(cached.Hydrate)
	if liveSess, ok := a.agentFindSession(sessionID); ok && liveSess.Status != "" && !liveSess.HasActiveWork() {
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
			hyd.ActiveTurnID = ""
		}
	}
	cachedInst := strings.TrimSpace(cached.InstanceID)
	ownerSID, _ := splitServerEntityID(sessionID)
	curInst := a.currentServerInstanceIDFor(ownerSID)
	sameEpoch := curInst != "" && curInst == cachedInst
	if !sameEpoch {
		hyd.LastSeq = 0
	}
	a.applyAgentHydrateResultWithOptions(hyd, false, true)
	sv := a.agent.ensureSessionView(sessionID)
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

// transientOverlayStatus reports whether an overlay is a live progress marker
// that cannot outlive the process that produced it. Only in-flight translation
// emits one today.
func transientOverlayStatus(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "translating")
}

// stripTransientOverlaysFromTurnItem removes transient overlays from a TurnItem
// copy that is about to be persisted or restored from disk.
func stripTransientOverlaysFromTurnItem(it *agentproto.TurnItem) {
	if it == nil || len(it.ExtensionOverlays) == 0 {
		return
	}
	for pid, ov := range it.ExtensionOverlays {
		if ov == nil || !transientOverlayStatus(ov.Status) {
			continue
		}
		delete(it.ExtensionOverlays, pid)
	}
	if len(it.ExtensionOverlays) == 0 {
		it.ExtensionOverlays = nil
	}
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
			if len(it.ExtensionOverlays) == 0 {
				continue
			}
			before := len(it.ExtensionOverlays)
			stripTransientOverlaysFromTurnItem(it)
			if len(it.ExtensionOverlays) == before {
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
	return res, repair
}

func (a *app) scheduleClientCacheSaveSession(sessionID string) {
	if a == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	a.gw.cache.mu.Lock()
	if a.gw.cache.store == nil {
		a.gw.cache.mu.Unlock()
		return
	}
	if a.gw.cache.sessionTimers == nil {
		a.gw.cache.sessionTimers = make(map[string]*time.Timer)
	}
	if prev := a.gw.cache.sessionTimers[sessionID]; prev != nil {
		prev.Stop()
	}
	sid := sessionID
	a.gw.cache.sessionTimers[sid] = time.AfterFunc(clientCacheSessionSaveDebounce, func() {
		a.runHubUIUpdate(func() {
			a.flushClientCacheSaveSessionOnMain(sid)
		})
	})
	a.gw.cache.mu.Unlock()
}

func (a *app) flushClientCacheSaveSessionOnMain(sessionID string) {
	a.gw.cache.mu.Lock()
	st := a.gw.cache.store
	delete(a.gw.cache.sessionTimers, sessionID)
	a.gw.cache.mu.Unlock()
	if st == nil {
		return
	}
	sv := a.agent.sessions[sessionID]
	if sv == nil || !sv.Hydration.Hydrated || len(sv.Items) == 0 {
		return
	}
	sess, ok := a.agentFindSession(sessionID)
	if !ok || sess.ID == "" {
		return
	}
	hyd := buildCachedHydrateResultFromView(sv, sess)
	if len(hyd.Turns) == 0 {
		return
	}
	sv.CacheDirty = false
	ownerSID, _ := splitServerEntityID(sessionID)
	inst := a.currentServerInstanceIDFor(ownerSID)
	entry := clientcache.CachedSessionHydrate{
		SessionID:   sessionID,
		ServerID:    ownerSID,
		InstanceID:  inst,
		LastSeq:     sv.LastSeq,
		UpdatedAtMs: time.Now().UnixMilli(),
		Hydrate:     hyd,
	}
	go func() {
		_ = st.SaveSession(entry)
	}()
}

func (a *app) deleteSessionFromClientCache(sessionID string) {
	if a == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	a.gw.cache.mu.Lock()
	if t := a.gw.cache.sessionTimers[sessionID]; t != nil {
		t.Stop()
		delete(a.gw.cache.sessionTimers, sessionID)
	}
	st := a.gw.cache.store
	a.gw.cache.mu.Unlock()
	if st != nil {
		go func() { _ = st.DeleteSession(sessionID) }()
	}
}

func buildCachedHydrateResultFromView(sv *agentSessionView, sess agentproto.Session) agentproto.HydrateResult {
	var turns []agentproto.HydrateTurn
	byTurn := make(map[string]int)
	for _, ri := range sv.Items {
		if ri == nil || ri.Optimistic || strings.TrimSpace(ri.TurnID) == "" {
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
			if om := sv.OlderPull.TurnOmitted[ri.TurnID]; om != nil && om.Count > 0 {
				t.ItemsTruncated = true
				t.OmittedItems = om.Count
				t.OmittedBefore = om.BeforeItemID
			}
			idx = len(turns)
			byTurn[ri.TurnID] = idx
			turns = append(turns, t)
		}
		item := turnItemFromRenderItem(ri)
		stripTransientOverlaysFromTurnItem(&item)
		turns[idx].Items = append(turns[idx].Items, item)
	}
	hasEarlier := sv.Truncated
	return agentproto.HydrateResult{
		Session:         sess,
		Turns:           turns,
		Truncated:       sv.Truncated,
		HasEarlierTurns: &hasEarlier,
		ActiveTurnID:    sv.ActiveTurnID,
		LastSeq:         sv.LastSeq,
		AnsweredInputs:  answeredInputsFromView(sv),
		TokenUsage:      sv.TokenUsage,
		TurnDiff:        sv.TurnDiff,
		Goal:            cloneThreadGoal(sv.Goal),
		Warnings:        slices.Clone(sv.Warnings),
		ModelReroute:    sv.ModelReroute,
	}
}

func answeredInputsFromView(sv *agentSessionView) []agentproto.AnsweredInputRecord {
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
		out = append(out, agentproto.AnsweredInputRecord{
			ID:        id,
			TurnID:    rec.TurnID,
			ItemID:    rec.ItemID,
			AtMs:      atMs,
			Questions: qsCopy,
			Answers:   ansCopy,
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

func turnItemFromRenderItem(ri *agentRenderItem) agentproto.TurnItem {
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
		Query:               ri.Query,
		Status:              ri.Status,
		StartedAtMs:         ri.StartedAtMs,
		CompletedAtMs:       ri.CompletedAtMs,
		DurationMs:          ri.DurationMs,
		Attachments:         agentchat.CloneStrings(ri.Attachments),
		Media:               agentchat.CloneMedia(ri.Media),
		Skills:              agentchat.CloneSkills(ri.Skills),
		Mentions:            agentchat.CloneMentions(ri.Mentions),
		Citations:           cloneAgentCitations(ri.Citations),
		Subagents:           cloneAgentSubagents(ri.Subagents),
		ApprovalOutcome:     ri.ApprovalOutcome,
		HandlerAttribution:  ri.HandlerAttribution,
		CompactedFromTokens: ri.DetailMeta.CompactedFromTokens,
		CompactedToTokens:   ri.DetailMeta.CompactedToTokens,
		ScheduledTaskID:     ri.DetailMeta.ScheduledTaskID,
		ScheduledTaskTitle:  ri.DetailMeta.ScheduledTaskTitle,
		FreshContext:        ri.DetailMeta.FreshContext,
		DetailTruncated:     ri.DetailMeta.DetailTruncated,
		HasDetail:           ri.DetailMeta.HasDetail,
		SchedulerEvent:      cloneSchedulerEventMeta(ri.SchedulerEvent),
		ArtifactCard:        ri.ArtifactCard.Clone(),
		ExtensionEvent:      ri.ExtensionEvent.Clone(),
		AnsweredInput:       cloneAgentAnsweredInputRecord(ri.AnsweredInput),
		ExtensionOverlays:   agentproto.CloneOverlayMap(ri.ExtensionOverlays),
	}
}

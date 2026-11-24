package main

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/agentsvc"
)

const (
	sessionDiskCacheVersion   = 1
	sessionCacheMaxFiles      = 64
	sessionCacheMaxTotalBytes = 32 << 20 // 32 MiB compressed
	hotSessionAttachLimit     = 6
	remotePrefetchMaxSessions = 4
	remotePrefetchIdleDelay   = 1200 * time.Millisecond
)

type sessionDiskCacheEntry struct {
	Version          int                    `json:"version"`
	SessionID        string                 `json:"session_id"`
	ServerInstanceID string                 `json:"server_instance_id,omitempty"`
	SessionUpdatedAt int64                  `json:"session_updated_at,omitempty"`
	SavedAtUnix      int64                  `json:"saved_at_unix"`
	Hydrate          agentsvc.HydrateResult `json:"hydrate"`
}

var (
	sessionCacheEvictMu   sync.Mutex
	sessionCacheLastEvict time.Time
)

func sessionCacheDir() string {
	p := strings.TrimSpace(preferencesPath())
	if p == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(p), "session_cache")
}

func sessionCacheFilePath(sessionID string) string {
	dir := sessionCacheDir()
	sid := strings.TrimSpace(sessionID)
	if dir == "" || sid == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(sid))
	return filepath.Join(dir, hex.EncodeToString(sum[:12])+".json.gz")
}

func (a *app) serverInstanceIDFor(serverID string) string {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return strings.TrimSpace(a.server.status.InstanceID)
	}
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	if st := a.hub.conns[sid]; st != nil {
		return strings.TrimSpace(st.status.InstanceID)
	}
	return ""
}

func loadSessionDiskCache(sessionID string) (sessionDiskCacheEntry, bool) {
	path := sessionCacheFilePath(sessionID)
	if path == "" {
		return sessionDiskCacheEntry{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return sessionDiskCacheEntry{}, false
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return sessionDiskCacheEntry{}, false
	}
	defer gr.Close()
	raw, err := io.ReadAll(io.LimitReader(gr, 4<<20))
	if err != nil {
		return sessionDiskCacheEntry{}, false
	}
	var entry sessionDiskCacheEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return sessionDiskCacheEntry{}, false
	}
	if entry.Version != sessionDiskCacheVersion || entry.SessionID != sessionID || entry.Hydrate.Session.ID == "" {
		return sessionDiskCacheEntry{}, false
	}
	return entry, true
}

func writeSessionDiskCache(entry sessionDiskCacheEntry) {
	path := sessionCacheFilePath(entry.SessionID)
	if path == "" {
		return
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".sess-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	gw, _ := gzip.NewWriterLevel(tmp, gzip.BestSpeed)
	_, wErr := gw.Write(raw)
	gzErr := gw.Close()
	chmodErr := tmp.Chmod(0600)
	closeErr := tmp.Close()
	if wErr != nil || gzErr != nil || chmodErr != nil || closeErr != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	maybeEvictSessionDiskCache(dir)
}

func maybeEvictSessionDiskCache(dir string) {
	sessionCacheEvictMu.Lock()
	if !sessionCacheLastEvict.IsZero() && time.Since(sessionCacheLastEvict) < 30*time.Second {
		sessionCacheEvictMu.Unlock()
		return
	}
	sessionCacheLastEvict = time.Now()
	sessionCacheEvictMu.Unlock()

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type cacheFile struct {
		path    string
		size    int64
		modTime time.Time
	}
	var files []cacheFile
	var totalBytes int64
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".json.gz") {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		totalBytes += info.Size()
		files = append(files, cacheFile{
			path:    filepath.Join(dir, de.Name()),
			size:    info.Size(),
			modTime: info.ModTime(),
		})
	}
	if len(files) <= sessionCacheMaxFiles && totalBytes <= sessionCacheMaxTotalBytes {
		return
	}
	// Evict oldest files first until both file count and byte budgets are satisfied.
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.Before(files[j].modTime)
	})
	remaining := len(files)
	for _, f := range files {
		if remaining <= sessionCacheMaxFiles && totalBytes <= sessionCacheMaxTotalBytes {
			break
		}
		if os.Remove(f.path) == nil {
			remaining--
			totalBytes -= f.size
		}
	}
}

func renderItemToTurnItem(ri *agentRenderItem) agentsvc.TurnItem {
	it := agentsvc.TurnItem{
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
		ToolServer:          ri.ToolServer,
		ToolName:            ri.ToolName,
		Query:               ri.Query,
		Status:              ri.Status,
		StartedAtMs:         ri.StartedAtMs,
		CompletedAtMs:       ri.CompletedAtMs,
		DurationMs:          ri.DurationMs,
		ApprovalOutcome:     ri.ApprovalOutcome,
		HandlerAttribution:  ri.HandlerAttribution,
		CompactedFromTokens: ri.CompactedFromTokens,
		CompactedToTokens:   ri.CompactedToTokens,
		DetailTruncated:     ri.DetailTruncated,
		HasDetail:           ri.HasDetail,
	}
	if ri.ExitCode != nil {
		v := *ri.ExitCode
		it.ExitCode = &v
	}
	if len(ri.Actions) > 0 {
		it.Actions = append([]agentsvc.CommandActionMeta(nil), ri.Actions...)
	}
	if len(ri.Changes) > 0 {
		it.Changes = append([]agentsvc.FileChangeMeta(nil), ri.Changes...)
	}
	if len(ri.Attachments) > 0 {
		it.Attachments = append([]string(nil), ri.Attachments...)
	}
	if len(ri.Media) > 0 {
		it.Media = append([]agentsvc.MediaInput(nil), ri.Media...)
	}
	if len(ri.Skills) > 0 {
		it.Skills = append([]agentsvc.SkillInput(nil), ri.Skills...)
	}
	if len(ri.Mentions) > 0 {
		it.Mentions = append([]agentsvc.MentionInput(nil), ri.Mentions...)
	}
	if ri.Citations != nil {
		cit := *ri.Citations
		if len(cit.Entries) > 0 {
			cit.Entries = append([]agentsvc.MemoryCitationEntryMeta(nil), cit.Entries...)
		}
		if len(cit.ThreadIDs) > 0 {
			cit.ThreadIDs = append([]string(nil), cit.ThreadIDs...)
		}
		it.Citations = &cit
	}
	if len(ri.Subagents) > 0 {
		it.Subagents = append([]agentsvc.SubagentStateMeta(nil), ri.Subagents...)
	}
	if ri.SchedulerEvent != nil {
		se := *ri.SchedulerEvent
		it.SchedulerEvent = &se
	}
	if ri.ArtifactCard != nil {
		ac := *ri.ArtifactCard
		it.ArtifactCard = &ac
	}
	if ri.ExtensionEvent != nil {
		ee := *ri.ExtensionEvent
		it.ExtensionEvent = &ee
	}
	if len(ri.ExtensionOverlays) > 0 {
		it.ExtensionOverlays = agentsvc.CloneOverlayMap(ri.ExtensionOverlays)
	}
	return it
}

func snapshotSessionViewToHydrateResult(sessionID string, sv *agentSessionView, sess agentsvc.Session) agentsvc.HydrateResult {
	if sess.ID == "" {
		sess.ID = sessionID
	}
	if sv.status != "" {
		sess.Status = sv.status
	}
	hasEarlier := sv.truncated
	res := agentsvc.HydrateResult{
		Session:         sess,
		Truncated:       sv.truncated,
		HasEarlierTurns: &hasEarlier,
		ActiveTurnID:    sv.activeTurnID,
		LastSeq:         sv.lastSeq,
		TurnDiff:        sv.turnDiff,
		ModelReroute:    sv.modelReroute,
	}
	if sv.tokenUsage != nil {
		tu := *sv.tokenUsage
		res.TokenUsage = &tu
	}
	if sv.goal != nil {
		res.Goal = cloneThreadGoal(sv.goal)
	}
	if len(sv.warnings) > 0 {
		res.Warnings = append([]string(nil), sv.warnings...)
	}
	if sv.promptSuggestion != nil &&
		strings.TrimSpace(sv.promptSuggestion.Text) != "" &&
		strings.TrimSpace(sv.promptSuggestion.TurnID) != "" &&
		sv.activeTurnID == "" &&
		sv.status == "idle" &&
		!sess.HasActiveWork() &&
		len(sv.queuedTurns) == 0 &&
		!sv.interrupted &&
		(sv.latestTurnID == "" || sv.latestTurnID == strings.TrimSpace(sv.promptSuggestion.TurnID)) {
		res.PromptSuggestion = &agentsvc.PromptSuggestion{
			TurnID: strings.TrimSpace(sv.promptSuggestion.TurnID),
			Text:   strings.TrimSpace(sv.promptSuggestion.Text),
		}
	}

	var turns []agentsvc.HydrateTurn
	turnIdxByID := make(map[string]int)
	for _, ri := range sv.items {
		if ri == nil || ri.optimistic {
			continue
		}
		tid := ri.TurnID
		idx, exists := turnIdxByID[tid]
		if !exists {
			status := ""
			if sv.turnStatus != nil {
				status = sv.turnStatus[tid]
			}
			if status == "" {
				if tid != "" && tid == sv.activeTurnID {
					status = "inProgress"
				} else {
					status = "completed"
				}
			}
			turn := agentsvc.HydrateTurn{
				TurnID:        tid,
				Status:        status,
				StartedAtMs:   sv.turnStartedAtMs[tid],
				DurationMs:    sv.turnDurationMs[tid],
				CompletedAtMs: sv.turnCompletedAtMs[tid],
			}
			if om := sv.turnOmitted[tid]; om != nil && om.Count > 0 {
				turn.ItemsTruncated = true
				turn.OmittedItems = om.Count
				turn.OmittedBefore = om.BeforeItemID
			}
			idx = len(turns)
			turnIdxByID[tid] = idx
			turns = append(turns, turn)
		}
		turns[idx].Items = append(turns[idx].Items, renderItemToTurnItem(ri))
	}
	res.Turns = turns
	return res
}

func (a *app) saveSessionDiskCacheAsync(sessionID string, sv *agentSessionView, sess agentsvc.Session) {
	if (!a.runtimeReady && !a.persistSettings) || sessionID == "" || sv == nil || !sv.hydrated {
		return
	}
	if len(sv.items) == 0 {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	instID := a.serverInstanceIDFor(ownerSID)
	if instID == "" {
		instID = sv.cachedServerInstanceID
	}
	if sess.ID == "" {
		if found, ok := a.agentFindSession(sessionID); ok {
			sess = found
		} else {
			sess.ID = sessionID
		}
	}
	snap := snapshotSessionViewToHydrateResult(sessionID, sv, sess)
	entry := sessionDiskCacheEntry{
		Version:          sessionDiskCacheVersion,
		SessionID:        sessionID,
		ServerInstanceID: instID,
		SessionUpdatedAt: sess.UpdatedAt,
		SavedAtUnix:      time.Now().Unix(),
		Hydrate:          snap,
	}
	sv.cachedServerInstanceID = instID
	if sess.UpdatedAt > 0 {
		sv.cachedSessionUpdatedAt = sess.UpdatedAt
	}
	sv.cacheDirty = false
	if a.runtimeReady {
		go writeSessionDiskCache(entry)
	} else {
		writeSessionDiskCache(entry)
	}
}

// hydrateSessionFromDiskCache restores a cached session snapshot from local disk
// in ~1ms so switching to any previously viewed or prefetched session renders
// immediately without a blank loading screen, then synchronizes incrementally.
func (a *app) hydrateSessionFromDiskCache(sessionID string) bool {
	if (!a.runtimeReady && !a.persistSettings) || sessionID == "" {
		return false
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.hydrated || len(sv.items) > 0 {
		return false
	}
	entry, ok := loadSessionDiskCache(sessionID)
	if !ok || len(entry.Hydrate.Turns) == 0 {
		return false
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	curInstID := a.serverInstanceIDFor(ownerSID)
	sameEpoch := curInstID != "" && entry.ServerInstanceID != "" && curInstID == entry.ServerInstanceID

	// Preserve authoritative sidebar session metadata when available and detect
	// out-of-band updates (e.g. another device/CLI updated an idle session while
	// LastSeq was 0 on the server) so we still render instantly from cache while
	// scheduling a lightweight known_turns incremental sync.
	staleMeta := false
	cachedSess := entry.Hydrate.Session
	if sess, found := a.agentFindSession(sessionID); found {
		if (sess.UpdatedAt > 0 && entry.SessionUpdatedAt > 0 && sess.UpdatedAt != entry.SessionUpdatedAt) ||
			sess.MessageCount != cachedSess.MessageCount ||
			(sess.Status != "" && cachedSess.Status != "" && sess.Status != cachedSess.Status) {
			staleMeta = true
		}
		entry.Hydrate.Session = sess
	}
	a.applyAgentHydrateResultWithOptions(entry.Hydrate, false, true)
	sv.cachedServerInstanceID = entry.ServerInstanceID
	sv.cachedSessionUpdatedAt = entry.SessionUpdatedAt
	if sameEpoch && !staleMeta {
		sv.lastSeq = entry.Hydrate.LastSeq
		sv.needsHydrate = false
	} else {
		sv.lastSeq = 0
		sv.needsHydrate = true
	}
	return true
}

// buildKnownTurnFingerprints summarizes the client's cached turns in chronological
// order so agent.session.attach can omit unchanged historical turns on re-hydration.
func buildKnownTurnFingerprints(sv *agentSessionView) []agentsvc.KnownTurnFingerprint {
	if sv == nil || len(sv.items) == 0 {
		return nil
	}
	type turnAcc struct {
		turnID    string
		itemCount int
		allDone   bool
	}
	var order []*turnAcc
	byID := make(map[string]*turnAcc)
	for _, ri := range sv.items {
		if ri == nil || ri.optimistic || strings.TrimSpace(ri.TurnID) == "" {
			continue
		}
		acc, ok := byID[ri.TurnID]
		if !ok {
			acc = &turnAcc{turnID: ri.TurnID, allDone: true}
			byID[ri.TurnID] = acc
			order = append(order, acc)
		}
		acc.itemCount++
		if !ri.Completed || ri.Status == "running" || ri.DetailTruncated {
			acc.allDone = false
		}
	}
	out := make([]agentsvc.KnownTurnFingerprint, 0, len(order))
	for _, acc := range order {
		if sv.turnOmitted != nil && sv.turnOmitted[acc.turnID] != nil && sv.turnOmitted[acc.turnID].Count > 0 {
			continue
		}
		status := ""
		if sv.turnStatus != nil {
			status = sv.turnStatus[acc.turnID]
		}
		if status == "" {
			if acc.turnID == sv.activeTurnID || !acc.allDone {
				status = "inProgress"
			} else {
				status = "completed"
			}
		}
		out = append(out, agentsvc.KnownTurnFingerprint{
			TurnID:    acc.turnID,
			Status:    status,
			ItemCount: acc.itemCount,
		})
	}
	return out
}

func (a *app) isSessionVisibleInWorkspace(sessionID string) bool {
	if sessionID == "" || a.layout == nil {
		return false
	}
	for _, win := range a.layout.Windows {
		if win == nil {
			continue
		}
		for _, layer := range win.Layers {
			if layer == nil || layer.Minimized {
				continue
			}
			var ids []string
			collectLeafBlockIDs(layer.Layout, &ids)
			for _, bid := range ids {
				blk := a.layout.Blocks[bid]
				if blk == nil {
					continue
				}
				if blk.SessionID == sessionID || slices.Contains(blk.SideChatTabs, sessionID) {
					return true
				}
			}
		}
	}
	return false
}

// agentSessionEventRequiresRedraw returns false for high-frequency streaming
// body events targeting background (non-visible) hot-cached sessions so server
// pushes keep local cache hot with zero wasted UI redraws.
func (a *app) agentSessionEventRequiresRedraw(ev agentsvc.SessionEvent) bool {
	if ev.SessionID == "" || a.isSessionVisibleInWorkspace(ev.SessionID) {
		return true
	}
	switch ev.Type {
	case "agent_delta",
		"reasoning_summary_delta",
		"reasoning_text_delta",
		"reasoning_summary_part",
		"command_output_delta",
		"file_change_delta",
		"plan_delta",
		"item_started",
		"item_completed",
		"turn_diff_updated",
		"token_usage_updated",
		"subagent_updated":
		return false
	default:
		return true
	}
}

// selectHotSessionsToDetach returns non-desired attached sessions that should be
// detached right now. Active running sessions and the MRU top hotSessionAttachLimit
// sessions per server stay subscribed in the background so server pushes keep
// their local client cache warm for 0ms switches.
func (a *app) selectHotSessionsToDetach(desired map[string]struct{}) []string {
	type candidate struct {
		sid        string
		lastViewed time.Time
	}
	byServer := make(map[string][]candidate)
	for sid := range a.agent.attached {
		if _, need := desired[sid]; need {
			continue
		}
		sv := a.agent.ensureSessionView(sid)
		// Never detach currently running sessions while app is live: keep receiving
		// background pushes into client cache (without redrawing hidden panes).
		if sv.status == "running" || sv.activeTurnID != "" {
			continue
		}
		if sess, ok := a.agentFindSession(sid); ok && (sess.Status == "running" || sess.HasActiveWork()) {
			continue
		}
		ownerSID, _ := splitServerEntityID(sid)
		byServer[ownerSID] = append(byServer[ownerSID], candidate{
			sid:        sid,
			lastViewed: sv.lastViewedAt,
		})
	}
	var toDetach []string
	for _, list := range byServer {
		if len(list) <= hotSessionAttachLimit {
			continue
		}
		sort.Slice(list, func(i, j int) bool {
			return list[i].lastViewed.After(list[j].lastViewed)
		})
		for _, evict := range list[hotSessionAttachLimit:] {
			toDetach = append(toDetach, evict.sid)
		}
	}
	return toDetach
}

// scheduleRemoteSessionPrefetch warms the client memory and disk cache for the
// most-recently-active sessions on serverID one at a time when the connection
// is idle (yielding immediately whenever a foreground session attach is active).
func (a *app) scheduleRemoteSessionPrefetch(serverID string) {
	if !a.runtimeReady {
		return
	}
	sid := normalizeServerID(serverID)
	if sid == localServerID || a.serverClientFor(sid) == nil {
		return
	}
	if a.agent.prefetchActive == nil {
		a.agent.prefetchActive = make(map[string]bool)
	}
	if a.agent.prefetchActive[sid] {
		return
	}
	a.agent.prefetchActive[sid] = true
	gen := a.serverGenFor(sid)

	time.AfterFunc(remotePrefetchIdleDelay, func() {
		mygo.RunOnMain(func() {
			a.runRemoteSessionPrefetchStep(sid, gen, 0)
		})
	})
}

func (a *app) runRemoteSessionPrefetchStep(serverID string, gen uint64, fetched int) {
	finish := func() {
		if a.agent.prefetchActive != nil {
			delete(a.agent.prefetchActive, serverID)
		}
	}
	if !a.runtimeReady || a.allowQuit || a.serverGenFor(serverID) != gen || a.serverClientFor(serverID) == nil {
		finish()
		return
	}
	if fetched >= remotePrefetchMaxSessions {
		finish()
		return
	}
	// Always yield to foreground session switches so background prefetch never
	// competes for P2P relay bandwidth.
	if a.hasInFlightRemoteAttachForServer(serverID, "") {
		time.AfterFunc(remotePrefetchIdleDelay, func() {
			mygo.RunOnMain(func() {
				a.runRemoteSessionPrefetchStep(serverID, gen, fetched)
			})
		})
		return
	}

	// Collect most-recently-updated active sessions for this remote host.
	var candidates []agentsvc.Session
	for _, s := range a.agent.index.Sessions {
		if s.IsHiddenChild() || s.ArchivedAt != nil {
			continue
		}
		if ownerSID, _ := splitServerEntityID(s.ID); ownerSID == serverID {
			candidates = append(candidates, s)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		iRun := candidates[i].Status == "running"
		jRun := candidates[j].Status == "running"
		if iRun != jRun {
			return iRun
		}
		return candidates[i].UpdatedAt > candidates[j].UpdatedAt
	})
	if len(candidates) > remotePrefetchMaxSessions {
		candidates = candidates[:remotePrefetchMaxSessions]
	}

	var target *agentsvc.Session
	for i := range candidates {
		sess := candidates[i]
		sv := a.agent.ensureSessionView(sess.ID)
		if sv.attachInFlight {
			continue
		}
		if !sv.hydrated {
			a.hydrateSessionFromDiskCache(sess.ID)
		}
		// Skip sessions already hydrated and matching the server's latest timestamp.
		if sv.hydrated && !sv.needsHydrate && sess.Status != "running" &&
			(sess.UpdatedAt == 0 || sv.cachedSessionUpdatedAt >= sess.UpdatedAt) {
			continue
		}
		// Already subscribed hot/visible sessions receive live pushes automatically.
		if a.agent.attached[sess.ID] && sv.hydrated && !sv.needsHydrate {
			continue
		}
		target = &candidates[i]
		break
	}
	if target == nil {
		finish()
		return
	}

	sessionID := target.ID
	sv := a.agent.ensureSessionView(sessionID)
	sv.attachInFlight = true
	sv.attachOp++
	op := sv.attachOp
	hydrate := !sv.hydrated || sv.needsHydrate
	hasAfterSeq := !hydrate && sv.hydrated
	afterSeq := sv.lastSeq
	knownTurns := buildKnownTurnFingerprints(sv)
	wasAttached := a.agent.attached[sessionID]

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentAttachTimeoutForServer(serverID))
		defer cancel()
		var res agentsvc.HydrateResult
		reqParams := map[string]any{
			"session_id": sessionID,
			"hydrate":    hydrate,
		}
		if hasAfterSeq {
			reqParams["after_seq"] = afterSeq
			reqParams["batch_replay"] = true
		}
		if len(knownTurns) > 0 {
			reqParams["known_turns"] = knownTurns
		}
		_, rpcGen, err := a.callAgentRPCWithGeneration(ctx, serverID, "agent.session.attach", reqParams, &res)
		mygo.RunOnMain(func() {
			view := a.agent.ensureSessionView(sessionID)
			if view.attachOp == op {
				view.attachInFlight = false
			}
			expectedGen := gen
			if rpcGen != 0 {
				expectedGen = rpcGen
			}
			if a.serverGenFor(serverID) != expectedGen {
				finish()
				return
			}
			if err != nil {
				// Quietly stop prefetch pass on transient error; never flash UI error.
				finish()
				return
			}
			if hydrate || (hasAfterSeq && !res.Replayed) || len(res.Turns) > 0 || res.Truncated || res.IncrementalPrefixTurns > 0 {
				a.applyAgentHydrateResult(res)
			} else {
				for _, rev := range res.ReplayedEvents {
					a.applyAgentSessionEvent(rev)
				}
				a.applyAgentAttachResult(sessionID, res)
				if res.Session.ID != "" {
					a.saveSessionDiskCacheAsync(sessionID, view, res.Session)
				}
			}
			if !wasAttached && !a.agent.attached[sessionID] {
				// Keep hot running sessions subscribed for live pushes; detach idle prefetched ones.
				if target.Status == "running" {
					a.agent.attached[sessionID] = true
				} else {
					a.agentDetachSession(sessionID)
				}
			}
			if a.isSessionVisibleInWorkspace(sessionID) {
				a.invalidateAllWindows()
			}
			// Pace next background prefetch slightly so foreground interactivity stays snappy.
			time.AfterFunc(300*time.Millisecond, func() {
				mygo.RunOnMain(func() {
					a.runRemoteSessionPrefetchStep(serverID, gen, fetched+1)
				})
			})
		})
	}()
}

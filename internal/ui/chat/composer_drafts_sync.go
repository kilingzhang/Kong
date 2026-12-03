package chat

import (
	"kong/internal/ui/kit"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"strings"
	"time"
)

type composerDraftRPCMutation struct {
	qualifiedKey string
	nodeID       string
	Key          string
	put          bool
	Draft        agentproto.ComposerDraft
}

func persistedToAgentsvcDraft(d agentchat.PersistedDraft) agentproto.ComposerDraft {
	_, rawSession := kit.SplitServerEntityID(d.SessionID)
	_, rawProject := kit.SplitServerEntityID(d.ProjectID)
	return agentproto.ComposerDraft{
		Key:                      agentchat.UnqualifyComposerDraftKey(d.Key),
		SessionID:                rawSession,
		ProjectID:                rawProject,
		Draft:                    d.Draft,
		EngineOverride:           d.EngineOverride,
		ModelOverride:            d.ModelOverride,
		EffortOverride:           d.EffortOverride,
		SandboxOverride:          d.SandboxOverride,
		ContextWindowOverride:    d.ContextWindowOverride,
		AlwaysThinkingOverride:   prefs.CloneBoolPtr(d.AlwaysThinkingOverride),
		UltracodeOverride:        prefs.CloneBoolPtr(d.UltracodeOverride),
		ProviderInstanceOverride: d.ProviderInstanceOverride,
		Attachments:              agentchat.CloneStrings(d.Attachments),
		Media:                    agentchat.CloneMedia(d.Media),
		SelectedSkills:           agentchat.CloneSkills(d.SelectedSkills),
		Mentions:                 agentchat.CloneMentions(d.Mentions),
		ReqActiveID:              d.ReqActiveID,
		ReqQuestionIdx:           d.ReqQuestionIdx,
		ReqScopeSession:          d.ReqScopeSession,
		ReqDraftAnswers:          agentchat.CloneStringSliceMap(d.ReqDraftAnswers),
		ReqOtherSelected:         agentchat.CloneBoolMap(d.ReqOtherSelected),
		ReqOtherText:             agentchat.CloneStringMap(d.ReqOtherText),
		ReqMultiSelect:           agentchat.CloneBoolMap(d.ReqMultiSelect),
		UpdatedAtMs:              d.UpdatedAtMs,
	}
}

func draftKeyOwnerNodeID(key string, entry agentchat.PersistedDraft) string {
	if entry.SessionID != "" {
		sid, _ := kit.SplitServerEntityID(entry.SessionID)
		return sid
	}
	if entry.ProjectID != "" {
		sid, _ := kit.SplitServerEntityID(entry.ProjectID)
		return sid
	}
	if strings.HasPrefix(key, "sess:") {
		sid, _ := kit.SplitServerEntityID(strings.TrimPrefix(key, "sess:"))
		return sid
	}
	if strings.HasPrefix(key, "draft:") {
		sid, _ := kit.SplitServerEntityID(strings.TrimPrefix(key, "draft:"))
		return sid
	}
	return gateway.LocalServerID
}

func (a *Controller) drainComposerDraftRPCMutationsLocked(st *composerDraftsState) []composerDraftRPCMutation {
	ensureComposerDraftsLoadedLocked(st)
	if !st.Dirty && len(st.PendingKeys) == 0 {
		return nil
	}
	st.Dirty = false
	if len(st.PendingKeys) == 0 {
		return nil
	}
	if st.InFlightKeys == nil {
		st.InFlightKeys = make(map[string]int, len(st.PendingKeys))
	}
	ops := make([]composerDraftRPCMutation, 0, len(st.PendingKeys))
	for key, isPut := range st.PendingKeys {
		entry := st.Entries[key]
		op := composerDraftRPCMutation{
			qualifiedKey: key,
			nodeID:       draftKeyOwnerNodeID(key, entry),
			Key:          agentchat.UnqualifyComposerDraftKey(key),
			put:          isPut,
		}
		if isPut {
			op.Draft = persistedToAgentsvcDraft(entry)
		}
		st.InFlightKeys[key]++
		ops = append(ops, op)
	}
	clear(st.PendingKeys)
	return ops
}

func (a *Controller) finishComposerDraftRPCMutation(qualifiedKey string, wasPut, requeue bool) {
	if a == nil || qualifiedKey == "" {
		return
	}
	st := &a.State.ComposerDrafts
	st.WriteMu.Lock()
	if n := st.InFlightKeys[qualifiedKey]; n <= 1 {
		delete(st.InFlightKeys, qualifiedKey)
	} else {
		st.InFlightKeys[qualifiedKey] = n - 1
	}
	if requeue {
		if st.PendingKeys == nil {
			st.PendingKeys = make(map[string]bool)
		}
		if _, alreadyPending := st.PendingKeys[qualifiedKey]; !alreadyPending {
			st.PendingKeys[qualifiedKey] = wasPut
		}
		st.Dirty = true
	}
	st.WriteMu.Unlock()
}

func (a *Controller) sendComposerDraftRPCMutations(ctx context.Context, ops []composerDraftRPCMutation) {
	if len(ops) == 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	gw := a.gwMgr.Gateway()
	for _, op := range ops {
		if gw == nil || !a.gwMgr.HasControlBackendFor(op.nodeID) {
			a.finishComposerDraftRPCMutation(op.qualifiedKey, op.put, true)
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		var err error
		if op.put {
			_, _, err = a.gwMgr.CallNodeRaw(callCtx, op.nodeID, "draft.put", map[string]any{"draft": op.Draft})
		} else {
			_, _, err = a.gwMgr.CallNodeRaw(callCtx, op.nodeID, "draft.delete", map[string]any{"key": op.Key})
		}
		cancel()
		a.finishComposerDraftRPCMutation(op.qualifiedKey, op.put, err != nil)
	}
}

func (a *Controller) drainComposerDraftRPCMutationsIfRequested() []composerDraftRPCMutation {
	st := &a.State.ComposerDrafts
	st.WriteMu.Lock()
	defer st.WriteMu.Unlock()
	if !st.FlushRequested {
		st.RpcRunning = false
		return nil
	}
	st.FlushRequested = false
	ops := a.drainComposerDraftRPCMutationsLocked(st)
	if len(ops) == 0 {
		st.RpcRunning = false
		return nil
	}
	return ops
}

func (a *Controller) startComposerDraftFlushWorker() {
	if a == nil {
		return
	}
	st := &a.State.ComposerDrafts
	st.WriteMu.Lock()
	st.FlushRequested = true
	if st.RpcRunning {
		st.WriteMu.Unlock()
		return
	}
	if !a.Host.RuntimeReady() || a.gwMgr.IsInlineTestGateway() {
		st.FlushRequested = false
		ops := a.drainComposerDraftRPCMutationsLocked(st)
		st.WriteMu.Unlock()
		a.sendComposerDraftRPCMutations(context.Background(), ops)
		return
	}
	st.RpcRunning = true
	st.WriteMu.Unlock()
	a.gwMgr.RunAgentRPC(func() {
		for {
			ops := a.drainComposerDraftRPCMutationsIfRequested()
			if len(ops) == 0 {
				return
			}
			a.sendComposerDraftRPCMutations(context.Background(), ops)
		}
	})
}

func (a *Controller) FlushComposerDraftsAsync() {
	if a == nil {
		return
	}
	st := &a.State.ComposerDrafts
	st.WriteMu.Lock()
	if st.Timer != nil {
		st.Timer.Stop()
		st.Timer = nil
	}
	st.WriteMu.Unlock()
	a.startComposerDraftFlushWorker()
}

// FlushPendingComposerDraftsForServer flushes queued draft mutations owned by serverID once it comes online.
func (a *Controller) FlushPendingComposerDraftsForServer(serverID string) {
	if a == nil {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	st := &a.State.ComposerDrafts
	hasPending := false
	st.WriteMu.Lock()
	for key := range st.PendingKeys {
		if draftKeyOwnerNodeID(key, st.Entries[key]) == sid {
			hasPending = true
			break
		}
	}
	st.WriteMu.Unlock()
	if hasPending {
		a.FlushComposerDraftsAsync()
	}
}

// FlushComposerDraftsSync synchronously flushes open pane drafts before shutdown or relaunch.
func (a *Controller) FlushComposerDraftsSync(timeout time.Duration) {
	if a == nil {
		return
	}
	a.syncAllOpenPanesToComposerDrafts()
	st := &a.State.ComposerDrafts
	st.WriteMu.Lock()
	if st.Timer != nil {
		st.Timer.Stop()
		st.Timer = nil
	}
	ops := a.drainComposerDraftRPCMutationsLocked(st)
	st.WriteMu.Unlock()
	if len(ops) == 0 {
		return
	}
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	a.sendComposerDraftRPCMutations(ctx, ops)
}

func (a *Controller) hasPendingComposerDraftMutation(key string) bool {
	if a == nil || key == "" {
		return false
	}
	st := &a.State.ComposerDrafts
	st.WriteMu.Lock()
	defer st.WriteMu.Unlock()
	if _, pending := st.PendingKeys[key]; pending {
		return true
	}
	return st.InFlightKeys[key] > 0
}

func (a *Controller) isStaleComposerDraftEvent(key string, updatedAtMs int64) bool {
	if a == nil || key == "" || updatedAtMs <= 0 {
		return false
	}
	st := &a.State.ComposerDrafts
	st.WriteMu.Lock()
	defer st.WriteMu.Unlock()
	if localAt := st.LastLocalAtMs[key]; localAt > 0 && updatedAtMs < localAt {
		return true
	}
	if existing, ok := st.Entries[key]; ok && existing.UpdatedAtMs > updatedAtMs {
		return true
	}
	return false
}

// handleServerDraftChangedEvent applies live draft_changed updates broadcast by
// any mesh node so open composer panes stay synchronized across devices.
func (a *Controller) HandleServerDraftChangedEvent(nodeID string, raw json.RawMessage) {
	if a == nil || len(raw) == 0 {
		return
	}
	var ev agentproto.DraftEvent
	if err := json.Unmarshal(raw, &ev); err != nil || strings.TrimSpace(ev.Key) == "" {
		return
	}
	sid := pathfmt.NormalizeServerID(nodeID)
	qKey := agentchat.QualifyComposerDraftKey(sid, ev.Key)
	// Ignore stale server broadcasts while a local mutation for this key is
	// queued in the debounce buffer or still in flight to the server.
	if a.hasPendingComposerDraftMutation(qKey) {
		return
	}
	if ev.Action == "delete" || ev.Draft == nil {
		st := &a.State.ComposerDrafts
		st.WriteMu.Lock()
		ensureComposerDraftsLoadedLocked(st)
		delete(st.Entries, qKey)
		st.WriteMu.Unlock()
		a.applyLiveComposerDraftToOpenPanes(qKey, agentchat.PersistedDraft{}, false)
		return
	}
	d := *ev.Draft
	if a.isStaleComposerDraftEvent(qKey, d.UpdatedAtMs) {
		return
	}
	a.gwMgr.ApplyServerDraftUpdate(sid, ev.Key, d)
	if updated, ok := a.GetPersistedComposerDraft(qKey); ok {
		a.applyLiveComposerDraftToOpenPanes(qKey, updated, true)
	}
}

func (a *Controller) applyLiveComposerDraftToOpenPanes(key string, entry agentchat.PersistedDraft, hasEntry bool) {
	if a == nil || key == "" {
		return
	}
	changed := false
	if strings.HasPrefix(key, "sess:") {
		sessID := strings.TrimPrefix(key, "sess:")
		if sv := a.State.Sessions[sessID]; sv != nil {
			if hasEntry {
				applyPersistedDraftToSessionView(entry, sv)
			} else {
				applyPersistedDraftToSessionView(agentchat.PersistedDraft{}, sv)
				sv.SavedPane.HasSavedPaneState = false
			}
		}
	}
	target := agentchat.PersistedDraft{Key: key}
	if hasEntry {
		target = entry
	}
	wl := a.Host.EnsureLayout()
	for blockID, pv := range a.State.Panes {
		if pv == nil {
			continue
		}
		var blk *kit.UIBlock
		if wl != nil {
			blk = wl.Blocks[blockID]
		}
		if blk == nil || blk.Kind != kit.BlockKindAgentChat {
			continue
		}
		paneKey, _, _ := a.composerDraftKeyForPane(blk, pv, "")
		if paneKey != key {
			continue
		}
		curSnap := CaptureComposerDraftSnapshot(paneKey, pv)
		// Do not clobber unsaved local edits currently being typed in this pane.
		if !agentchat.DraftSnapshotsEqual(curSnap, pv.Citations.LastSyncedDraft) {
			continue
		}
		// Skip self-echoes / identical server broadcasts so active transient UI
		// (citation comment editor, trigger popups, selection highlights) is not reset.
		if persistedDraftMatchesPane(paneKey, target, pv) {
			pv.Citations.draftRestoredKey = key
			continue
		}
		if pv.Citations.CitationComment != nil || pv.TriggerUI.PendingTextReplace != nil {
			continue
		}
		ApplyPersistedDraftToPane(target, pv)
		pv.Citations.draftRestoredKey = key
		pv.Citations.LastSyncedDraft = CaptureComposerDraftSnapshot(key, pv)
		changed = true
	}
	if changed {
		a.Host.InvalidateAllWindows()
	}
}

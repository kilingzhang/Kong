package main

import (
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
	key          string
	put          bool
	draft        agentproto.ComposerDraft
}

func unqualifyComposerDraftKey(key string) string {
	k := strings.TrimSpace(key)
	if strings.HasPrefix(k, "sess:") {
		_, raw := splitServerEntityID(strings.TrimPrefix(k, "sess:"))
		if raw != "" {
			return "sess:" + raw
		}
	}
	if strings.HasPrefix(k, "draft:") {
		rest := strings.TrimPrefix(k, "draft:")
		if rest == "_default" {
			return "draft:_default"
		}
		_, raw := splitServerEntityID(rest)
		if raw != "" {
			return "draft:" + raw
		}
	}
	return k
}

func qualifyComposerDraftKey(serverID, key string) string {
	k := strings.TrimSpace(key)
	sid := normalizeServerID(serverID)
	if k == "" || sid == localServerID {
		return unqualifyComposerDraftKey(k)
	}
	if strings.HasPrefix(k, "sess:") {
		_, raw := splitServerEntityID(strings.TrimPrefix(k, "sess:"))
		if raw != "" {
			return "sess:" + qualifyServerEntityID(sid, raw)
		}
	}
	if strings.HasPrefix(k, "draft:") {
		rest := strings.TrimPrefix(k, "draft:")
		if rest == "_default" {
			return "draft:_default"
		}
		_, raw := splitServerEntityID(rest)
		if raw != "" {
			return "draft:" + qualifyServerEntityID(sid, raw)
		}
	}
	return k
}

func persistedToAgentsvcDraft(d agentchat.PersistedDraft) agentproto.ComposerDraft {
	_, rawSession := splitServerEntityID(d.SessionID)
	_, rawProject := splitServerEntityID(d.ProjectID)
	return agentproto.ComposerDraft{
		Key:                      unqualifyComposerDraftKey(d.Key),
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
		Attachments:              cloneAgentStrings(d.Attachments),
		Media:                    cloneAgentMedia(d.Media),
		SelectedSkills:           cloneAgentSkills(d.SelectedSkills),
		Mentions:                 cloneAgentMentions(d.Mentions),
		ReqActiveID:              d.ReqActiveID,
		ReqQuestionIdx:           d.ReqQuestionIdx,
		ReqScopeSession:          d.ReqScopeSession,
		ReqDraftAnswers:          cloneAgentStringSliceMap(d.ReqDraftAnswers),
		ReqOtherSelected:         cloneAgentBoolMap(d.ReqOtherSelected),
		ReqOtherText:             cloneAgentStringMap(d.ReqOtherText),
		ReqMultiSelect:           cloneAgentBoolMap(d.ReqMultiSelect),
		UpdatedAtMs:              d.UpdatedAtMs,
	}
}

func draftKeyOwnerNodeID(key string, entry agentchat.PersistedDraft) string {
	if entry.SessionID != "" {
		sid, _ := splitServerEntityID(entry.SessionID)
		return sid
	}
	if entry.ProjectID != "" {
		sid, _ := splitServerEntityID(entry.ProjectID)
		return sid
	}
	if strings.HasPrefix(key, "sess:") {
		sid, _ := splitServerEntityID(strings.TrimPrefix(key, "sess:"))
		return sid
	}
	if strings.HasPrefix(key, "draft:") {
		sid, _ := splitServerEntityID(strings.TrimPrefix(key, "draft:"))
		return sid
	}
	return localServerID
}

func (a *app) drainComposerDraftRPCMutationsLocked(st *composerDraftsState) []composerDraftRPCMutation {
	ensureComposerDraftsLoadedLocked(st)
	if !st.dirty && len(st.pendingKeys) == 0 {
		return nil
	}
	st.dirty = false
	if len(st.pendingKeys) == 0 {
		return nil
	}
	if st.inFlightKeys == nil {
		st.inFlightKeys = make(map[string]int, len(st.pendingKeys))
	}
	ops := make([]composerDraftRPCMutation, 0, len(st.pendingKeys))
	for key, isPut := range st.pendingKeys {
		entry := st.entries[key]
		op := composerDraftRPCMutation{
			qualifiedKey: key,
			nodeID:       draftKeyOwnerNodeID(key, entry),
			key:          unqualifyComposerDraftKey(key),
			put:          isPut,
		}
		if isPut {
			op.draft = persistedToAgentsvcDraft(entry)
		}
		st.inFlightKeys[key]++
		ops = append(ops, op)
	}
	clear(st.pendingKeys)
	return ops
}

func (a *app) finishComposerDraftRPCMutation(qualifiedKey string) {
	if a == nil || qualifiedKey == "" {
		return
	}
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	if n := st.inFlightKeys[qualifiedKey]; n <= 1 {
		delete(st.inFlightKeys, qualifiedKey)
	} else {
		st.inFlightKeys[qualifiedKey] = n - 1
	}
	st.writeMu.Unlock()
}

func (a *app) sendComposerDraftRPCMutations(ops []composerDraftRPCMutation) {
	if len(ops) == 0 {
		return
	}
	gw := a.gateway()
	for _, op := range ops {
		if gw != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			if op.put {
				_, _, _ = a.callNodeRaw(ctx, op.nodeID, "draft.put", map[string]any{"draft": op.draft})
			} else {
				_, _, _ = a.callNodeRaw(ctx, op.nodeID, "draft.delete", map[string]any{"key": op.key})
			}
			cancel()
		}
		a.finishComposerDraftRPCMutation(op.qualifiedKey)
	}
}

func (a *app) drainComposerDraftRPCMutationsIfRequested() []composerDraftRPCMutation {
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	if !st.flushRequested {
		st.rpcRunning = false
		return nil
	}
	st.flushRequested = false
	ops := a.drainComposerDraftRPCMutationsLocked(st)
	if len(ops) == 0 {
		st.rpcRunning = false
		return nil
	}
	return ops
}

func (a *app) startComposerDraftFlushWorker() {
	if a == nil {
		return
	}
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	st.flushRequested = true
	if st.rpcRunning {
		st.writeMu.Unlock()
		return
	}
	if !a.winLifecycle.runtimeReady || a.isInlineTestGateway() {
		st.flushRequested = false
		ops := a.drainComposerDraftRPCMutationsLocked(st)
		st.writeMu.Unlock()
		a.sendComposerDraftRPCMutations(ops)
		return
	}
	st.rpcRunning = true
	st.writeMu.Unlock()
	a.runAgentRPC(func() {
		for {
			ops := a.drainComposerDraftRPCMutationsIfRequested()
			if len(ops) == 0 {
				return
			}
			a.sendComposerDraftRPCMutations(ops)
		}
	})
}

func (a *app) flushComposerDraftsAsync() {
	if a == nil {
		return
	}
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
	st.writeMu.Unlock()
	a.startComposerDraftFlushWorker()
}

func (a *app) hasPendingComposerDraftMutation(key string) bool {
	if a == nil || key == "" {
		return false
	}
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	if _, pending := st.pendingKeys[key]; pending {
		return true
	}
	return st.inFlightKeys[key] > 0
}

func (a *app) isStaleComposerDraftEvent(key string, updatedAtMs int64) bool {
	if a == nil || key == "" || updatedAtMs <= 0 {
		return false
	}
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	if localAt := st.lastLocalAtMs[key]; localAt > 0 && updatedAtMs < localAt {
		return true
	}
	if existing, ok := st.entries[key]; ok && existing.UpdatedAtMs > updatedAtMs {
		return true
	}
	return false
}

// handleServerDraftChangedEvent applies live draft_changed updates broadcast by
// any mesh node so open composer panes stay synchronized across devices.
func (a *app) handleServerDraftChangedEvent(nodeID string, raw json.RawMessage) {
	if a == nil || len(raw) == 0 {
		return
	}
	var ev agentproto.DraftEvent
	if err := json.Unmarshal(raw, &ev); err != nil || strings.TrimSpace(ev.Key) == "" {
		return
	}
	sid := normalizeServerID(nodeID)
	qKey := qualifyComposerDraftKey(sid, ev.Key)
	// Ignore stale server broadcasts while a local mutation for this key is
	// queued in the debounce buffer or still in flight to the server.
	if a.hasPendingComposerDraftMutation(qKey) {
		return
	}
	if ev.Action == "delete" || ev.Draft == nil {
		st := &a.agent.composerDrafts
		st.writeMu.Lock()
		ensureComposerDraftsLoadedLocked(st)
		delete(st.entries, qKey)
		st.writeMu.Unlock()
		a.applyLiveComposerDraftToOpenPanes(qKey, agentchat.PersistedDraft{}, false)
		return
	}
	d := *ev.Draft
	if a.isStaleComposerDraftEvent(qKey, d.UpdatedAtMs) {
		return
	}
	a.applyServerDraftsSnapshot(sid, map[string]agentproto.ComposerDraft{ev.Key: d})
	if updated, ok := a.getPersistedComposerDraft(qKey); ok {
		a.applyLiveComposerDraftToOpenPanes(qKey, updated, true)
	}
}

func (a *app) applyLiveComposerDraftToOpenPanes(key string, entry agentchat.PersistedDraft, hasEntry bool) {
	if a == nil || key == "" {
		return
	}
	changed := false
	if strings.HasPrefix(key, "sess:") {
		sessID := strings.TrimPrefix(key, "sess:")
		if sv := a.agent.sessions[sessID]; sv != nil {
			if hasEntry {
				applyPersistedDraftToSessionView(entry, sv)
			} else {
				applyPersistedDraftToSessionView(agentchat.PersistedDraft{}, sv)
				sv.savedPane.hasSavedPaneState = false
			}
		}
	}
	target := agentchat.PersistedDraft{Key: key}
	if hasEntry {
		target = entry
	}
	wl := a.ensureLayout()
	for blockID, pv := range a.agent.panes {
		if pv == nil {
			continue
		}
		var blk *UIBlock
		if wl != nil {
			blk = wl.Blocks[blockID]
		}
		if blk == nil || blk.Kind != blockKindAgentChat {
			continue
		}
		paneKey, _, _ := a.composerDraftKeyForPane(blk, pv, "")
		if paneKey != key {
			continue
		}
		curSnap := captureComposerDraftSnapshot(paneKey, pv)
		// Do not clobber unsaved local edits currently being typed in this pane.
		if !agentchat.DraftSnapshotsEqual(curSnap, pv.citations.lastSyncedDraft) {
			continue
		}
		// Skip self-echoes / identical server broadcasts so active transient UI
		// (citation comment editor, trigger popups, selection highlights) is not reset.
		if persistedDraftMatchesPane(paneKey, target, pv) {
			pv.citations.draftRestoredKey = key
			continue
		}
		if pv.citations.citationComment != nil || pv.triggerUI.pendingTextReplace != nil {
			continue
		}
		applyPersistedDraftToPane(target, pv)
		pv.citations.draftRestoredKey = key
		pv.citations.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
		changed = true
	}
	if changed {
		a.invalidateAllWindows()
	}
}

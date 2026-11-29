package main

import (
	"kong/internal/client/prefs"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/client/agentchat"
)

const (
	composerDraftsMaxEntries   = 256
	composerDraftFlushDebounce = 250 * time.Millisecond
)

type composerDraftsState struct {
	loaded         bool
	entries        map[string]agentchat.PersistedDraft
	pendingKeys    map[string]bool  // keys waiting to be flushed (true=put, false=delete)
	inFlightKeys   map[string]int   // in-flight RPC mutation count per qualified key
	lastLocalAtMs  map[string]int64 // strictly monotonic local write timestamp per qualified key
	rpcRunning     bool
	flushRequested bool
	dirty          bool
	timer          *time.Timer
	writeMu        sync.Mutex
	nowFn          func() time.Time
}

func (a *app) composerDraftsNow() time.Time {
	if a != nil && a.agent.composerDrafts.nowFn != nil {
		return a.agent.composerDrafts.nowFn()
	}
	return time.Now()
}

func ensureComposerDraftsLoadedLocked(st *composerDraftsState) {
	if st == nil || st.loaded {
		return
	}
	st.loaded = true
	if st.entries == nil {
		st.entries = make(map[string]agentchat.PersistedDraft)
	}
	if st.pendingKeys == nil {
		st.pendingKeys = make(map[string]bool)
	}
	if st.inFlightKeys == nil {
		st.inFlightKeys = make(map[string]int)
	}
	if st.lastLocalAtMs == nil {
		st.lastLocalAtMs = make(map[string]int64)
	}
}

func (a *app) getPersistedComposerDraft(key string) (agentchat.PersistedDraft, bool) {
	if a == nil || key == "" {
		return agentchat.PersistedDraft{}, false
	}
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	ensureComposerDraftsLoadedLocked(st)
	d, ok := st.entries[key]
	if ok {
		d = agentchat.CloneDraft(d)
	}
	st.writeMu.Unlock()
	return d, ok
}

func agentPaneHasRequestDraft(pv *agentPaneView) bool {
	if pv == nil {
		return false
	}
	return len(pv.reqDeck.reqDraftAnswers) > 0 ||
		len(pv.reqDeck.reqOtherSelected) > 0 ||
		len(pv.reqDeck.reqOtherText) > 0 ||
		len(pv.reqDeck.reqMultiSelect) > 0
}

func agentPaneHasPersistableDraft(pv *agentPaneView) bool {
	if pv == nil {
		return false
	}
	return pv.draft != "" ||
		len(pv.attachments) > 0 ||
		len(pv.media) > 0 ||
		len(pv.selectedSkills) > 0 ||
		len(pv.mentions) > 0 ||
		agentPaneHasRequestDraft(pv)
}

func captureComposerDraftSnapshot(key string, pv *agentPaneView) agentchat.DraftSnapshot {
	if pv == nil {
		return agentchat.DraftSnapshot{Key: key}
	}
	return agentchat.DraftSnapshot{
		Key:                      key,
		Draft:                    pv.draft,
		EngineOverride:           pv.pickerUI.engineOverride,
		ModelOverride:            pv.pickerUI.modelOverride,
		EffortOverride:           pv.pickerUI.effortOverride,
		SandboxOverride:          pv.pickerUI.sandboxOverride,
		ContextWindowOverride:    pv.pickerUI.contextWindowOverride,
		AlwaysThinkingOverride:   prefs.CloneBoolPtr(pv.alwaysThinkingOverride),
		UltracodeOverride:        prefs.CloneBoolPtr(pv.ultracodeOverride),
		ProviderInstanceOverride: pv.providerInstanceOverride,
		Attachments:              cloneAgentStrings(pv.attachments),
		Media:                    cloneAgentMedia(pv.media),
		SelectedSkills:           cloneAgentSkills(pv.selectedSkills),
		Mentions:                 cloneAgentMentions(pv.mentions),
		ReqActiveID:              pv.reqDeck.reqActiveID,
		ReqQuestionIdx:           pv.reqDeck.reqQuestionIdx,
		ReqScopeSession:          pv.reqDeck.reqScopeSession,
		ReqDraftAnswers:          cloneAgentStringSliceMap(pv.reqDeck.reqDraftAnswers),
		ReqOtherSelected:         cloneAgentBoolMap(pv.reqDeck.reqOtherSelected),
		ReqOtherText:             cloneAgentStringMap(pv.reqDeck.reqOtherText),
		ReqMultiSelect:           cloneAgentBoolMap(pv.reqDeck.reqMultiSelect),
	}
}

func buildPersistedComposerDraftFromPane(key, sessionID, projectID string, pv *agentPaneView, nowMs int64) (agentchat.PersistedDraft, bool) {
	if !agentPaneHasPersistableDraft(pv) {
		return agentchat.PersistedDraft{}, false
	}
	d := agentchat.PersistedDraft{
		Key:              key,
		SessionID:        sessionID,
		ProjectID:        projectID,
		Draft:            pv.draft,
		SandboxOverride:  pv.pickerUI.sandboxOverride,
		Attachments:      cloneAgentStrings(pv.attachments),
		Media:            cloneAgentMedia(pv.media),
		SelectedSkills:   cloneAgentSkills(pv.selectedSkills),
		Mentions:         cloneAgentMentions(pv.mentions),
		ReqActiveID:      pv.reqDeck.reqActiveID,
		ReqQuestionIdx:   pv.reqDeck.reqQuestionIdx,
		ReqScopeSession:  pv.reqDeck.reqScopeSession,
		ReqDraftAnswers:  cloneAgentStringSliceMap(pv.reqDeck.reqDraftAnswers),
		ReqOtherSelected: cloneAgentBoolMap(pv.reqDeck.reqOtherSelected),
		ReqOtherText:     cloneAgentStringMap(pv.reqDeck.reqOtherText),
		ReqMultiSelect:   cloneAgentBoolMap(pv.reqDeck.reqMultiSelect),
		UpdatedAtMs:      nowMs,
	}
	// Unbound New Session drafts keep engine/model/effort/Claude options in prefs.ComposerPreferences;
	// bound sessions persist explicit composer overrides alongside the draft.
	if sessionID != "" {
		d.EngineOverride = pv.pickerUI.engineOverride
		d.ModelOverride = pv.pickerUI.modelOverride
		d.EffortOverride = pv.pickerUI.effortOverride
		d.ContextWindowOverride = pv.pickerUI.contextWindowOverride
		d.AlwaysThinkingOverride = prefs.CloneBoolPtr(pv.alwaysThinkingOverride)
		d.UltracodeOverride = prefs.CloneBoolPtr(pv.ultracodeOverride)
		d.ProviderInstanceOverride = pv.providerInstanceOverride
	}
	return d, true
}

func buildPersistedComposerDraftFromSessionView(sessionID string, sv *agentSessionView, nowMs int64) (agentchat.PersistedDraft, bool) {
	if sv == nil || sessionID == "" {
		return agentchat.PersistedDraft{}, false
	}
	tmp := &agentPaneView{
		draft:                    sv.savedPane.savedDraft,
		alwaysThinkingOverride:   prefs.CloneBoolPtr(sv.savedPane.savedAlwaysThinkingOverride),
		ultracodeOverride:        prefs.CloneBoolPtr(sv.savedPane.savedUltracodeOverride),
		providerInstanceOverride: sv.savedPane.savedProviderInstanceOverride,
		attachments:              sv.savedPane.savedAttachments,
		media:                    sv.savedPane.savedMedia,
		selectedSkills:           sv.savedPane.savedSelectedSkills,
		mentions:                 sv.savedPane.savedMentions,
		pickerUI: paneModelPickerState{
			engineOverride:        sv.savedPane.savedEngineOverride,
			modelOverride:         sv.savedPane.savedModelOverride,
			effortOverride:        sv.savedPane.savedEffortOverride,
			sandboxOverride:       sv.savedPane.savedSandboxOverride,
			contextWindowOverride: sv.savedPane.savedContextWindowOverride,
		},
		reqDeck: paneReqDeckInputState{
			reqQuestionIdx:   sv.savedPane.savedReqQuestionIdx,
			reqActiveID:      sv.savedPane.savedReqActiveID,
			reqScopeSession:  sv.savedPane.savedReqScopeSession,
			reqDraftAnswers:  sv.savedPane.savedReqDraftAnswers,
			reqOtherSelected: sv.savedPane.savedReqOtherSelected,
			reqOtherText:     sv.savedPane.savedReqOtherText,
			reqMultiSelect:   sv.savedPane.savedReqMultiSelect,
		},
	}
	return buildPersistedComposerDraftFromPane(agentchat.SessionDraftKey(sessionID), sessionID, "", tmp, nowMs)
}

func applyPersistedDraftFieldsToPane(d agentchat.PersistedDraft, pv *agentPaneView) {
	if pv == nil {
		return
	}
	pv.draft = d.Draft
	if d.SessionID != "" {
		if d.EngineOverride != "" {
			pv.pickerUI.engineOverride = d.EngineOverride
		}
		pv.pickerUI.modelOverride = d.ModelOverride
		pv.pickerUI.effortOverride = d.EffortOverride
		pv.pickerUI.contextWindowOverride = d.ContextWindowOverride
		pv.alwaysThinkingOverride = prefs.CloneBoolPtr(d.AlwaysThinkingOverride)
		pv.ultracodeOverride = prefs.CloneBoolPtr(d.UltracodeOverride)
		pv.providerInstanceOverride = d.ProviderInstanceOverride
	}
	pv.pickerUI.sandboxOverride = d.SandboxOverride
	pv.attachments = cloneAgentStrings(d.Attachments)
	pv.media = cloneAgentMedia(d.Media)
	if len(pv.attachments) > 0 || len(pv.media) > 0 {
		pv.media, pv.attachments = agentNormalizeMediaAndAttachments(pv.media, pv.attachments)
	}
	pv.selectedSkills = cloneAgentSkills(d.SelectedSkills)
	pv.mentions = cloneAgentMentions(d.Mentions)
	pv.reqDeck.reqActiveID = d.ReqActiveID
	pv.reqDeck.reqQuestionIdx = d.ReqQuestionIdx
	pv.reqDeck.reqScopeSession = d.ReqScopeSession
	pv.reqDeck.reqDraftAnswers = cloneAgentStringSliceMap(d.ReqDraftAnswers)
	pv.reqDeck.reqOtherSelected = cloneAgentBoolMap(d.ReqOtherSelected)
	pv.reqDeck.reqOtherText = cloneAgentStringMap(d.ReqOtherText)
	pv.reqDeck.reqMultiSelect = cloneAgentBoolMap(d.ReqMultiSelect)
}

func applyPersistedDraftToPane(d agentchat.PersistedDraft, pv *agentPaneView) {
	if pv == nil {
		return
	}
	applyPersistedDraftFieldsToPane(d, pv)
	pv.resetComposerTransientState()
}

func persistedDraftMatchesPane(key string, d agentchat.PersistedDraft, pv *agentPaneView) bool {
	if pv == nil {
		return true
	}
	projected := agentPaneView{
		alwaysThinkingOverride:   prefs.CloneBoolPtr(pv.alwaysThinkingOverride),
		ultracodeOverride:        prefs.CloneBoolPtr(pv.ultracodeOverride),
		providerInstanceOverride: pv.providerInstanceOverride,
		pickerUI: paneModelPickerState{
			engineOverride:        pv.pickerUI.engineOverride,
			modelOverride:         pv.pickerUI.modelOverride,
			effortOverride:        pv.pickerUI.effortOverride,
			contextWindowOverride: pv.pickerUI.contextWindowOverride,
		},
	}
	applyPersistedDraftFieldsToPane(d, &projected)
	return agentchat.DraftSnapshotsEqual(
		captureComposerDraftSnapshot(key, pv),
		captureComposerDraftSnapshot(key, &projected),
	)
}

func applyPersistedDraftToSessionView(d agentchat.PersistedDraft, sv *agentSessionView) {
	if sv == nil {
		return
	}
	sv.savedPane.savedDraft = d.Draft
	sv.savedPane.savedEngineOverride = d.EngineOverride
	sv.savedPane.savedModelOverride = d.ModelOverride
	sv.savedPane.savedEffortOverride = d.EffortOverride
	sv.savedPane.savedSandboxOverride = d.SandboxOverride
	sv.savedPane.savedContextWindowOverride = d.ContextWindowOverride
	sv.savedPane.savedAlwaysThinkingOverride = prefs.CloneBoolPtr(d.AlwaysThinkingOverride)
	sv.savedPane.savedUltracodeOverride = prefs.CloneBoolPtr(d.UltracodeOverride)
	sv.savedPane.savedProviderInstanceOverride = d.ProviderInstanceOverride
	sv.savedPane.savedAttachments = cloneAgentStrings(d.Attachments)
	sv.savedPane.savedMedia = cloneAgentMedia(d.Media)
	sv.savedPane.savedSelectedSkills = cloneAgentSkills(d.SelectedSkills)
	sv.savedPane.savedMentions = cloneAgentMentions(d.Mentions)
	sv.savedPane.savedReqActiveID = d.ReqActiveID
	sv.savedPane.savedReqQuestionIdx = d.ReqQuestionIdx
	sv.savedPane.savedReqScopeSession = d.ReqScopeSession
	sv.savedPane.savedReqDraftAnswers = cloneAgentStringSliceMap(d.ReqDraftAnswers)
	sv.savedPane.savedReqOtherSelected = cloneAgentBoolMap(d.ReqOtherSelected)
	sv.savedPane.savedReqOtherText = cloneAgentStringMap(d.ReqOtherText)
	sv.savedPane.savedReqMultiSelect = cloneAgentBoolMap(d.ReqMultiSelect)
	sv.savedPane.hasSavedPaneState = true
}

func (a *app) agentDraftProjectIDForPane(blk *UIBlock, pv *agentPaneView, fallbackProjectID string) string {
	if pid := strings.TrimSpace(fallbackProjectID); pid != "" {
		return pid
	}
	if pv != nil {
		if pid := strings.TrimSpace(pv.targetProjectID); pid != "" {
			return pid
		}
		if pid := strings.TrimSpace(pv.composerSelProject); pid != "" {
			return pid
		}
	}
	if a != nil {
		if blk != nil {
			if proj, ok := a.agentPaneProject(blk); ok && strings.TrimSpace(proj.ID) != "" {
				return strings.TrimSpace(proj.ID)
			}
		}
		if pid := strings.TrimSpace(a.rememberedNewSessionProjectID()); pid != "" {
			return pid
		}
	}
	return ""
}

func (a *app) composerDraftKeyForPane(blk *UIBlock, pv *agentPaneView, fallbackProjectID string) (key, sessionID, projectID string) {
	if isDraftSideChatBlock(blk) {
		return "", "", ""
	}
	if blk != nil && blk.SessionID != "" {
		return agentchat.SessionDraftKey(blk.SessionID), blk.SessionID, ""
	}
	projectID = a.agentDraftProjectIDForPane(blk, pv, fallbackProjectID)
	return agentchat.UnboundDraftKey(projectID), "", projectID
}

func (a *app) setPersistedComposerDraft(key string, entry agentchat.PersistedDraft, ok bool) bool {
	if a == nil || key == "" {
		return false
	}
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	ensureComposerDraftsLoadedLocked(st)
	if st.entries == nil {
		st.entries = make(map[string]agentchat.PersistedDraft)
	}
	if st.pendingKeys == nil {
		st.pendingKeys = make(map[string]bool)
	}
	if st.inFlightKeys == nil {
		st.inFlightKeys = make(map[string]int)
	}
	if st.lastLocalAtMs == nil {
		st.lastLocalAtMs = make(map[string]int64)
	}
	nextLocalTs := func(hint int64) int64 {
		ts := max(hint, a.composerDraftsNow().UnixMilli())
		if prev := st.lastLocalAtMs[key]; ts <= prev {
			ts = prev + 1
		}
		st.lastLocalAtMs[key] = ts
		return ts
	}
	if !ok {
		if _, exists := st.entries[key]; !exists {
			return false
		}
		delete(st.entries, key)
		nextLocalTs(0)
		st.pendingKeys[key] = false
		st.dirty = true
		return true
	}
	entry.Key = key
	if existing, exists := st.entries[key]; exists && agentchat.DraftsEqual(existing, entry) {
		return false
	}
	entry.UpdatedAtMs = nextLocalTs(entry.UpdatedAtMs)
	st.entries[key] = agentchat.CloneDraft(entry)
	st.pendingKeys[key] = true
	if len(st.entries) > composerDraftsMaxEntries {
		agentchat.PruneOldestDrafts(st.entries, composerDraftsMaxEntries)
	}
	st.dirty = true
	return true
}

func (a *app) scheduleComposerDraftFlush() {
	if a == nil {
		return
	}
	if !a.winLifecycle.runtimeReady {
		a.flushComposerDraftsNow()
		return
	}
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	if !st.dirty {
		return
	}
	if st.timer != nil {
		st.timer.Reset(composerDraftFlushDebounce)
		return
	}
	st.timer = time.AfterFunc(composerDraftFlushDebounce, func() {
		mygo.RunOnMain(func() {
			a.flushComposerDraftsAsync()
		})
	})
}

func (a *app) syncAllOpenPanesToComposerDrafts() {
	if a == nil {
		return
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
		if blk == nil && a.paneMaps.sessionLayouts != nil {
			for _, stash := range a.paneMaps.sessionLayouts {
				if stash != nil && stash.Blocks[blockID] != nil {
					blk = stash.Blocks[blockID]
					break
				}
			}
		}
		if blk == nil {
			for _, hidden := range a.paneMaps.hiddenRightPanels {
				if hidden != nil && hidden.SubBlocks[blockID] != nil {
					blk = hidden.SubBlocks[blockID]
					break
				}
			}
		}
		if blk == nil || blk.Kind != blockKindAgentChat {
			continue
		}
		if blk.SessionID == "" && pv.creating.creatingSession {
			continue
		}
		key, sessID, projID := a.composerDraftKeyForPane(blk, pv, "")
		snap := captureComposerDraftSnapshot(key, pv)
		if agentchat.DraftSnapshotsEqual(snap, pv.citations.lastSyncedDraft) {
			continue
		}
		pv.citations.lastSyncedDraft = snap
		entry, ok := buildPersistedComposerDraftFromPane(key, sessID, projID, pv, a.composerDraftsNow().UnixMilli())
		a.setPersistedComposerDraft(key, entry, ok)
	}
}

func (a *app) flushComposerDraftsNow() {
	if a == nil {
		return
	}
	a.syncAllOpenPanesToComposerDrafts()
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
	st.writeMu.Unlock()
	a.startComposerDraftFlushWorker()
}

func (a *app) syncComposerDraftForPane(blk *UIBlock, pv *agentPaneView) {
	if a == nil || blk == nil || pv == nil || blk.Kind != blockKindAgentChat {
		return
	}
	if blk.SessionID == "" && pv.creating.creatingSession {
		return
	}
	key, sessID, projID := a.composerDraftKeyForPane(blk, pv, "")
	snap := captureComposerDraftSnapshot(key, pv)
	if agentchat.DraftSnapshotsEqual(snap, pv.citations.lastSyncedDraft) {
		return
	}
	pv.citations.lastSyncedDraft = snap
	entry, ok := buildPersistedComposerDraftFromPane(key, sessID, projID, pv, a.composerDraftsNow().UnixMilli())
	if a.setPersistedComposerDraft(key, entry, ok) {
		a.scheduleComposerDraftFlush()
	}
}

func (a *app) clearPersistedComposerDraftForPane(blk *UIBlock, pv *agentPaneView) {
	if a == nil || blk == nil || pv == nil {
		return
	}
	key, _, _ := a.composerDraftKeyForPane(blk, pv, "")
	pv.citations.draftRestoredKey = key
	pv.citations.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
	if a.setPersistedComposerDraft(key, agentchat.PersistedDraft{}, false) {
		a.flushComposerDraftsNow()
	}
}

func (a *app) clearPersistedComposerDraftByKey(key string) {
	if a == nil || key == "" {
		return
	}
	if a.setPersistedComposerDraft(key, agentchat.PersistedDraft{}, false) {
		a.flushComposerDraftsNow()
	}
}

func (a *app) deletePersistedSessionDrafts(sessionIDs ...string) {
	if a == nil || len(sessionIDs) == 0 {
		return
	}
	changed := false
	for _, sid := range sessionIDs {
		key := agentchat.SessionDraftKey(sid)
		if key != "" && a.setPersistedComposerDraft(key, agentchat.PersistedDraft{}, false) {
			changed = true
		}
	}
	if changed {
		a.flushComposerDraftsNow()
	}
}

func (a *app) savePersistedSessionViewDraft(sessionID string, sv *agentSessionView) {
	if a == nil || sessionID == "" || sv == nil {
		return
	}
	key := agentchat.SessionDraftKey(sessionID)
	entry, ok := buildPersistedComposerDraftFromSessionView(sessionID, sv, a.composerDraftsNow().UnixMilli())
	if a.setPersistedComposerDraft(key, entry, ok) {
		a.flushComposerDraftsNow()
	}
}

func (a *app) savePersistedPaneDraft(blk *UIBlock, pv *agentPaneView, fallbackProjectID string) {
	if a == nil || blk == nil || pv == nil || blk.Kind != blockKindAgentChat {
		return
	}
	if blk.SessionID == "" && pv.creating.creatingSession {
		return
	}
	key, sessID, projID := a.composerDraftKeyForPane(blk, pv, fallbackProjectID)
	entry, ok := buildPersistedComposerDraftFromPane(key, sessID, projID, pv, a.composerDraftsNow().UnixMilli())
	pv.citations.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
	if a.setPersistedComposerDraft(key, entry, ok) {
		a.flushComposerDraftsNow()
	}
}

func (a *app) restorePersistedSessionDraftToView(sessionID string, sv *agentSessionView) bool {
	if a == nil || sessionID == "" || sv == nil || sv.savedPane.hasSavedPaneState {
		return false
	}
	key := agentchat.SessionDraftKey(sessionID)
	d, ok := a.getPersistedComposerDraft(key)
	if !ok {
		return false
	}
	applyPersistedDraftToSessionView(d, sv)
	return true
}

func (a *app) restorePersistedUnboundDraftToPane(projectID string, pv *agentPaneView) bool {
	if a == nil || pv == nil {
		return false
	}
	key := agentchat.UnboundDraftKey(projectID)
	d, ok := a.getPersistedComposerDraft(key)
	if !ok {
		pv.citations.draftRestoredKey = key
		pv.citations.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
		return false
	}
	applyPersistedDraftToPane(d, pv)
	pv.citations.draftRestoredKey = key
	pv.citations.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
	return true
}

func (a *app) ensurePaneComposerDraftRestored(blk *UIBlock, pv *agentPaneView, fallbackProjectID string) {
	if a == nil || blk == nil || pv == nil || blk.Kind != blockKindAgentChat {
		return
	}
	if blk.SessionID == "" && pv.creating.creatingSession {
		return
	}
	key, sessID, projID := a.composerDraftKeyForPane(blk, pv, fallbackProjectID)
	if key == "" || pv.citations.draftRestoredKey == key {
		return
	}
	pv.citations.draftRestoredKey = key
	if agentPaneHasPersistableDraft(pv) {
		return
	}
	if sessID != "" {
		sv := a.agent.ensureSessionView(sessID)
		if !sv.savedPane.hasSavedPaneState {
			a.restorePersistedSessionDraftToView(sessID, sv)
		}
		if sv.savedPane.hasSavedPaneState {
			restoreAgentPaneDraftFromSession(pv, sv)
		}
		pv.citations.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
		return
	}
	a.restorePersistedUnboundDraftToPane(projID, pv)
}

func (a *app) restoreComposerDraftMissingFieldsForPane(blk *UIBlock, pv *agentPaneView) {
	if a == nil || blk == nil || pv == nil || blk.Kind != blockKindAgentChat {
		return
	}
	key, _, _ := a.composerDraftKeyForPane(blk, pv, "")
	d, ok := a.getPersistedComposerDraft(key)
	if !ok {
		return
	}
	if pv.draft == "" && d.Draft != "" {
		pv.draft = d.Draft
	}
	if len(pv.attachments) == 0 && len(d.Attachments) > 0 {
		pv.attachments = cloneAgentStrings(d.Attachments)
	}
	if len(pv.media) == 0 && len(d.Media) > 0 {
		pv.media = cloneAgentMedia(d.Media)
	}
	if len(pv.attachments) > 0 || len(pv.media) > 0 {
		pv.media, pv.attachments = agentNormalizeMediaAndAttachments(pv.media, pv.attachments)
	}
	if len(pv.selectedSkills) == 0 && len(d.SelectedSkills) > 0 {
		pv.selectedSkills = cloneAgentSkills(d.SelectedSkills)
	}
	if len(pv.mentions) == 0 && len(d.Mentions) > 0 {
		pv.mentions = cloneAgentMentions(d.Mentions)
	}
	if !agentPaneHasRequestDraft(pv) && agentchat.DraftHasRequestContent(d) {
		pv.reqDeck.reqActiveID = d.ReqActiveID
		pv.reqDeck.reqQuestionIdx = d.ReqQuestionIdx
		pv.reqDeck.reqScopeSession = d.ReqScopeSession
		pv.reqDeck.reqDraftAnswers = cloneAgentStringSliceMap(d.ReqDraftAnswers)
		pv.reqDeck.reqOtherSelected = cloneAgentBoolMap(d.ReqOtherSelected)
		pv.reqDeck.reqOtherText = cloneAgentStringMap(d.ReqOtherText)
		pv.reqDeck.reqMultiSelect = cloneAgentBoolMap(d.ReqMultiSelect)
	}
	pv.citations.draftRestoredKey = key
	pv.citations.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
}

package main

import (
	"kong/internal/ui/kit"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

const (
	composerDraftsMaxEntries   = 256
	composerDraftFlushDebounce = 250 * time.Millisecond
)

type composerDraftsState = agentchat.ComposerDraftsState

func (a *app) composerDraftsNow() time.Time {
	if a != nil && a.agent.composerDrafts.NowFn != nil {
		return a.agent.composerDrafts.NowFn()
	}
	return time.Now()
}

func ensureComposerDraftsLoadedLocked(st *composerDraftsState) {
	if st == nil || st.Loaded {
		return
	}
	st.Loaded = true
	if st.Entries == nil {
		st.Entries = make(map[string]agentchat.PersistedDraft)
	}
	if st.PendingKeys == nil {
		st.PendingKeys = make(map[string]bool)
	}
	if st.InFlightKeys == nil {
		st.InFlightKeys = make(map[string]int)
	}
	if st.LastLocalAtMs == nil {
		st.LastLocalAtMs = make(map[string]int64)
	}
}

func (a *app) getPersistedComposerDraft(key string) (agentchat.PersistedDraft, bool) {
	if a == nil || key == "" {
		return agentchat.PersistedDraft{}, false
	}
	st := &a.agent.composerDrafts
	st.WriteMu.Lock()
	ensureComposerDraftsLoadedLocked(st)
	d, ok := st.Entries[key]
	if ok {
		d = agentchat.CloneDraft(d)
	}
	st.WriteMu.Unlock()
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
		Attachments:              agentchat.CloneStrings(pv.attachments),
		Media:                    agentchat.CloneMedia(pv.media),
		SelectedSkills:           agentchat.CloneSkills(pv.selectedSkills),
		Mentions:                 agentchat.CloneMentions(pv.mentions),
		ReqActiveID:              pv.reqDeck.reqActiveID,
		ReqQuestionIdx:           pv.reqDeck.reqQuestionIdx,
		ReqScopeSession:          pv.reqDeck.reqScopeSession,
		ReqDraftAnswers:          agentchat.CloneStringSliceMap(pv.reqDeck.reqDraftAnswers),
		ReqOtherSelected:         agentchat.CloneBoolMap(pv.reqDeck.reqOtherSelected),
		ReqOtherText:             agentchat.CloneStringMap(pv.reqDeck.reqOtherText),
		ReqMultiSelect:           agentchat.CloneBoolMap(pv.reqDeck.reqMultiSelect),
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
		Attachments:      agentchat.CloneStrings(pv.attachments),
		Media:            agentchat.CloneMedia(pv.media),
		SelectedSkills:   agentchat.CloneSkills(pv.selectedSkills),
		Mentions:         agentchat.CloneMentions(pv.mentions),
		ReqActiveID:      pv.reqDeck.reqActiveID,
		ReqQuestionIdx:   pv.reqDeck.reqQuestionIdx,
		ReqScopeSession:  pv.reqDeck.reqScopeSession,
		ReqDraftAnswers:  agentchat.CloneStringSliceMap(pv.reqDeck.reqDraftAnswers),
		ReqOtherSelected: agentchat.CloneBoolMap(pv.reqDeck.reqOtherSelected),
		ReqOtherText:     agentchat.CloneStringMap(pv.reqDeck.reqOtherText),
		ReqMultiSelect:   agentchat.CloneBoolMap(pv.reqDeck.reqMultiSelect),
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
		draft:                    sv.SavedPane.SavedDraft,
		alwaysThinkingOverride:   prefs.CloneBoolPtr(sv.SavedPane.SavedAlwaysThinkingOverride),
		ultracodeOverride:        prefs.CloneBoolPtr(sv.SavedPane.SavedUltracodeOverride),
		providerInstanceOverride: sv.SavedPane.SavedProviderInstanceOverride,
		attachments:              sv.SavedPane.SavedAttachments,
		media:                    sv.SavedPane.SavedMedia,
		selectedSkills:           sv.SavedPane.SavedSelectedSkills,
		mentions:                 sv.SavedPane.SavedMentions,
		pickerUI: paneModelPickerState{
			engineOverride:        sv.SavedPane.SavedEngineOverride,
			modelOverride:         sv.SavedPane.SavedModelOverride,
			effortOverride:        sv.SavedPane.SavedEffortOverride,
			sandboxOverride:       sv.SavedPane.SavedSandboxOverride,
			contextWindowOverride: sv.SavedPane.SavedContextWindowOverride,
		},
		reqDeck: paneReqDeckInputState{
			reqQuestionIdx:   sv.SavedPane.SavedReqQuestionIdx,
			reqActiveID:      sv.SavedPane.SavedReqActiveID,
			reqScopeSession:  sv.SavedPane.SavedReqScopeSession,
			reqDraftAnswers:  sv.SavedPane.SavedReqDraftAnswers,
			reqOtherSelected: sv.SavedPane.SavedReqOtherSelected,
			reqOtherText:     sv.SavedPane.SavedReqOtherText,
			reqMultiSelect:   sv.SavedPane.SavedReqMultiSelect,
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
	pv.attachments = agentchat.CloneStrings(d.Attachments)
	pv.media = agentchat.CloneMedia(d.Media)
	if len(pv.attachments) > 0 || len(pv.media) > 0 {
		pv.media, pv.attachments = agentNormalizeMediaAndAttachments(pv.media, pv.attachments)
	}
	pv.selectedSkills = agentchat.CloneSkills(d.SelectedSkills)
	pv.mentions = agentchat.CloneMentions(d.Mentions)
	pv.reqDeck.reqActiveID = d.ReqActiveID
	pv.reqDeck.reqQuestionIdx = d.ReqQuestionIdx
	pv.reqDeck.reqScopeSession = d.ReqScopeSession
	pv.reqDeck.reqDraftAnswers = agentchat.CloneStringSliceMap(d.ReqDraftAnswers)
	pv.reqDeck.reqOtherSelected = agentchat.CloneBoolMap(d.ReqOtherSelected)
	pv.reqDeck.reqOtherText = agentchat.CloneStringMap(d.ReqOtherText)
	pv.reqDeck.reqMultiSelect = agentchat.CloneBoolMap(d.ReqMultiSelect)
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
	sv.SavedPane.SavedDraft = d.Draft
	sv.SavedPane.SavedEngineOverride = d.EngineOverride
	sv.SavedPane.SavedModelOverride = d.ModelOverride
	sv.SavedPane.SavedEffortOverride = d.EffortOverride
	sv.SavedPane.SavedSandboxOverride = d.SandboxOverride
	sv.SavedPane.SavedContextWindowOverride = d.ContextWindowOverride
	sv.SavedPane.SavedAlwaysThinkingOverride = prefs.CloneBoolPtr(d.AlwaysThinkingOverride)
	sv.SavedPane.SavedUltracodeOverride = prefs.CloneBoolPtr(d.UltracodeOverride)
	sv.SavedPane.SavedProviderInstanceOverride = d.ProviderInstanceOverride
	sv.SavedPane.SavedAttachments = agentchat.CloneStrings(d.Attachments)
	sv.SavedPane.SavedMedia = agentchat.CloneMedia(d.Media)
	sv.SavedPane.SavedSelectedSkills = agentchat.CloneSkills(d.SelectedSkills)
	sv.SavedPane.SavedMentions = agentchat.CloneMentions(d.Mentions)
	sv.SavedPane.SavedReqActiveID = d.ReqActiveID
	sv.SavedPane.SavedReqQuestionIdx = d.ReqQuestionIdx
	sv.SavedPane.SavedReqScopeSession = d.ReqScopeSession
	sv.SavedPane.SavedReqDraftAnswers = agentchat.CloneStringSliceMap(d.ReqDraftAnswers)
	sv.SavedPane.SavedReqOtherSelected = agentchat.CloneBoolMap(d.ReqOtherSelected)
	sv.SavedPane.SavedReqOtherText = agentchat.CloneStringMap(d.ReqOtherText)
	sv.SavedPane.SavedReqMultiSelect = agentchat.CloneBoolMap(d.ReqMultiSelect)
	sv.SavedPane.HasSavedPaneState = true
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
		if pid := strings.TrimSpace(a.gwMgr().RememberedNewSessionProjectID()); pid != "" {
			return pid
		}
	}
	return ""
}

func (a *app) composerDraftKeyForPane(blk *UIBlock, pv *agentPaneView, fallbackProjectID string) (key, sessionID, projectID string) {
	if kit.IsDraftSideChatBlock(blk) {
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
	st.WriteMu.Lock()
	defer st.WriteMu.Unlock()
	ensureComposerDraftsLoadedLocked(st)
	if st.Entries == nil {
		st.Entries = make(map[string]agentchat.PersistedDraft)
	}
	if st.PendingKeys == nil {
		st.PendingKeys = make(map[string]bool)
	}
	if st.InFlightKeys == nil {
		st.InFlightKeys = make(map[string]int)
	}
	if st.LastLocalAtMs == nil {
		st.LastLocalAtMs = make(map[string]int64)
	}
	nextLocalTs := func(hint int64) int64 {
		ts := max(hint, a.composerDraftsNow().UnixMilli())
		if prev := st.LastLocalAtMs[key]; ts <= prev {
			ts = prev + 1
		}
		st.LastLocalAtMs[key] = ts
		return ts
	}
	if !ok {
		if _, exists := st.Entries[key]; !exists {
			return false
		}
		delete(st.Entries, key)
		nextLocalTs(0)
		st.PendingKeys[key] = false
		st.Dirty = true
		return true
	}
	entry.Key = key
	if existing, exists := st.Entries[key]; exists && agentchat.DraftsEqual(existing, entry) {
		return false
	}
	entry.UpdatedAtMs = nextLocalTs(entry.UpdatedAtMs)
	st.Entries[key] = agentchat.CloneDraft(entry)
	st.PendingKeys[key] = true
	if len(st.Entries) > composerDraftsMaxEntries {
		agentchat.PruneOldestDrafts(st.Entries, composerDraftsMaxEntries)
	}
	st.Dirty = true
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
	st.WriteMu.Lock()
	defer st.WriteMu.Unlock()
	if !st.Dirty {
		return
	}
	if st.Timer != nil {
		st.Timer.Reset(composerDraftFlushDebounce)
		return
	}
	st.Timer = time.AfterFunc(composerDraftFlushDebounce, func() {
		mygo.RunOnMain(func() {
			a.flushComposerDraftsAsync()
		})
	})
}

func (a *app) syncAllOpenPanesToComposerDrafts() {
	if a == nil {
		return
	}
	wl := a.wsCtrl().EnsureLayout()
	for blockID, pv := range a.agent.panes {
		if pv == nil {
			continue
		}
		var blk *UIBlock
		if wl != nil {
			blk = wl.Blocks[blockID]
		}
		if blk == nil && a.wsCtrl().SessionLayouts != nil {
			for _, stash := range a.wsCtrl().SessionLayouts {
				if stash != nil && stash.Blocks[blockID] != nil {
					blk = stash.Blocks[blockID]
					break
				}
			}
		}
		if blk == nil {
			for _, hidden := range a.wsCtrl().HiddenRightPanels {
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
	st.WriteMu.Lock()
	if st.Timer != nil {
		st.Timer.Stop()
		st.Timer = nil
	}
	st.WriteMu.Unlock()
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
	if a == nil || sessionID == "" || sv == nil || sv.SavedPane.HasSavedPaneState {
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
		if !sv.SavedPane.HasSavedPaneState {
			a.restorePersistedSessionDraftToView(sessID, sv)
		}
		if sv.SavedPane.HasSavedPaneState {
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
		pv.attachments = agentchat.CloneStrings(d.Attachments)
	}
	if len(pv.media) == 0 && len(d.Media) > 0 {
		pv.media = agentchat.CloneMedia(d.Media)
	}
	if len(pv.attachments) > 0 || len(pv.media) > 0 {
		pv.media, pv.attachments = agentNormalizeMediaAndAttachments(pv.media, pv.attachments)
	}
	if len(pv.selectedSkills) == 0 && len(d.SelectedSkills) > 0 {
		pv.selectedSkills = agentchat.CloneSkills(d.SelectedSkills)
	}
	if len(pv.mentions) == 0 && len(d.Mentions) > 0 {
		pv.mentions = agentchat.CloneMentions(d.Mentions)
	}
	if !agentPaneHasRequestDraft(pv) && agentchat.DraftHasRequestContent(d) {
		pv.reqDeck.reqActiveID = d.ReqActiveID
		pv.reqDeck.reqQuestionIdx = d.ReqQuestionIdx
		pv.reqDeck.reqScopeSession = d.ReqScopeSession
		pv.reqDeck.reqDraftAnswers = agentchat.CloneStringSliceMap(d.ReqDraftAnswers)
		pv.reqDeck.reqOtherSelected = agentchat.CloneBoolMap(d.ReqOtherSelected)
		pv.reqDeck.reqOtherText = agentchat.CloneStringMap(d.ReqOtherText)
		pv.reqDeck.reqMultiSelect = agentchat.CloneBoolMap(d.ReqMultiSelect)
	}
	pv.citations.draftRestoredKey = key
	pv.citations.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
}

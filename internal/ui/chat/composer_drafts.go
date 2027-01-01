package chat

import (
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

const (
	composerDraftsMaxEntries   = 256
	composerDraftFlushDebounce = 250 * time.Millisecond
	// composerDraftFlushEvery is how often a draft is saved while somebody
	// goes on typing.
	composerDraftFlushEvery = time.Second
)

type composerDraftsState = agentchat.ComposerDraftsState

func (a *Controller) composerDraftsNow() time.Time {
	if a != nil && a.State.ComposerDrafts.NowFn != nil {
		return a.State.ComposerDrafts.NowFn()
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

func (a *Controller) GetPersistedComposerDraft(key string) (agentchat.PersistedDraft, bool) {
	if a == nil || key == "" {
		return agentchat.PersistedDraft{}, false
	}
	st := &a.State.ComposerDrafts
	st.WriteMu.Lock()
	ensureComposerDraftsLoadedLocked(st)
	d, ok := st.Entries[key]
	if ok {
		d = agentchat.CloneDraft(d)
	}
	st.WriteMu.Unlock()
	return d, ok
}

func agentPaneHasRequestDraft(pv *PaneView) bool {
	if pv == nil {
		return false
	}
	return len(pv.ReqDeck.ReqDraftAnswers) > 0 ||
		len(pv.ReqDeck.ReqOtherSelected) > 0 ||
		len(pv.ReqDeck.ReqOtherText) > 0 ||
		len(pv.ReqDeck.ReqMultiSelect) > 0
}

func agentPaneHasPersistableDraft(pv *PaneView) bool {
	if pv == nil {
		return false
	}
	return pv.Draft != "" ||
		len(pv.Attachments) > 0 ||
		len(pv.Media) > 0 ||
		len(pv.SelectedSkills) > 0 ||
		len(pv.Mentions) > 0 ||
		agentPaneHasRequestDraft(pv)
}

func CaptureComposerDraftSnapshot(key string, pv *PaneView) agentchat.DraftSnapshot {
	if pv == nil {
		return agentchat.DraftSnapshot{Key: key}
	}
	return agentchat.DraftSnapshot{
		Key:                      key,
		Draft:                    pv.Draft,
		EngineOverride:           pv.PickerUI.EngineOverride,
		ModelOverride:            pv.PickerUI.ModelOverride,
		EffortOverride:           pv.PickerUI.EffortOverride,
		ServiceTierOverride:      pv.PickerUI.ServiceTierOverride,
		SandboxOverride:          pv.PickerUI.SandboxOverride,
		ContextWindowOverride:    pv.PickerUI.ContextWindowOverride,
		AlwaysThinkingOverride:   prefs.CloneBoolPtr(pv.AlwaysThinkingOverride),
		UltracodeOverride:        prefs.CloneBoolPtr(pv.UltracodeOverride),
		ProviderInstanceOverride: pv.ProviderInstanceOverride,
		Attachments:              agentchat.CloneStrings(pv.Attachments),
		Media:                    agentchat.CloneMedia(pv.Media),
		SelectedSkills:           agentchat.CloneSkills(pv.SelectedSkills),
		Mentions:                 agentchat.CloneMentions(pv.Mentions),
		ReqActiveID:              pv.ReqDeck.ReqActiveID,
		ReqQuestionIdx:           pv.ReqDeck.ReqQuestionIdx,
		ReqScopeSession:          pv.ReqDeck.reqScopeSession,
		ReqDraftAnswers:          agentchat.CloneStringSliceMap(pv.ReqDeck.ReqDraftAnswers),
		ReqOtherSelected:         agentchat.CloneBoolMap(pv.ReqDeck.ReqOtherSelected),
		ReqOtherText:             agentchat.CloneStringMap(pv.ReqDeck.ReqOtherText),
		ReqMultiSelect:           agentchat.CloneBoolMap(pv.ReqDeck.ReqMultiSelect),
	}
}

func buildPersistedComposerDraftFromPane(key, sessionID, projectID string, pv *PaneView, nowMs int64) (agentchat.PersistedDraft, bool) {
	if !agentPaneHasPersistableDraft(pv) {
		return agentchat.PersistedDraft{}, false
	}
	d := agentchat.PersistedDraft{
		Key:              key,
		SessionID:        sessionID,
		ProjectID:        projectID,
		Draft:            pv.Draft,
		SandboxOverride:  pv.PickerUI.SandboxOverride,
		Attachments:      agentchat.CloneStrings(pv.Attachments),
		Media:            agentchat.CloneMedia(pv.Media),
		SelectedSkills:   agentchat.CloneSkills(pv.SelectedSkills),
		Mentions:         agentchat.CloneMentions(pv.Mentions),
		ReqActiveID:      pv.ReqDeck.ReqActiveID,
		ReqQuestionIdx:   pv.ReqDeck.ReqQuestionIdx,
		ReqScopeSession:  pv.ReqDeck.reqScopeSession,
		ReqDraftAnswers:  agentchat.CloneStringSliceMap(pv.ReqDeck.ReqDraftAnswers),
		ReqOtherSelected: agentchat.CloneBoolMap(pv.ReqDeck.ReqOtherSelected),
		ReqOtherText:     agentchat.CloneStringMap(pv.ReqDeck.ReqOtherText),
		ReqMultiSelect:   agentchat.CloneBoolMap(pv.ReqDeck.ReqMultiSelect),
		UpdatedAtMs:      nowMs,
	}
	// Unbound New Session drafts keep engine/model/effort/Claude options in prefs.ComposerPreferences;
	// bound sessions persist explicit composer overrides alongside the draft.
	if sessionID != "" {
		d.EngineOverride = pv.PickerUI.EngineOverride
		d.ModelOverride = pv.PickerUI.ModelOverride
		d.EffortOverride = pv.PickerUI.EffortOverride
		d.ServiceTierOverride = pv.PickerUI.ServiceTierOverride
		d.ContextWindowOverride = pv.PickerUI.ContextWindowOverride
		d.AlwaysThinkingOverride = prefs.CloneBoolPtr(pv.AlwaysThinkingOverride)
		d.UltracodeOverride = prefs.CloneBoolPtr(pv.UltracodeOverride)
		d.ProviderInstanceOverride = pv.ProviderInstanceOverride
	}
	return d, true
}

func BuildPersistedComposerDraftFromSessionView(sessionID string, sv *SessionView, nowMs int64) (agentchat.PersistedDraft, bool) {
	if sv == nil || sessionID == "" {
		return agentchat.PersistedDraft{}, false
	}
	tmp := &PaneView{
		Draft:                    sv.SavedPane.SavedDraft,
		AlwaysThinkingOverride:   prefs.CloneBoolPtr(sv.SavedPane.SavedAlwaysThinkingOverride),
		UltracodeOverride:        prefs.CloneBoolPtr(sv.SavedPane.SavedUltracodeOverride),
		ProviderInstanceOverride: sv.SavedPane.SavedProviderInstanceOverride,
		Attachments:              sv.SavedPane.SavedAttachments,
		Media:                    sv.SavedPane.SavedMedia,
		SelectedSkills:           sv.SavedPane.SavedSelectedSkills,
		Mentions:                 sv.SavedPane.SavedMentions,
		PickerUI: PaneModelPickerState{
			EngineOverride:        sv.SavedPane.SavedEngineOverride,
			ModelOverride:         sv.SavedPane.SavedModelOverride,
			EffortOverride:        sv.SavedPane.SavedEffortOverride,
			ServiceTierOverride:   sv.SavedPane.SavedServiceTierOverride,
			SandboxOverride:       sv.SavedPane.SavedSandboxOverride,
			ContextWindowOverride: sv.SavedPane.SavedContextWindowOverride,
		},
		ReqDeck: PaneReqDeckInputState{
			ReqQuestionIdx:   sv.SavedPane.SavedReqQuestionIdx,
			ReqActiveID:      sv.SavedPane.SavedReqActiveID,
			reqScopeSession:  sv.SavedPane.SavedReqScopeSession,
			ReqDraftAnswers:  sv.SavedPane.SavedReqDraftAnswers,
			ReqOtherSelected: sv.SavedPane.SavedReqOtherSelected,
			ReqOtherText:     sv.SavedPane.SavedReqOtherText,
			ReqMultiSelect:   sv.SavedPane.SavedReqMultiSelect,
		},
	}
	return buildPersistedComposerDraftFromPane(agentchat.SessionDraftKey(sessionID), sessionID, "", tmp, nowMs)
}

func applyPersistedDraftFieldsToPane(d agentchat.PersistedDraft, pv *PaneView) {
	if pv == nil {
		return
	}
	pv.Draft = d.Draft
	if d.SessionID != "" {
		if d.EngineOverride != "" {
			pv.PickerUI.EngineOverride = d.EngineOverride
		}
		pv.PickerUI.ModelOverride = d.ModelOverride
		pv.PickerUI.EffortOverride = d.EffortOverride
		pv.PickerUI.ServiceTierOverride = d.ServiceTierOverride
		pv.PickerUI.ContextWindowOverride = d.ContextWindowOverride
		pv.AlwaysThinkingOverride = prefs.CloneBoolPtr(d.AlwaysThinkingOverride)
		pv.UltracodeOverride = prefs.CloneBoolPtr(d.UltracodeOverride)
		pv.ProviderInstanceOverride = d.ProviderInstanceOverride
	}
	pv.PickerUI.SandboxOverride = d.SandboxOverride
	pv.Attachments = agentchat.CloneStrings(d.Attachments)
	pv.Media = agentchat.CloneMedia(d.Media)
	if len(pv.Attachments) > 0 || len(pv.Media) > 0 {
		pv.Media, pv.Attachments = AgentFilterMediaNotInPrompt(pv.Draft, pv.Media, pv.Attachments)
	}
	pv.SelectedSkills = agentchat.CloneSkills(d.SelectedSkills)
	pv.Mentions = agentchat.CloneMentions(d.Mentions)
	pv.ReqDeck.ReqActiveID = d.ReqActiveID
	pv.ReqDeck.ReqQuestionIdx = d.ReqQuestionIdx
	pv.ReqDeck.reqScopeSession = d.ReqScopeSession
	pv.ReqDeck.ReqDraftAnswers = agentchat.CloneStringSliceMap(d.ReqDraftAnswers)
	pv.ReqDeck.ReqOtherSelected = agentchat.CloneBoolMap(d.ReqOtherSelected)
	pv.ReqDeck.ReqOtherText = agentchat.CloneStringMap(d.ReqOtherText)
	pv.ReqDeck.ReqMultiSelect = agentchat.CloneBoolMap(d.ReqMultiSelect)
}

func ApplyPersistedDraftToPane(d agentchat.PersistedDraft, pv *PaneView) {
	if pv == nil {
		return
	}
	applyPersistedDraftFieldsToPane(d, pv)
	pv.ResetComposerTransientState()
}

func boolPtrValuesEqual(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func stringSliceMapsEqual(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, av := range a {
		bv, ok := b[k]
		if !ok || !slices.Equal(av, bv) {
			return false
		}
	}
	return true
}

func persistedDraftMatchesPane(_ string, d agentchat.PersistedDraft, pv *PaneView) bool {
	if pv == nil {
		return true
	}
	if d.Draft != pv.Draft ||
		d.SandboxOverride != pv.PickerUI.SandboxOverride ||
		d.ReqActiveID != pv.ReqDeck.ReqActiveID ||
		d.ReqQuestionIdx != pv.ReqDeck.ReqQuestionIdx ||
		d.ReqScopeSession != pv.ReqDeck.reqScopeSession {
		return false
	}
	if d.SessionID != "" {
		if d.EngineOverride != "" && d.EngineOverride != pv.PickerUI.EngineOverride {
			return false
		}
		if d.ModelOverride != pv.PickerUI.ModelOverride ||
			d.EffortOverride != pv.PickerUI.EffortOverride ||
			d.ServiceTierOverride != pv.PickerUI.ServiceTierOverride ||
			d.ContextWindowOverride != pv.PickerUI.ContextWindowOverride ||
			!boolPtrValuesEqual(d.AlwaysThinkingOverride, pv.AlwaysThinkingOverride) ||
			!boolPtrValuesEqual(d.UltracodeOverride, pv.UltracodeOverride) ||
			d.ProviderInstanceOverride != pv.ProviderInstanceOverride {
			return false
		}
	}
	if len(d.Attachments) > 0 || len(d.Media) > 0 || len(pv.Attachments) > 0 || len(pv.Media) > 0 {
		dMedia, dAtts := d.Media, d.Attachments
		if len(dAtts) > 0 || len(dMedia) > 0 {
			dMedia, dAtts = AgentNormalizeMediaAndAttachments(dMedia, dAtts)
		}
		if !slices.Equal(dAtts, pv.Attachments) || !slices.Equal(dMedia, pv.Media) {
			return false
		}
	}
	if !slices.Equal(d.SelectedSkills, pv.SelectedSkills) ||
		!slices.Equal(d.Mentions, pv.Mentions) ||
		!stringSliceMapsEqual(d.ReqDraftAnswers, pv.ReqDeck.ReqDraftAnswers) ||
		!maps.Equal(d.ReqOtherSelected, pv.ReqDeck.ReqOtherSelected) ||
		!maps.Equal(d.ReqOtherText, pv.ReqDeck.ReqOtherText) ||
		!maps.Equal(d.ReqMultiSelect, pv.ReqDeck.ReqMultiSelect) {
		return false
	}
	return true
}

func applyPersistedDraftToSessionView(d agentchat.PersistedDraft, sv *SessionView) {
	if sv == nil {
		return
	}
	sv.SavedPane.SavedDraft = d.Draft
	sv.SavedPane.SavedEngineOverride = d.EngineOverride
	sv.SavedPane.SavedModelOverride = d.ModelOverride
	sv.SavedPane.SavedEffortOverride = d.EffortOverride
	sv.SavedPane.SavedServiceTierOverride = d.ServiceTierOverride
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

func (a *Controller) agentDraftProjectIDForPane(blk *kit.UIBlock, pv *PaneView, fallbackProjectID string) string {
	if pid := strings.TrimSpace(fallbackProjectID); pid != "" {
		return pid
	}
	if pv != nil {
		if pid := strings.TrimSpace(pv.TargetProjectID); pid != "" {
			return pid
		}
		if pid := strings.TrimSpace(pv.ComposerSelProject); pid != "" {
			return pid
		}
	}
	if a != nil {
		if blk != nil {
			if proj, ok := a.AgentPaneProject(blk); ok && strings.TrimSpace(proj.ID) != "" {
				return strings.TrimSpace(proj.ID)
			}
		}
		if pid := strings.TrimSpace(a.gwMgr.RememberedNewSessionProjectID()); pid != "" {
			return pid
		}
	}
	return ""
}

func (a *Controller) composerDraftKeyForPane(blk *kit.UIBlock, pv *PaneView, fallbackProjectID string) (key, sessionID, projectID string) {
	if kit.IsDraftSideChatBlock(blk) {
		return "", "", ""
	}
	if blk != nil && blk.SessionID != "" {
		return agentchat.SessionDraftKey(blk.SessionID), blk.SessionID, ""
	}
	if pv != nil && pv.ApartDraft {
		return "", "", ""
	}
	projectID = a.agentDraftProjectIDForPane(blk, pv, fallbackProjectID)
	return agentchat.UnboundDraftKey(projectID), "", projectID
}

func (a *Controller) SetPersistedComposerDraft(key string, entry agentchat.PersistedDraft, ok bool) bool {
	if a == nil || key == "" {
		return false
	}
	if !ok {
		a.gwMgr.SendFilesAhead(key, "", nil, nil)
	}
	st := &a.State.ComposerDrafts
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
	return true
}

func (a *Controller) scheduleComposerDraftFlush() {
	if a == nil {
		return
	}
	if !a.Host.RuntimeReady() {
		a.FlushComposerDraftsNow()
		return
	}
	st := &a.State.ComposerDrafts
	st.WriteMu.Lock()
	defer st.WriteMu.Unlock()
	if len(st.PendingKeys) == 0 {
		return
	}
	wait := max(composerDraftFlushDebounce, time.Until(st.SavedAt.Add(composerDraftFlushEvery)))
	if st.Timer != nil {
		st.Timer.Reset(wait)
		return
	}
	st.Timer = time.AfterFunc(wait, func() {
		mygo.RunOnMain(func() {
			a.FlushComposerDraftsAsync()
		})
	})
}

func (a *Controller) syncAllOpenPanesToComposerDrafts() {
	if a == nil {
		return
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
		if blk == nil && a.Host.SessionLayouts() != nil {
			for _, stash := range a.Host.SessionLayouts() {
				if stash != nil && stash.Blocks[blockID] != nil {
					blk = stash.Blocks[blockID]
					break
				}
			}
		}
		if blk == nil {
			blk = a.Host.FindParkedOrHiddenBlock(blockID, "")
		}
		if blk == nil || blk.Kind != kit.BlockKindAgentChat {
			continue
		}
		if blk.SessionID == "" && pv.Creating.CreatingSession {
			continue
		}
		key, sessID, projID := a.composerDraftKeyForPane(blk, pv, "")
		snap := CaptureComposerDraftSnapshot(key, pv)
		if agentchat.DraftSnapshotsEqual(snap, pv.Citations.LastSyncedDraft) {
			continue
		}
		pv.Citations.LastSyncedDraft = snap
		entry, ok := buildPersistedComposerDraftFromPane(key, sessID, projID, pv, a.composerDraftsNow().UnixMilli())
		a.SetPersistedComposerDraft(key, entry, ok)
	}
}

func (a *Controller) FlushComposerDraftsNow() {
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
	st.WriteMu.Unlock()
	a.saveDrafts()
}

func (a *Controller) SyncComposerDraftForPane(blk *kit.UIBlock, pv *PaneView) {
	if a == nil || blk == nil || pv == nil || blk.Kind != kit.BlockKindAgentChat {
		return
	}
	if blk.SessionID == "" && pv.Creating.CreatingSession {
		return
	}
	key, sessID, projID := a.composerDraftKeyForPane(blk, pv, "")
	snap := CaptureComposerDraftSnapshot(key, pv)
	if agentchat.DraftSnapshotsEqual(snap, pv.Citations.LastSyncedDraft) {
		if to := pv.Citations.filesTo; to != "" && to != a.draftServerID(blk, pv) {
			a.sendDraftFilesAhead(key, blk, pv)
		}
		return
	}
	pv.Citations.LastSyncedDraft = snap
	a.sendDraftFilesAhead(key, blk, pv)
	entry, ok := buildPersistedComposerDraftFromPane(key, sessID, projID, pv, a.composerDraftsNow().UnixMilli())
	if a.SetPersistedComposerDraft(key, entry, ok) {
		a.scheduleComposerDraftFlush()
	}
}

func (a *Controller) ClearPersistedComposerDraftForPane(blk *kit.UIBlock, pv *PaneView) {
	if a == nil || blk == nil || pv == nil {
		return
	}
	key, _, _ := a.composerDraftKeyForPane(blk, pv, "")
	pv.Citations.draftRestoredKey = key
	pv.Citations.LastSyncedDraft = CaptureComposerDraftSnapshot(key, pv)
	if a.SetPersistedComposerDraft(key, agentchat.PersistedDraft{}, false) {
		a.FlushComposerDraftsNow()
	}
}

func (a *Controller) clearPersistedComposerDraftByKey(key string) {
	if a == nil || key == "" {
		return
	}
	if a.SetPersistedComposerDraft(key, agentchat.PersistedDraft{}, false) {
		a.FlushComposerDraftsNow()
	}
}

func (a *Controller) deletePersistedSessionDrafts(sessionIDs ...string) {
	if a == nil || len(sessionIDs) == 0 {
		return
	}
	changed := false
	for _, sid := range sessionIDs {
		key := agentchat.SessionDraftKey(sid)
		if key != "" && a.SetPersistedComposerDraft(key, agentchat.PersistedDraft{}, false) {
			changed = true
		}
	}
	if changed {
		a.FlushComposerDraftsNow()
	}
}

func (a *Controller) savePersistedSessionViewDraft(sessionID string, sv *SessionView) {
	if a == nil || sessionID == "" || sv == nil {
		return
	}
	key := agentchat.SessionDraftKey(sessionID)
	entry, ok := BuildPersistedComposerDraftFromSessionView(sessionID, sv, a.composerDraftsNow().UnixMilli())
	if a.SetPersistedComposerDraft(key, entry, ok) {
		a.FlushComposerDraftsNow()
	}
}

func (a *Controller) SavePersistedPaneDraft(blk *kit.UIBlock, pv *PaneView, fallbackProjectID string) {
	if a == nil || blk == nil || pv == nil || blk.Kind != kit.BlockKindAgentChat {
		return
	}
	if blk.SessionID == "" && pv.Creating.CreatingSession {
		return
	}
	key, sessID, projID := a.composerDraftKeyForPane(blk, pv, fallbackProjectID)
	entry, ok := buildPersistedComposerDraftFromPane(key, sessID, projID, pv, a.composerDraftsNow().UnixMilli())
	pv.Citations.LastSyncedDraft = CaptureComposerDraftSnapshot(key, pv)
	if a.SetPersistedComposerDraft(key, entry, ok) {
		a.FlushComposerDraftsNow()
	}
}

func (a *Controller) restorePersistedSessionDraftToView(sessionID string, sv *SessionView) bool {
	if a == nil || sessionID == "" || sv == nil || sv.SavedPane.HasSavedPaneState {
		return false
	}
	key := agentchat.SessionDraftKey(sessionID)
	d, ok := a.GetPersistedComposerDraft(key)
	if !ok {
		return false
	}
	applyPersistedDraftToSessionView(d, sv)
	return true
}

func (a *Controller) restorePersistedUnboundDraftToPane(projectID string, pv *PaneView) bool {
	if a == nil || pv == nil {
		return false
	}
	key := agentchat.UnboundDraftKey(projectID)
	d, ok := a.GetPersistedComposerDraft(key)
	if !ok {
		pv.Citations.draftRestoredKey = key
		pv.Citations.LastSyncedDraft = CaptureComposerDraftSnapshot(key, pv)
		return false
	}
	ApplyPersistedDraftToPane(d, pv)
	pv.Citations.draftRestoredKey = key
	pv.Citations.LastSyncedDraft = CaptureComposerDraftSnapshot(key, pv)
	return true
}

func (a *Controller) ensurePaneComposerDraftRestored(blk *kit.UIBlock, pv *PaneView, fallbackProjectID string) {
	if a == nil || blk == nil || pv == nil || blk.Kind != kit.BlockKindAgentChat {
		return
	}
	if blk.SessionID == "" && pv.Creating.CreatingSession {
		return
	}
	key, sessID, projID := a.composerDraftKeyForPane(blk, pv, fallbackProjectID)
	if key == "" || pv.Citations.draftRestoredKey == key {
		return
	}
	pv.Citations.draftRestoredKey = key
	if agentPaneHasPersistableDraft(pv) {
		return
	}
	if sessID != "" {
		sv := a.State.EnsureSessionView(sessID)
		if !sv.SavedPane.HasSavedPaneState {
			a.restorePersistedSessionDraftToView(sessID, sv)
		}
		if sv.SavedPane.HasSavedPaneState {
			restoreAgentPaneDraftFromSession(pv, sv)
		}
		pv.Citations.LastSyncedDraft = CaptureComposerDraftSnapshot(key, pv)
		return
	}
	a.restorePersistedUnboundDraftToPane(projID, pv)
}

func (a *Controller) RestoreComposerDraftMissingFieldsForPane(blk *kit.UIBlock, pv *PaneView) {
	if a == nil || blk == nil || pv == nil || blk.Kind != kit.BlockKindAgentChat {
		return
	}
	key, _, _ := a.composerDraftKeyForPane(blk, pv, "")
	d, ok := a.GetPersistedComposerDraft(key)
	if !ok {
		return
	}
	if pv.Draft == "" && d.Draft != "" {
		pv.Draft = d.Draft
	}
	if len(pv.Attachments) == 0 && len(d.Attachments) > 0 {
		pv.Attachments = agentchat.CloneStrings(d.Attachments)
	}
	if len(pv.Media) == 0 && len(d.Media) > 0 {
		pv.Media = agentchat.CloneMedia(d.Media)
	}
	if len(pv.Attachments) > 0 || len(pv.Media) > 0 {
		pv.Media, pv.Attachments = AgentFilterMediaNotInPrompt(pv.Draft, pv.Media, pv.Attachments)
	}
	if len(pv.SelectedSkills) == 0 && len(d.SelectedSkills) > 0 {
		pv.SelectedSkills = agentchat.CloneSkills(d.SelectedSkills)
	}
	if len(pv.Mentions) == 0 && len(d.Mentions) > 0 {
		pv.Mentions = agentchat.CloneMentions(d.Mentions)
	}
	if !agentPaneHasRequestDraft(pv) && agentchat.DraftHasRequestContent(d) {
		pv.ReqDeck.ReqActiveID = d.ReqActiveID
		pv.ReqDeck.ReqQuestionIdx = d.ReqQuestionIdx
		pv.ReqDeck.reqScopeSession = d.ReqScopeSession
		pv.ReqDeck.ReqDraftAnswers = agentchat.CloneStringSliceMap(d.ReqDraftAnswers)
		pv.ReqDeck.ReqOtherSelected = agentchat.CloneBoolMap(d.ReqOtherSelected)
		pv.ReqDeck.ReqOtherText = agentchat.CloneStringMap(d.ReqOtherText)
		pv.ReqDeck.ReqMultiSelect = agentchat.CloneBoolMap(d.ReqMultiSelect)
	}
	pv.Citations.draftRestoredKey = key
	pv.Citations.LastSyncedDraft = CaptureComposerDraftSnapshot(key, pv)
}

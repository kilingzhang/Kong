package main

import (
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/agentsvc"
)

const (
	composerDraftsMaxEntries   = 256
	composerDraftFlushDebounce = 250 * time.Millisecond
)

type persistedComposerDraft struct {
	Key                      string                  `json:"key"`
	SessionID                string                  `json:"sessionId,omitempty"`
	ProjectID                string                  `json:"projectId,omitempty"`
	Draft                    string                  `json:"draft,omitempty"`
	EngineOverride           string                  `json:"engineOverride,omitempty"`
	ModelOverride            string                  `json:"modelOverride,omitempty"`
	EffortOverride           string                  `json:"effortOverride,omitempty"`
	SandboxOverride          string                  `json:"sandboxOverride,omitempty"`
	ContextWindowOverride    string                  `json:"contextWindowOverride,omitempty"`
	AlwaysThinkingOverride   *bool                   `json:"alwaysThinkingOverride,omitempty"`
	UltracodeOverride        *bool                   `json:"ultracodeOverride,omitempty"`
	ProviderInstanceOverride string                  `json:"providerInstanceOverride,omitempty"`
	Attachments              []string                `json:"attachments,omitempty"`
	Media                    []agentsvc.MediaInput   `json:"media,omitempty"`
	SelectedSkills           []agentsvc.SkillInput   `json:"selectedSkills,omitempty"`
	Mentions                 []agentsvc.MentionInput `json:"mentions,omitempty"`
	ReqActiveID              string                  `json:"reqActiveId,omitempty"`
	ReqQuestionIdx           int                     `json:"reqQuestionIdx,omitempty"`
	ReqScopeSession          bool                    `json:"reqScopeSession,omitempty"`
	ReqDraftAnswers          map[string][]string     `json:"reqDraftAnswers,omitempty"`
	ReqOtherSelected         map[string]bool         `json:"reqOtherSelected,omitempty"`
	ReqOtherText             map[string]string       `json:"reqOtherText,omitempty"`
	ReqMultiSelect           map[string]bool         `json:"reqMultiSelect,omitempty"`
	UpdatedAtMs              int64                   `json:"updatedAtMs,omitempty"`
}

type composerDraftSnapshot struct {
	key                      string
	draft                    string
	engineOverride           string
	modelOverride            string
	effortOverride           string
	sandboxOverride          string
	contextWindowOverride    string
	alwaysThinkingOverride   *bool
	ultracodeOverride        *bool
	providerInstanceOverride string
	attachments              []string
	media                    []agentsvc.MediaInput
	selectedSkills           []agentsvc.SkillInput
	mentions                 []agentsvc.MentionInput
	reqActiveID              string
	reqQuestionIdx           int
	reqScopeSession          bool
	reqDraftAnswers          map[string][]string
	reqOtherSelected         map[string]bool
	reqOtherText             map[string]string
	reqMultiSelect           map[string]bool
}

type composerDraftsState struct {
	loaded         bool
	entries        map[string]persistedComposerDraft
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

func agentSessionDraftKey(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ""
	}
	return "sess:" + sid
}

func agentUnboundDraftKey(projectID string) string {
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return "draft:_default"
	}
	return "draft:" + pid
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
		st.entries = make(map[string]persistedComposerDraft)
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

func (a *app) getPersistedComposerDraft(key string) (persistedComposerDraft, bool) {
	if a == nil || key == "" {
		return persistedComposerDraft{}, false
	}
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	ensureComposerDraftsLoadedLocked(st)
	d, ok := st.entries[key]
	if ok {
		d = clonePersistedComposerDraft(d)
	}
	st.writeMu.Unlock()
	return d, ok
}

func clonePersistedComposerDraft(d persistedComposerDraft) persistedComposerDraft {
	out := d
	out.Attachments = cloneAgentStrings(d.Attachments)
	out.Media = cloneAgentMedia(d.Media)
	out.SelectedSkills = cloneAgentSkills(d.SelectedSkills)
	out.Mentions = cloneAgentMentions(d.Mentions)
	out.ReqDraftAnswers = cloneAgentStringSliceMap(d.ReqDraftAnswers)
	out.ReqOtherSelected = cloneAgentBoolMap(d.ReqOtherSelected)
	out.ReqOtherText = cloneAgentStringMap(d.ReqOtherText)
	out.ReqMultiSelect = cloneAgentBoolMap(d.ReqMultiSelect)
	return out
}

func persistedComposerDraftHasRequestContent(d persistedComposerDraft) bool {
	return len(d.ReqDraftAnswers) > 0 ||
		len(d.ReqOtherSelected) > 0 ||
		len(d.ReqOtherText) > 0 ||
		len(d.ReqMultiSelect) > 0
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

func captureComposerDraftSnapshot(key string, pv *agentPaneView) composerDraftSnapshot {
	if pv == nil {
		return composerDraftSnapshot{key: key}
	}
	return composerDraftSnapshot{
		key:                      key,
		draft:                    pv.draft,
		engineOverride:           pv.pickerUI.engineOverride,
		modelOverride:            pv.pickerUI.modelOverride,
		effortOverride:           pv.pickerUI.effortOverride,
		sandboxOverride:          pv.pickerUI.sandboxOverride,
		contextWindowOverride:    pv.pickerUI.contextWindowOverride,
		alwaysThinkingOverride:   cloneBoolPtr(pv.alwaysThinkingOverride),
		ultracodeOverride:        cloneBoolPtr(pv.ultracodeOverride),
		providerInstanceOverride: pv.providerInstanceOverride,
		attachments:              cloneAgentStrings(pv.attachments),
		media:                    cloneAgentMedia(pv.media),
		selectedSkills:           cloneAgentSkills(pv.selectedSkills),
		mentions:                 cloneAgentMentions(pv.mentions),
		reqActiveID:              pv.reqDeck.reqActiveID,
		reqQuestionIdx:           pv.reqDeck.reqQuestionIdx,
		reqScopeSession:          pv.reqDeck.reqScopeSession,
		reqDraftAnswers:          cloneAgentStringSliceMap(pv.reqDeck.reqDraftAnswers),
		reqOtherSelected:         cloneAgentBoolMap(pv.reqDeck.reqOtherSelected),
		reqOtherText:             cloneAgentStringMap(pv.reqDeck.reqOtherText),
		reqMultiSelect:           cloneAgentBoolMap(pv.reqDeck.reqMultiSelect),
	}
}

func composerDraftSnapshotsEqual(a, b composerDraftSnapshot) bool {
	if a.key != b.key ||
		a.draft != b.draft ||
		a.engineOverride != b.engineOverride ||
		a.modelOverride != b.modelOverride ||
		a.effortOverride != b.effortOverride ||
		a.sandboxOverride != b.sandboxOverride ||
		a.contextWindowOverride != b.contextWindowOverride ||
		!boolPtrEqual(a.alwaysThinkingOverride, b.alwaysThinkingOverride) ||
		!boolPtrEqual(a.ultracodeOverride, b.ultracodeOverride) ||
		a.providerInstanceOverride != b.providerInstanceOverride ||
		a.reqActiveID != b.reqActiveID ||
		a.reqQuestionIdx != b.reqQuestionIdx ||
		a.reqScopeSession != b.reqScopeSession {
		return false
	}
	if len(a.attachments) != len(b.attachments) ||
		len(a.media) != len(b.media) ||
		len(a.selectedSkills) != len(b.selectedSkills) ||
		len(a.mentions) != len(b.mentions) ||
		len(a.reqDraftAnswers) != len(b.reqDraftAnswers) ||
		len(a.reqOtherSelected) != len(b.reqOtherSelected) ||
		len(a.reqOtherText) != len(b.reqOtherText) ||
		len(a.reqMultiSelect) != len(b.reqMultiSelect) {
		return false
	}
	if !slices.Equal(a.attachments, b.attachments) ||
		!slices.Equal(a.media, b.media) ||
		!slices.Equal(a.selectedSkills, b.selectedSkills) ||
		!slices.Equal(a.mentions, b.mentions) {
		return false
	}
	if !maps.Equal(a.reqOtherSelected, b.reqOtherSelected) ||
		!maps.Equal(a.reqOtherText, b.reqOtherText) ||
		!maps.Equal(a.reqMultiSelect, b.reqMultiSelect) {
		return false
	}
	for k, av := range a.reqDraftAnswers {
		bv, ok := b.reqDraftAnswers[k]
		if !ok || !slices.Equal(av, bv) {
			return false
		}
	}
	return true
}

func persistedComposerDraftsEqual(a, b persistedComposerDraft) bool {
	return a.Key == b.Key &&
		a.SessionID == b.SessionID &&
		a.ProjectID == b.ProjectID &&
		composerDraftSnapshotsEqual(
			composerDraftSnapshot{
				key:                      a.Key,
				draft:                    a.Draft,
				engineOverride:           a.EngineOverride,
				modelOverride:            a.ModelOverride,
				effortOverride:           a.EffortOverride,
				sandboxOverride:          a.SandboxOverride,
				contextWindowOverride:    a.ContextWindowOverride,
				alwaysThinkingOverride:   a.AlwaysThinkingOverride,
				ultracodeOverride:        a.UltracodeOverride,
				providerInstanceOverride: a.ProviderInstanceOverride,
				attachments:              a.Attachments,
				media:                    a.Media,
				selectedSkills:           a.SelectedSkills,
				mentions:                 a.Mentions,
				reqActiveID:              a.ReqActiveID,
				reqQuestionIdx:           a.ReqQuestionIdx,
				reqScopeSession:          a.ReqScopeSession,
				reqDraftAnswers:          a.ReqDraftAnswers,
				reqOtherSelected:         a.ReqOtherSelected,
				reqOtherText:             a.ReqOtherText,
				reqMultiSelect:           a.ReqMultiSelect,
			},
			composerDraftSnapshot{
				key:                      b.Key,
				draft:                    b.Draft,
				engineOverride:           b.EngineOverride,
				modelOverride:            b.ModelOverride,
				effortOverride:           b.EffortOverride,
				sandboxOverride:          b.SandboxOverride,
				contextWindowOverride:    b.ContextWindowOverride,
				alwaysThinkingOverride:   b.AlwaysThinkingOverride,
				ultracodeOverride:        b.UltracodeOverride,
				providerInstanceOverride: b.ProviderInstanceOverride,
				attachments:              b.Attachments,
				media:                    b.Media,
				selectedSkills:           b.SelectedSkills,
				mentions:                 b.Mentions,
				reqActiveID:              b.ReqActiveID,
				reqQuestionIdx:           b.ReqQuestionIdx,
				reqScopeSession:          b.ReqScopeSession,
				reqDraftAnswers:          b.ReqDraftAnswers,
				reqOtherSelected:         b.ReqOtherSelected,
				reqOtherText:             b.ReqOtherText,
				reqMultiSelect:           b.ReqMultiSelect,
			},
		)
}

func buildPersistedComposerDraftFromPane(key, sessionID, projectID string, pv *agentPaneView, nowMs int64) (persistedComposerDraft, bool) {
	if !agentPaneHasPersistableDraft(pv) {
		return persistedComposerDraft{}, false
	}
	d := persistedComposerDraft{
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
	// Unbound New Session drafts keep engine/model/effort/Claude options in composerPreferences;
	// bound sessions persist explicit composer overrides alongside the draft.
	if sessionID != "" {
		d.EngineOverride = pv.pickerUI.engineOverride
		d.ModelOverride = pv.pickerUI.modelOverride
		d.EffortOverride = pv.pickerUI.effortOverride
		d.ContextWindowOverride = pv.pickerUI.contextWindowOverride
		d.AlwaysThinkingOverride = cloneBoolPtr(pv.alwaysThinkingOverride)
		d.UltracodeOverride = cloneBoolPtr(pv.ultracodeOverride)
		d.ProviderInstanceOverride = pv.providerInstanceOverride
	}
	return d, true
}

func buildPersistedComposerDraftFromSessionView(sessionID string, sv *agentSessionView, nowMs int64) (persistedComposerDraft, bool) {
	if sv == nil || sessionID == "" {
		return persistedComposerDraft{}, false
	}
	tmp := &agentPaneView{
		draft:                    sv.savedPane.savedDraft,
		alwaysThinkingOverride:   cloneBoolPtr(sv.savedPane.savedAlwaysThinkingOverride),
		ultracodeOverride:        cloneBoolPtr(sv.savedPane.savedUltracodeOverride),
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
	return buildPersistedComposerDraftFromPane(agentSessionDraftKey(sessionID), sessionID, "", tmp, nowMs)
}

func applyPersistedDraftFieldsToPane(d persistedComposerDraft, pv *agentPaneView) {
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
		pv.alwaysThinkingOverride = cloneBoolPtr(d.AlwaysThinkingOverride)
		pv.ultracodeOverride = cloneBoolPtr(d.UltracodeOverride)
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

func applyPersistedDraftToPane(d persistedComposerDraft, pv *agentPaneView) {
	if pv == nil {
		return
	}
	applyPersistedDraftFieldsToPane(d, pv)
	pv.resetComposerTransientState()
}

func persistedDraftMatchesPane(key string, d persistedComposerDraft, pv *agentPaneView) bool {
	if pv == nil {
		return true
	}
	projected := agentPaneView{
		alwaysThinkingOverride:   cloneBoolPtr(pv.alwaysThinkingOverride),
		ultracodeOverride:        cloneBoolPtr(pv.ultracodeOverride),
		providerInstanceOverride: pv.providerInstanceOverride,
		pickerUI: paneModelPickerState{
			engineOverride:        pv.pickerUI.engineOverride,
			modelOverride:         pv.pickerUI.modelOverride,
			effortOverride:        pv.pickerUI.effortOverride,
			contextWindowOverride: pv.pickerUI.contextWindowOverride,
		},
	}
	applyPersistedDraftFieldsToPane(d, &projected)
	return composerDraftSnapshotsEqual(
		captureComposerDraftSnapshot(key, pv),
		captureComposerDraftSnapshot(key, &projected),
	)
}

func applyPersistedDraftToSessionView(d persistedComposerDraft, sv *agentSessionView) {
	if sv == nil {
		return
	}
	sv.savedPane.savedDraft = d.Draft
	sv.savedPane.savedEngineOverride = d.EngineOverride
	sv.savedPane.savedModelOverride = d.ModelOverride
	sv.savedPane.savedEffortOverride = d.EffortOverride
	sv.savedPane.savedSandboxOverride = d.SandboxOverride
	sv.savedPane.savedContextWindowOverride = d.ContextWindowOverride
	sv.savedPane.savedAlwaysThinkingOverride = cloneBoolPtr(d.AlwaysThinkingOverride)
	sv.savedPane.savedUltracodeOverride = cloneBoolPtr(d.UltracodeOverride)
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
		return agentSessionDraftKey(blk.SessionID), blk.SessionID, ""
	}
	projectID = a.agentDraftProjectIDForPane(blk, pv, fallbackProjectID)
	return agentUnboundDraftKey(projectID), "", projectID
}

func (a *app) setPersistedComposerDraft(key string, entry persistedComposerDraft, ok bool) bool {
	if a == nil || key == "" {
		return false
	}
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	ensureComposerDraftsLoadedLocked(st)
	if st.entries == nil {
		st.entries = make(map[string]persistedComposerDraft)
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
	if existing, exists := st.entries[key]; exists && persistedComposerDraftsEqual(existing, entry) {
		return false
	}
	entry.UpdatedAtMs = nextLocalTs(entry.UpdatedAtMs)
	st.entries[key] = clonePersistedComposerDraft(entry)
	st.pendingKeys[key] = true
	if len(st.entries) > composerDraftsMaxEntries {
		pruneOldestPersistedComposerDrafts(st.entries, composerDraftsMaxEntries)
	}
	st.dirty = true
	return true
}

func pruneOldestPersistedComposerDrafts(entries map[string]persistedComposerDraft, maxEntries int) {
	if len(entries) <= maxEntries || maxEntries < 0 {
		return
	}
	type item struct {
		key string
		ts  int64
	}
	list := make([]item, 0, len(entries))
	for k, v := range entries {
		list = append(list, item{key: k, ts: v.UpdatedAtMs})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].ts != list[j].ts {
			return list[i].ts < list[j].ts
		}
		return list[i].key < list[j].key
	})
	excess := len(list) - maxEntries
	for i := 0; i < excess; i++ {
		delete(entries, list[i].key)
	}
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
		if blk == nil && a.term.sessionLayouts != nil {
			for _, stash := range a.term.sessionLayouts {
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
		if composerDraftSnapshotsEqual(snap, pv.citations.lastSyncedDraft) {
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
	if composerDraftSnapshotsEqual(snap, pv.citations.lastSyncedDraft) {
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
	if a.setPersistedComposerDraft(key, persistedComposerDraft{}, false) {
		a.flushComposerDraftsNow()
	}
}

func (a *app) clearPersistedComposerDraftByKey(key string) {
	if a == nil || key == "" {
		return
	}
	if a.setPersistedComposerDraft(key, persistedComposerDraft{}, false) {
		a.flushComposerDraftsNow()
	}
}

func (a *app) deletePersistedSessionDrafts(sessionIDs ...string) {
	if a == nil || len(sessionIDs) == 0 {
		return
	}
	changed := false
	for _, sid := range sessionIDs {
		key := agentSessionDraftKey(sid)
		if key != "" && a.setPersistedComposerDraft(key, persistedComposerDraft{}, false) {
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
	key := agentSessionDraftKey(sessionID)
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
	key := agentSessionDraftKey(sessionID)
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
	key := agentUnboundDraftKey(projectID)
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
	if !agentPaneHasRequestDraft(pv) && persistedComposerDraftHasRequestContent(d) {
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

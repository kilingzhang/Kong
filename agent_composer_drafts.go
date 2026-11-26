package main

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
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

type composerDraftsFile struct {
	Version int                               `json:"version"`
	Drafts  map[string]persistedComposerDraft `json:"drafts,omitempty"`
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
	loaded          bool
	entries         map[string]persistedComposerDraft
	pendingKeys     map[string]bool // keys modified since last RPC sync (true=put, false=delete)
	dirty           bool
	timer           *time.Timer
	latestQueuedSeq atomic.Uint64
	writeMu         sync.Mutex
	nowFn           func() time.Time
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
}

func (a *app) ensureComposerDraftsLoaded() {
	if a == nil {
		return
	}
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	ensureComposerDraftsLoadedLocked(st)
	st.writeMu.Unlock()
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

func persistedComposerDraftHasContent(d persistedComposerDraft) bool {
	return d.Draft != "" ||
		len(d.Attachments) > 0 ||
		len(d.Media) > 0 ||
		len(d.SelectedSkills) > 0 ||
		len(d.Mentions) > 0 ||
		persistedComposerDraftHasRequestContent(d)
}

func agentPaneHasRequestDraft(pv *agentPaneView) bool {
	if pv == nil {
		return false
	}
	return len(pv.reqDraftAnswers) > 0 ||
		len(pv.reqOtherSelected) > 0 ||
		len(pv.reqOtherText) > 0 ||
		len(pv.reqMultiSelect) > 0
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
		engineOverride:           pv.engineOverride,
		modelOverride:            pv.modelOverride,
		effortOverride:           pv.effortOverride,
		sandboxOverride:          pv.sandboxOverride,
		contextWindowOverride:    pv.contextWindowOverride,
		alwaysThinkingOverride:   cloneBoolPtr(pv.alwaysThinkingOverride),
		ultracodeOverride:        cloneBoolPtr(pv.ultracodeOverride),
		providerInstanceOverride: pv.providerInstanceOverride,
		attachments:              cloneAgentStrings(pv.attachments),
		media:                    cloneAgentMedia(pv.media),
		selectedSkills:           cloneAgentSkills(pv.selectedSkills),
		mentions:                 cloneAgentMentions(pv.mentions),
		reqActiveID:              pv.reqActiveID,
		reqQuestionIdx:           pv.reqQuestionIdx,
		reqScopeSession:          pv.reqScopeSession,
		reqDraftAnswers:          cloneAgentStringSliceMap(pv.reqDraftAnswers),
		reqOtherSelected:         cloneAgentBoolMap(pv.reqOtherSelected),
		reqOtherText:             cloneAgentStringMap(pv.reqOtherText),
		reqMultiSelect:           cloneAgentBoolMap(pv.reqMultiSelect),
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
		SandboxOverride:  pv.sandboxOverride,
		Attachments:      cloneAgentStrings(pv.attachments),
		Media:            cloneAgentMedia(pv.media),
		SelectedSkills:   cloneAgentSkills(pv.selectedSkills),
		Mentions:         cloneAgentMentions(pv.mentions),
		ReqActiveID:      pv.reqActiveID,
		ReqQuestionIdx:   pv.reqQuestionIdx,
		ReqScopeSession:  pv.reqScopeSession,
		ReqDraftAnswers:  cloneAgentStringSliceMap(pv.reqDraftAnswers),
		ReqOtherSelected: cloneAgentBoolMap(pv.reqOtherSelected),
		ReqOtherText:     cloneAgentStringMap(pv.reqOtherText),
		ReqMultiSelect:   cloneAgentBoolMap(pv.reqMultiSelect),
		UpdatedAtMs:      nowMs,
	}
	// Unbound New Session drafts keep engine/model/effort/Claude options in composerPreferences;
	// bound sessions persist explicit composer overrides alongside the draft.
	if sessionID != "" {
		d.EngineOverride = pv.engineOverride
		d.ModelOverride = pv.modelOverride
		d.EffortOverride = pv.effortOverride
		d.ContextWindowOverride = pv.contextWindowOverride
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
		draft:                    sv.savedDraft,
		engineOverride:           sv.savedEngineOverride,
		modelOverride:            sv.savedModelOverride,
		effortOverride:           sv.savedEffortOverride,
		sandboxOverride:          sv.savedSandboxOverride,
		contextWindowOverride:    sv.savedContextWindowOverride,
		alwaysThinkingOverride:   cloneBoolPtr(sv.savedAlwaysThinkingOverride),
		ultracodeOverride:        cloneBoolPtr(sv.savedUltracodeOverride),
		providerInstanceOverride: sv.savedProviderInstanceOverride,
		attachments:              sv.savedAttachments,
		media:                    sv.savedMedia,
		selectedSkills:           sv.savedSelectedSkills,
		mentions:                 sv.savedMentions,
		reqQuestionIdx:           sv.savedReqQuestionIdx,
		reqActiveID:              sv.savedReqActiveID,
		reqScopeSession:          sv.savedReqScopeSession,
		reqDraftAnswers:          sv.savedReqDraftAnswers,
		reqOtherSelected:         sv.savedReqOtherSelected,
		reqOtherText:             sv.savedReqOtherText,
		reqMultiSelect:           sv.savedReqMultiSelect,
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
			pv.engineOverride = d.EngineOverride
		}
		pv.modelOverride = d.ModelOverride
		pv.effortOverride = d.EffortOverride
		pv.contextWindowOverride = d.ContextWindowOverride
		pv.alwaysThinkingOverride = cloneBoolPtr(d.AlwaysThinkingOverride)
		pv.ultracodeOverride = cloneBoolPtr(d.UltracodeOverride)
		pv.providerInstanceOverride = d.ProviderInstanceOverride
	}
	pv.sandboxOverride = d.SandboxOverride
	pv.attachments = cloneAgentStrings(d.Attachments)
	pv.media = cloneAgentMedia(d.Media)
	if len(pv.attachments) > 0 || len(pv.media) > 0 {
		pv.media, pv.attachments = agentNormalizeMediaAndAttachments(pv.media, pv.attachments)
	}
	pv.selectedSkills = cloneAgentSkills(d.SelectedSkills)
	pv.mentions = cloneAgentMentions(d.Mentions)
	pv.reqActiveID = d.ReqActiveID
	pv.reqQuestionIdx = d.ReqQuestionIdx
	pv.reqScopeSession = d.ReqScopeSession
	pv.reqDraftAnswers = cloneAgentStringSliceMap(d.ReqDraftAnswers)
	pv.reqOtherSelected = cloneAgentBoolMap(d.ReqOtherSelected)
	pv.reqOtherText = cloneAgentStringMap(d.ReqOtherText)
	pv.reqMultiSelect = cloneAgentBoolMap(d.ReqMultiSelect)
}

func applyPersistedDraftToPane(d persistedComposerDraft, pv *agentPaneView) {
	if pv == nil {
		return
	}
	applyPersistedDraftFieldsToPane(d, pv)
	pv.resetComposerTransientM2()
}

func persistedDraftMatchesPane(key string, d persistedComposerDraft, pv *agentPaneView) bool {
	if pv == nil {
		return true
	}
	projected := agentPaneView{
		engineOverride:           pv.engineOverride,
		modelOverride:            pv.modelOverride,
		effortOverride:           pv.effortOverride,
		contextWindowOverride:    pv.contextWindowOverride,
		alwaysThinkingOverride:   cloneBoolPtr(pv.alwaysThinkingOverride),
		ultracodeOverride:        cloneBoolPtr(pv.ultracodeOverride),
		providerInstanceOverride: pv.providerInstanceOverride,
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
	sv.savedDraft = d.Draft
	sv.savedEngineOverride = d.EngineOverride
	sv.savedModelOverride = d.ModelOverride
	sv.savedEffortOverride = d.EffortOverride
	sv.savedSandboxOverride = d.SandboxOverride
	sv.savedContextWindowOverride = d.ContextWindowOverride
	sv.savedAlwaysThinkingOverride = cloneBoolPtr(d.AlwaysThinkingOverride)
	sv.savedUltracodeOverride = cloneBoolPtr(d.UltracodeOverride)
	sv.savedProviderInstanceOverride = d.ProviderInstanceOverride
	sv.savedAttachments = cloneAgentStrings(d.Attachments)
	sv.savedMedia = cloneAgentMedia(d.Media)
	sv.savedSelectedSkills = cloneAgentSkills(d.SelectedSkills)
	sv.savedMentions = cloneAgentMentions(d.Mentions)
	sv.savedReqActiveID = d.ReqActiveID
	sv.savedReqQuestionIdx = d.ReqQuestionIdx
	sv.savedReqScopeSession = d.ReqScopeSession
	sv.savedReqDraftAnswers = cloneAgentStringSliceMap(d.ReqDraftAnswers)
	sv.savedReqOtherSelected = cloneAgentBoolMap(d.ReqOtherSelected)
	sv.savedReqOtherText = cloneAgentStringMap(d.ReqOtherText)
	sv.savedReqMultiSelect = cloneAgentBoolMap(d.ReqMultiSelect)
	sv.hasSavedPaneState = true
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
	if !ok {
		if _, exists := st.entries[key]; !exists {
			return false
		}
		delete(st.entries, key)
		st.pendingKeys[key] = false
		st.dirty = true
		return true
	}
	entry.Key = key
	if existing, exists := st.entries[key]; exists && persistedComposerDraftsEqual(existing, entry) {
		return false
	}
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
	if !a.runtimeReady {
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

type composerDraftRPCMutation struct {
	nodeID string
	key    string
	put    bool
	draft  agentsvc.ComposerDraft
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

func persistedToAgentsvcDraft(d persistedComposerDraft) agentsvc.ComposerDraft {
	_, rawSession := splitServerEntityID(d.SessionID)
	_, rawProject := splitServerEntityID(d.ProjectID)
	return agentsvc.ComposerDraft{
		Key:                      unqualifyComposerDraftKey(d.Key),
		SessionID:                rawSession,
		ProjectID:                rawProject,
		Draft:                    d.Draft,
		EngineOverride:           d.EngineOverride,
		ModelOverride:            d.ModelOverride,
		EffortOverride:           d.EffortOverride,
		SandboxOverride:          d.SandboxOverride,
		ContextWindowOverride:    d.ContextWindowOverride,
		AlwaysThinkingOverride:   cloneBoolPtr(d.AlwaysThinkingOverride),
		UltracodeOverride:        cloneBoolPtr(d.UltracodeOverride),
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

func draftKeyOwnerNodeID(key string, entry persistedComposerDraft) string {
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

func (a *app) drainComposerDraftRPCMutations() []composerDraftRPCMutation {
	if a == nil {
		return nil
	}
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	ensureComposerDraftsLoadedLocked(st)
	if !st.dirty && len(st.pendingKeys) == 0 {
		return nil
	}
	st.dirty = false
	if len(st.pendingKeys) == 0 {
		return nil
	}
	ops := make([]composerDraftRPCMutation, 0, len(st.pendingKeys))
	for key, isPut := range st.pendingKeys {
		entry := st.entries[key]
		op := composerDraftRPCMutation{
			nodeID: draftKeyOwnerNodeID(key, entry),
			key:    unqualifyComposerDraftKey(key),
			put:    isPut,
		}
		if isPut {
			op.draft = persistedToAgentsvcDraft(entry)
		}
		ops = append(ops, op)
	}
	clear(st.pendingKeys)
	return ops
}

func (a *app) sendComposerDraftRPCMutations(ops []composerDraftRPCMutation) {
	if len(ops) == 0 || a.gateway() == nil {
		return
	}
	for _, op := range ops {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		if op.put {
			_, _, _ = a.callNodeRaw(ctx, op.nodeID, "draft.put", map[string]any{"draft": op.draft})
		} else {
			_, _, _ = a.callNodeRaw(ctx, op.nodeID, "draft.delete", map[string]any{"key": op.key})
		}
		cancel()
	}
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
	ops := a.drainComposerDraftRPCMutations()
	if len(ops) == 0 {
		return
	}
	a.runAgentRPC(func() { a.sendComposerDraftRPCMutations(ops) })
}

func (a *app) hasPendingComposerDraftMutation(key string) bool {
	if a == nil || key == "" {
		return false
	}
	st := &a.agent.composerDrafts
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	_, pending := st.pendingKeys[key]
	return pending
}

// handleServerDraftChangedEvent applies live draft_changed updates broadcast by
// any mesh node so open composer panes stay synchronized across devices.
func (a *app) handleServerDraftChangedEvent(nodeID string, raw json.RawMessage) {
	if a == nil || len(raw) == 0 {
		return
	}
	var ev agentsvc.DraftEvent
	if err := json.Unmarshal(raw, &ev); err != nil || strings.TrimSpace(ev.Key) == "" {
		return
	}
	sid := normalizeServerID(nodeID)
	qKey := qualifyComposerDraftKey(sid, ev.Key)
	// Ignore stale server broadcasts while a newer local mutation for this key
	// is waiting in the debounce queue to be flushed.
	if a.hasPendingComposerDraftMutation(qKey) {
		return
	}
	if ev.Action == "delete" || ev.Draft == nil {
		st := &a.agent.composerDrafts
		st.writeMu.Lock()
		ensureComposerDraftsLoadedLocked(st)
		delete(st.entries, qKey)
		st.writeMu.Unlock()
		a.applyLiveComposerDraftToOpenPanes(qKey, persistedComposerDraft{}, false)
		return
	}
	d := *ev.Draft
	a.applyServerDraftsSnapshot(sid, map[string]agentsvc.ComposerDraft{ev.Key: d})
	if updated, ok := a.getPersistedComposerDraft(qKey); ok {
		a.applyLiveComposerDraftToOpenPanes(qKey, updated, true)
	}
}

func (a *app) applyLiveComposerDraftToOpenPanes(key string, entry persistedComposerDraft, hasEntry bool) {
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
				applyPersistedDraftToSessionView(persistedComposerDraft{}, sv)
				sv.hasSavedPaneState = false
			}
		}
	}
	target := persistedComposerDraft{Key: key}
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
		if !composerDraftSnapshotsEqual(curSnap, pv.lastSyncedDraft) {
			continue
		}
		// Skip self-echoes / identical server broadcasts so active transient UI
		// (citation comment editor, trigger popups, selection highlights) is not reset.
		if persistedDraftMatchesPane(paneKey, target, pv) {
			pv.draftRestoredKey = key
			continue
		}
		if pv.citationComment != nil || pv.pendingTextReplace != nil {
			continue
		}
		applyPersistedDraftToPane(target, pv)
		pv.draftRestoredKey = key
		pv.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
		changed = true
	}
	if changed {
		a.invalidateAllWindows()
	}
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
			for _, hidden := range a.hiddenRightPanels {
				if hidden != nil && hidden.SubBlocks[blockID] != nil {
					blk = hidden.SubBlocks[blockID]
					break
				}
			}
		}
		if blk == nil || blk.Kind != blockKindAgentChat {
			continue
		}
		if blk.SessionID == "" && pv.creatingSession {
			continue
		}
		key, sessID, projID := a.composerDraftKeyForPane(blk, pv, "")
		snap := captureComposerDraftSnapshot(key, pv)
		if composerDraftSnapshotsEqual(snap, pv.lastSyncedDraft) {
			continue
		}
		pv.lastSyncedDraft = snap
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
	ops := a.drainComposerDraftRPCMutations()
	if len(ops) == 0 {
		return
	}
	if a.runtimeReady {
		a.runAgentRPC(func() { a.sendComposerDraftRPCMutations(ops) })
	} else {
		a.sendComposerDraftRPCMutations(ops)
	}
}

func (a *app) syncComposerDraftForPane(blk *UIBlock, pv *agentPaneView) {
	if a == nil || blk == nil || pv == nil || blk.Kind != blockKindAgentChat {
		return
	}
	if blk.SessionID == "" && pv.creatingSession {
		return
	}
	key, sessID, projID := a.composerDraftKeyForPane(blk, pv, "")
	snap := captureComposerDraftSnapshot(key, pv)
	if composerDraftSnapshotsEqual(snap, pv.lastSyncedDraft) {
		return
	}
	pv.lastSyncedDraft = snap
	entry, ok := buildPersistedComposerDraftFromPane(key, sessID, projID, pv, a.composerDraftsNow().UnixMilli())
	if a.setPersistedComposerDraft(key, entry, ok) {
		a.scheduleComposerDraftFlush()
	}
}

func (a *app) syncComposerDraftForBlockID(blockID string) {
	if a == nil || blockID == "" {
		return
	}
	blk := a.ensureLayout().Blocks[blockID]
	pv := a.agent.panes[blockID]
	if blk != nil && pv != nil {
		a.syncComposerDraftForPane(blk, pv)
	}
}

func (a *app) clearPersistedComposerDraftForPane(blk *UIBlock, pv *agentPaneView) {
	if a == nil || blk == nil || pv == nil {
		return
	}
	key, _, _ := a.composerDraftKeyForPane(blk, pv, "")
	pv.draftRestoredKey = key
	pv.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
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
	if blk.SessionID == "" && pv.creatingSession {
		return
	}
	key, sessID, projID := a.composerDraftKeyForPane(blk, pv, fallbackProjectID)
	entry, ok := buildPersistedComposerDraftFromPane(key, sessID, projID, pv, a.composerDraftsNow().UnixMilli())
	pv.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
	if a.setPersistedComposerDraft(key, entry, ok) {
		a.flushComposerDraftsNow()
	}
}

func (a *app) restorePersistedSessionDraftToView(sessionID string, sv *agentSessionView) bool {
	if a == nil || sessionID == "" || sv == nil || sv.hasSavedPaneState {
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
		pv.draftRestoredKey = key
		pv.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
		return false
	}
	applyPersistedDraftToPane(d, pv)
	pv.draftRestoredKey = key
	pv.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
	return true
}

func (a *app) ensurePaneComposerDraftRestored(blk *UIBlock, pv *agentPaneView, fallbackProjectID string) {
	if a == nil || blk == nil || pv == nil || blk.Kind != blockKindAgentChat {
		return
	}
	if blk.SessionID == "" && pv.creatingSession {
		return
	}
	key, sessID, projID := a.composerDraftKeyForPane(blk, pv, fallbackProjectID)
	if key == "" || pv.draftRestoredKey == key {
		return
	}
	pv.draftRestoredKey = key
	if agentPaneHasPersistableDraft(pv) {
		return
	}
	if sessID != "" {
		sv := a.agent.ensureSessionView(sessID)
		if !sv.hasSavedPaneState {
			a.restorePersistedSessionDraftToView(sessID, sv)
		}
		if sv.hasSavedPaneState {
			restoreAgentPaneDraftFromSession(pv, sv)
		}
		pv.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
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
		pv.reqActiveID = d.ReqActiveID
		pv.reqQuestionIdx = d.ReqQuestionIdx
		pv.reqScopeSession = d.ReqScopeSession
		pv.reqDraftAnswers = cloneAgentStringSliceMap(d.ReqDraftAnswers)
		pv.reqOtherSelected = cloneAgentBoolMap(d.ReqOtherSelected)
		pv.reqOtherText = cloneAgentStringMap(d.ReqOtherText)
		pv.reqMultiSelect = cloneAgentBoolMap(d.ReqMultiSelect)
	}
	pv.draftRestoredKey = key
	pv.lastSyncedDraft = captureComposerDraftSnapshot(key, pv)
}

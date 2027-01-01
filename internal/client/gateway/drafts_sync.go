package gateway

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pathfmt"
)

func draftKeyOwnerServerID(qKey string, entry agentchat.PersistedDraft) string {
	if entry.SessionID != "" {
		sid, _ := pathfmt.SplitServerEntityID(entry.SessionID)
		return sid
	}
	if entry.ProjectID != "" {
		sid, _ := pathfmt.SplitServerEntityID(entry.ProjectID)
		return sid
	}
	if strings.HasPrefix(qKey, "sess:") {
		sid, _ := pathfmt.SplitServerEntityID(strings.TrimPrefix(qKey, "sess:"))
		return sid
	}
	if strings.HasPrefix(qKey, "draft:") {
		rest := strings.TrimPrefix(qKey, "draft:")
		if rest == "_default" {
			return LocalServerID
		}
		sid, _ := pathfmt.SplitServerEntityID(rest)
		return sid
	}
	return LocalServerID
}

func (g *Manager) applyServerDraftEntryLocked(st *agentchat.ComposerDraftsState, sid, rawKey string, d agentproto.ComposerDraft) string {
	qKey := agentchat.QualifyComposerDraftKey(sid, rawKey)
	if _, pending := st.PendingKeys[qKey]; pending || st.InFlightKeys[qKey] > 0 {
		return qKey
	}
	if d.UpdatedAtMs > 0 {
		if localAt := st.LastLocalAtMs[qKey]; localAt > 0 && d.UpdatedAtMs < localAt {
			return qKey
		}
		if existing, ok := st.Entries[qKey]; ok && existing.UpdatedAtMs > d.UpdatedAtMs {
			return qKey
		}
	}
	qSess := strings.TrimSpace(d.SessionID)
	if sid != LocalServerID && qSess != "" {
		qSess = pathfmt.QualifyServerEntityID(sid, qSess)
	}
	// The draft of a chat names only the chat: its project can live elsewhere.
	qProj := ""
	if qSess == "" {
		qProj = strings.TrimSpace(d.ProjectID)
	}
	if sid != LocalServerID && qProj != "" {
		qProj = pathfmt.QualifyServerEntityID(sid, qProj)
	}
	st.Entries[qKey] = agentchat.PersistedDraft{
		Key:                      qKey,
		SessionID:                qSess,
		ProjectID:                qProj,
		Draft:                    d.Draft,
		EngineOverride:           d.EngineOverride,
		ModelOverride:            d.ModelOverride,
		EffortOverride:           d.EffortOverride,
		ServiceTierOverride:      d.ServiceTierOverride,
		SandboxOverride:          d.SandboxOverride,
		ContextWindowOverride:    d.ContextWindowOverride,
		AlwaysThinkingOverride:   d.AlwaysThinkingOverride,
		UltracodeOverride:        d.UltracodeOverride,
		ProviderInstanceOverride: d.ProviderInstanceOverride,
		Attachments:              append([]string(nil), d.Attachments...),
		Media:                    append([]agentproto.MediaInput(nil), d.Media...),
		SelectedSkills:           append([]agentproto.SkillInput(nil), d.SelectedSkills...),
		Mentions:                 append([]agentproto.MentionInput(nil), d.Mentions...),
		ReqActiveID:              d.ReqActiveID,
		ReqQuestionIdx:           d.ReqQuestionIdx,
		ReqScopeSession:          d.ReqScopeSession,
		ReqDraftAnswers:          d.ReqDraftAnswers,
		ReqOtherSelected:         d.ReqOtherSelected,
		ReqOtherText:             d.ReqOtherText,
		ReqMultiSelect:           d.ReqMultiSelect,
		UpdatedAtMs:              d.UpdatedAtMs,
	}
	return qKey
}

// ApplyServerDraftUpdate applies one draft_changed upsert without pruning sibling keys.
func (g *Manager) ApplyServerDraftUpdate(serverID, rawKey string, d agentproto.ComposerDraft) {
	if g == nil || strings.TrimSpace(rawKey) == "" {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	st := g.host.ComposerDraftsState()
	st.WriteMu.Lock()
	defer st.WriteMu.Unlock()
	st.Loaded = true
	if st.Entries == nil {
		st.Entries = make(map[string]agentchat.PersistedDraft)
	}
	g.applyServerDraftEntryLocked(st, sid, rawKey, d)
}

// ApplyServerDraftsSnapshot merges authoritative drafts for serverID and prunes
// removed non-pending drafts belonging strictly to serverID.
func (g *Manager) ApplyServerDraftsSnapshot(serverID string, drafts map[string]agentproto.ComposerDraft) {
	if g == nil || drafts == nil {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	st := g.host.ComposerDraftsState()
	st.WriteMu.Lock()
	defer st.WriteMu.Unlock()
	st.Loaded = true
	if st.Entries == nil {
		st.Entries = make(map[string]agentchat.PersistedDraft, len(drafts))
	}
	present := make(map[string]bool, len(drafts))
	for k, d := range drafts {
		qKey := g.applyServerDraftEntryLocked(st, sid, k, d)
		present[qKey] = true
	}
	for k, existing := range st.Entries {
		if draftKeyOwnerServerID(k, existing) != sid || present[k] {
			continue
		}
		if _, pending := st.PendingKeys[k]; pending || st.InFlightKeys[k] > 0 {
			continue
		}
		delete(st.Entries, k)
	}
}

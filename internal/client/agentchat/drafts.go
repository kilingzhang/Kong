package agentchat

import (
	"kong/internal/agentproto"
	"maps"
	"slices"
	"sort"
	"strings"
)

// PersistedDraft holds a server-synced composer draft for a bound session or
// an unbound project draft pane.
type PersistedDraft struct {
	Key                      string                    `json:"key"`
	SessionID                string                    `json:"sessionId,omitempty"`
	ProjectID                string                    `json:"projectId,omitempty"`
	Draft                    string                    `json:"draft,omitempty"`
	EngineOverride           string                    `json:"engineOverride,omitempty"`
	ModelOverride            string                    `json:"modelOverride,omitempty"`
	EffortOverride           string                    `json:"effortOverride,omitempty"`
	ServiceTierOverride      string                    `json:"serviceTierOverride,omitempty"`
	SandboxOverride          string                    `json:"sandboxOverride,omitempty"`
	ContextWindowOverride    string                    `json:"contextWindowOverride,omitempty"`
	AlwaysThinkingOverride   *bool                     `json:"alwaysThinkingOverride,omitempty"`
	UltracodeOverride        *bool                     `json:"ultracodeOverride,omitempty"`
	ProviderInstanceOverride string                    `json:"providerInstanceOverride,omitempty"`
	Attachments              []string                  `json:"attachments,omitempty"`
	Media                    []agentproto.MediaInput   `json:"media,omitempty"`
	SelectedSkills           []agentproto.SkillInput   `json:"selectedSkills,omitempty"`
	Mentions                 []agentproto.MentionInput `json:"mentions,omitempty"`
	ReqActiveID              string                    `json:"reqActiveId,omitempty"`
	ReqQuestionIdx           int                       `json:"reqQuestionIdx,omitempty"`
	ReqScopeSession          bool                      `json:"reqScopeSession,omitempty"`
	ReqDraftAnswers          map[string][]string       `json:"reqDraftAnswers,omitempty"`
	ReqOtherSelected         map[string]bool           `json:"reqOtherSelected,omitempty"`
	ReqOtherText             map[string]string         `json:"reqOtherText,omitempty"`
	ReqMultiSelect           map[string]bool           `json:"reqMultiSelect,omitempty"`
	UpdatedAtMs              int64                     `json:"updatedAtMs,omitempty"`
}

// DraftSnapshot is a comparable immutable snapshot of composer fields used for
// dirty-checking before flushing drafts over RPC.
type DraftSnapshot struct {
	Key                      string
	Draft                    string
	EngineOverride           string
	ModelOverride            string
	EffortOverride           string
	ServiceTierOverride      string
	SandboxOverride          string
	ContextWindowOverride    string
	AlwaysThinkingOverride   *bool
	UltracodeOverride        *bool
	ProviderInstanceOverride string
	Attachments              []string
	Media                    []agentproto.MediaInput
	SelectedSkills           []agentproto.SkillInput
	Mentions                 []agentproto.MentionInput
	ReqActiveID              string
	ReqQuestionIdx           int
	ReqScopeSession          bool
	ReqDraftAnswers          map[string][]string
	ReqOtherSelected         map[string]bool
	ReqOtherText             map[string]string
	ReqMultiSelect           map[string]bool
}

// SessionDraftKey builds the canonical draft storage key for a session ID.
func SessionDraftKey(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ""
	}
	return "sess:" + sid
}

// UnboundDraftKey builds the canonical draft storage key for an unbound project draft.
func UnboundDraftKey(projectID string) string {
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return "draft:_default"
	}
	return "draft:" + pid
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func boolPtrEqual(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func cloneStringSliceMap(in map[string][]string) map[string][]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = slices.Clone(v)
	}
	return out
}

// CloneDraft returns a deep copy of d with independent slices, maps, and pointers.
func CloneDraft(d PersistedDraft) PersistedDraft {
	out := d
	out.AlwaysThinkingOverride = cloneBoolPtr(d.AlwaysThinkingOverride)
	out.UltracodeOverride = cloneBoolPtr(d.UltracodeOverride)
	out.Attachments = slices.Clone(d.Attachments)
	out.Media = slices.Clone(d.Media)
	out.SelectedSkills = slices.Clone(d.SelectedSkills)
	out.Mentions = slices.Clone(d.Mentions)
	out.ReqDraftAnswers = cloneStringSliceMap(d.ReqDraftAnswers)
	out.ReqOtherSelected = maps.Clone(d.ReqOtherSelected)
	out.ReqOtherText = maps.Clone(d.ReqOtherText)
	out.ReqMultiSelect = maps.Clone(d.ReqMultiSelect)
	return out
}

// DraftHasRequestContent reports whether d holds in-progress interactive request answers.
func DraftHasRequestContent(d PersistedDraft) bool {
	return len(d.ReqDraftAnswers) > 0 ||
		len(d.ReqOtherSelected) > 0 ||
		len(d.ReqOtherText) > 0 ||
		len(d.ReqMultiSelect) > 0
}

// DraftSnapshotsEqual reports whether two composer draft snapshots have identical values.
func DraftSnapshotsEqual(a, b DraftSnapshot) bool {
	if a.Key != b.Key ||
		a.Draft != b.Draft ||
		a.EngineOverride != b.EngineOverride ||
		a.ModelOverride != b.ModelOverride ||
		a.EffortOverride != b.EffortOverride ||
		a.ServiceTierOverride != b.ServiceTierOverride ||
		a.SandboxOverride != b.SandboxOverride ||
		a.ContextWindowOverride != b.ContextWindowOverride ||
		!boolPtrEqual(a.AlwaysThinkingOverride, b.AlwaysThinkingOverride) ||
		!boolPtrEqual(a.UltracodeOverride, b.UltracodeOverride) ||
		a.ProviderInstanceOverride != b.ProviderInstanceOverride ||
		a.ReqActiveID != b.ReqActiveID ||
		a.ReqQuestionIdx != b.ReqQuestionIdx ||
		a.ReqScopeSession != b.ReqScopeSession {
		return false
	}
	if len(a.Attachments) != len(b.Attachments) ||
		len(a.Media) != len(b.Media) ||
		len(a.SelectedSkills) != len(b.SelectedSkills) ||
		len(a.Mentions) != len(b.Mentions) ||
		len(a.ReqDraftAnswers) != len(b.ReqDraftAnswers) ||
		len(a.ReqOtherSelected) != len(b.ReqOtherSelected) ||
		len(a.ReqOtherText) != len(b.ReqOtherText) ||
		len(a.ReqMultiSelect) != len(b.ReqMultiSelect) {
		return false
	}
	if !slices.Equal(a.Attachments, b.Attachments) ||
		!slices.Equal(a.Media, b.Media) ||
		!slices.Equal(a.SelectedSkills, b.SelectedSkills) ||
		!slices.Equal(a.Mentions, b.Mentions) {
		return false
	}
	if !maps.Equal(a.ReqOtherSelected, b.ReqOtherSelected) ||
		!maps.Equal(a.ReqOtherText, b.ReqOtherText) ||
		!maps.Equal(a.ReqMultiSelect, b.ReqMultiSelect) {
		return false
	}
	for k, av := range a.ReqDraftAnswers {
		bv, ok := b.ReqDraftAnswers[k]
		if !ok || !slices.Equal(av, bv) {
			return false
		}
	}
	return true
}

// SnapshotFromDraft converts a PersistedDraft into a DraftSnapshot for comparison.
func SnapshotFromDraft(d PersistedDraft) DraftSnapshot {
	return DraftSnapshot{
		Key:                      d.Key,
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
		Attachments:              d.Attachments,
		Media:                    d.Media,
		SelectedSkills:           d.SelectedSkills,
		Mentions:                 d.Mentions,
		ReqActiveID:              d.ReqActiveID,
		ReqQuestionIdx:           d.ReqQuestionIdx,
		ReqScopeSession:          d.ReqScopeSession,
		ReqDraftAnswers:          d.ReqDraftAnswers,
		ReqOtherSelected:         d.ReqOtherSelected,
		ReqOtherText:             d.ReqOtherText,
		ReqMultiSelect:           d.ReqMultiSelect,
	}
}

// DraftsEqual reports whether two PersistedDraft entries hold equivalent content.
func DraftsEqual(a, b PersistedDraft) bool {
	return a.Key == b.Key &&
		a.SessionID == b.SessionID &&
		a.ProjectID == b.ProjectID &&
		DraftSnapshotsEqual(SnapshotFromDraft(a), SnapshotFromDraft(b))
}

// PruneOldestDrafts evicts the oldest entries by UpdatedAtMs until len(entries) <= maxEntries.
func PruneOldestDrafts(entries map[string]PersistedDraft, maxEntries int) {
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

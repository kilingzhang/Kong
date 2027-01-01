package agentproto

import "strings"

// ComposerDraft persists an unsent composer draft, temporary model/engine overrides,
// attachments, and in-progress interactive request answers on the owning server so
// desktop and mobile clients share the same draft state seamlessly.
type ComposerDraft struct {
	Key                      string              `json:"key"`
	SessionID                string              `json:"sessionId,omitempty"`
	ProjectID                string              `json:"projectId,omitempty"`
	Draft                    string              `json:"draft,omitempty"`
	EngineOverride           string              `json:"engineOverride,omitempty"`
	ModelOverride            string              `json:"modelOverride,omitempty"`
	EffortOverride           string              `json:"effortOverride,omitempty"`
	ServiceTierOverride      string              `json:"serviceTierOverride,omitempty"`
	SandboxOverride          string              `json:"sandboxOverride,omitempty"`
	ContextWindowOverride    string              `json:"contextWindowOverride,omitempty"`
	AlwaysThinkingOverride   *bool               `json:"alwaysThinkingOverride,omitempty"`
	UltracodeOverride        *bool               `json:"ultracodeOverride,omitempty"`
	ProviderInstanceOverride string              `json:"providerInstanceOverride,omitempty"`
	Attachments              []string            `json:"attachments,omitempty"`
	Media                    []MediaInput        `json:"media,omitempty"`
	SelectedSkills           []SkillInput        `json:"selectedSkills,omitempty"`
	Mentions                 []MentionInput      `json:"mentions,omitempty"`
	ReqActiveID              string              `json:"reqActiveId,omitempty"`
	ReqQuestionIdx           int                 `json:"reqQuestionIdx,omitempty"`
	ReqScopeSession          bool                `json:"reqScopeSession,omitempty"`
	ReqDraftAnswers          map[string][]string `json:"reqDraftAnswers,omitempty"`
	ReqOtherSelected         map[string]bool     `json:"reqOtherSelected,omitempty"`
	ReqOtherText             map[string]string   `json:"reqOtherText,omitempty"`
	ReqMultiSelect           map[string]bool     `json:"reqMultiSelect,omitempty"`
	UpdatedAtMs              int64               `json:"updatedAtMs,omitempty"`
}

// DraftEvent notifies connected clients when a composer draft is saved or cleared.
type DraftEvent struct {
	Action string         `json:"action"` // "put" | "delete"
	Key    string         `json:"key"`
	Draft  *ComposerDraft `json:"draft,omitempty"`
}

func (d ComposerDraft) IsEmpty() bool {
	return d.Draft == "" &&
		strings.TrimSpace(d.EngineOverride) == "" &&
		strings.TrimSpace(d.ModelOverride) == "" &&
		strings.TrimSpace(d.EffortOverride) == "" &&
		strings.TrimSpace(d.ServiceTierOverride) == "" &&
		strings.TrimSpace(d.SandboxOverride) == "" &&
		strings.TrimSpace(d.ContextWindowOverride) == "" &&
		d.AlwaysThinkingOverride == nil &&
		d.UltracodeOverride == nil &&
		strings.TrimSpace(d.ProviderInstanceOverride) == "" &&
		len(d.Attachments) == 0 &&
		len(d.Media) == 0 &&
		len(d.SelectedSkills) == 0 &&
		len(d.Mentions) == 0 &&
		strings.TrimSpace(d.ReqActiveID) == "" &&
		len(d.ReqDraftAnswers) == 0 &&
		len(d.ReqOtherSelected) == 0 &&
		len(d.ReqOtherText) == 0 &&
		len(d.ReqMultiSelect) == 0
}

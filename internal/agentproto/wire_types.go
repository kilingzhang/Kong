package agentproto

import (
	"errors"
	"kong/internal/kongproto"
	"slices"
	"strings"
)

// TurnOptions configures optional per-turn execution parameters.
type TurnOptions struct {
	Engine               string
	Model                string
	ReasoningEffort      string
	RuntimeMode          string
	ServiceTier          string
	ContextWindow        string
	AlwaysThinking       *bool
	Ultracode            bool
	ProfileOverride      *ExecutionProfile
	Handoff              *HandoffBundle
	AppendContext        []string
	UserTurnContext      []string
	AllowedTools         []string
	IsSchedulerTurn      bool
	Attachments          []string
	Media                []MediaInput
	Skills               []SkillInput
	Mentions             []MentionInput
	TitleSeed            string
	ScheduledTaskID      string
	FreshContext         bool
	SkipTranslation      bool
	FallbackTitleSeed    string             `json:"-"`
	RuntimeModeOverride  string             `json:"-"`
	AppendPrompt         string             `json:"-"`
	ExtensionInboxPrompt bool               `json:"-"`
	ResourceDiagnosticID string             `json:"-"`
	SubagentWake         *SubagentStateMeta `json:"-"`
}

func (o StartTurnOptions) ToTurnOptions() TurnOptions {
	var alwaysThinking *bool
	if o.AlwaysThinking != nil {
		v := *o.AlwaysThinking
		alwaysThinking = &v
	}
	opts := TurnOptions{
		Engine:          o.Engine,
		Model:           o.Model,
		ReasoningEffort: o.ReasoningEffort,
		RuntimeMode:     o.RuntimeMode,
		ServiceTier:     o.ServiceTier,
		ContextWindow:   o.ContextWindow,
		AlwaysThinking:  alwaysThinking,
		Ultracode:       o.Ultracode,
		Attachments:     o.Attachments,
		Media:           o.Media,
		Skills:          o.Skills,
		Mentions:        o.Mentions,
		ScheduledTaskID: o.ScheduledTaskID,
		FreshContext:    o.FreshContext,
		SkipTranslation: o.SkipTranslation,
	}
	if extra := strings.TrimSpace(o.ExtraContext); extra != "" {
		opts.UserTurnContext = append(opts.UserTurnContext, extra)
	}
	return opts
}

func (qt QueuedTurn) ToTurnOptions() TurnOptions {
	opts := TurnOptions{
		Engine:          qt.Engine,
		Model:           qt.Model,
		ReasoningEffort: qt.ReasoningEffort,
		RuntimeMode:     qt.RuntimeMode,
		ServiceTier:     qt.ServiceTier,
		Attachments:     slices.Clone(qt.Attachments),
		Media:           slices.Clone(qt.Media),
		Skills:          slices.Clone(qt.Skills),
		Mentions:        slices.Clone(qt.Mentions),
		ScheduledTaskID: qt.ScheduledTaskID,
		FreshContext:    qt.FreshContext,
		SkipTranslation: qt.SkipTranslation,
	}
	if extra := strings.TrimSpace(qt.ExtraContext); extra != "" {
		opts.UserTurnContext = append(opts.UserTurnContext, extra)
	}
	return opts
}

func (qt QueuedTurn) ToStartTurnOptions(sessionID string) StartTurnOptions {
	return StartTurnOptions{
		SessionID:       sessionID,
		Prompt:          qt.Prompt,
		Engine:          qt.Engine,
		Model:           qt.Model,
		ReasoningEffort: qt.ReasoningEffort,
		RuntimeMode:     qt.RuntimeMode,
		ServiceTier:     qt.ServiceTier,
		Attachments:     slices.Clone(qt.Attachments),
		Media:           slices.Clone(qt.Media),
		Skills:          slices.Clone(qt.Skills),
		Mentions:        slices.Clone(qt.Mentions),
		Priority:        qt.Priority,
		ScheduledTaskID: qt.ScheduledTaskID,
		FreshContext:    qt.FreshContext,
		ExtraContext:    qt.ExtraContext,
		SkipTranslation: qt.SkipTranslation,
	}
}

// OlderTurnsResult is one page of history older than the caller's oldest
// loaded turn. HasMore reports that at least one older turn still exists.
type OlderTurnsResult struct {
	Turns   []HydrateTurn `json:"turns"`
	HasMore bool          `json:"has_more,omitempty"`
}

// TurnItemsPageResult is one page of omitted intermediate items inside a single
// turn, preceding beforeItemID in chronological order.
type TurnItemsPageResult struct {
	TurnID        string     `json:"turn_id"`
	Items         []TurnItem `json:"items"`
	HasMore       bool       `json:"has_more,omitempty"`
	OmittedItems  int        `json:"omitted_items,omitempty"`
	OmittedBefore string     `json:"omitted_before,omitempty"`
}

// ItemDetailChunkResult carries one bounded byte slice of a full JSON-encoded
// TurnItem so arbitrarily large items can be pulled below MaxMessageBytes.
type ItemDetailChunkResult struct {
	TurnID     string `json:"turn_id"`
	ItemID     string `json:"item_id"`
	Chunk      []byte `json:"chunk,omitempty"`
	NextOffset int    `json:"next_offset,omitempty"`
	TotalBytes int    `json:"total_bytes"`
	HasMore    bool   `json:"has_more,omitempty"`
}

// TitleEvent reports the outcome of a title generation the user asked for, so
// the client can show progress and failures instead of silence.
type TitleEvent struct {
	SessionID string `json:"session_id,omitempty"`
	Kind      string `json:"kind"`
	// Status is updated, unchanged, or failed.
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

const (
	TitleEventSingle = "single"

	TitleStatusUpdated   = "updated"
	TitleStatusUnchanged = "unchanged"
	TitleStatusFailed    = "failed"
)

// CreateSessionOptions configures creation of a Schema v2 multi-engine session.
type CreateSessionOptions struct {
	DeviceRequirements *kongproto.DeviceRequirements
	ProjectID          string
	Title              string
	TitleAuto          bool
	Model              string
	ReasoningEffort    string
	ServiceTier        string
	ContextWindow      string
	AlwaysThinking     *bool
	Ultracode          bool
	RuntimeMode        string
	Engine             string
	UserSelection      *ExecutionProfile
	Lineage            *SessionLineage
	Role               string
	WorktreeLeaseID    string
	WorktreePath       string
	ScheduledTaskID    string
}

// ErrRequestNotFound indicates a referenced pending interactive request no longer exists.
var ErrRequestNotFound = errors.New("pending request not found")

// ErrItemNotFound indicates a requested turn item does not exist in persisted or live state.
var ErrItemNotFound = errors.New("turn item not found")

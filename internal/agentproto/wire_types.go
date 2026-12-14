package agentproto

import (
	"errors"
	"kong/internal/kongproto"
	"slices"
	"strings"
)

// TurnOptions configures optional per-turn execution parameters.
type TurnOptions struct {
	ClientMessageID      string
	Engine               string
	Model                string
	ReasoningEffort      string
	RuntimeMode          string
	ServiceTier          string
	ContextWindow        string
	AlwaysThinking       *bool
	Ultracode            bool
	ForceModel           bool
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
	ForceSelectionSwitch bool
	FallbackTitleSeed    string             `json:"-"`
	RuntimeModeOverride  string             `json:"-"`
	AppendPrompt         string             `json:"-"`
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
		ClientMessageID:      o.ClientMessageID,
		Engine:               o.Engine,
		Model:                o.Model,
		ReasoningEffort:      o.ReasoningEffort,
		RuntimeMode:          o.RuntimeMode,
		ServiceTier:          o.ServiceTier,
		ContextWindow:        o.ContextWindow,
		AlwaysThinking:       alwaysThinking,
		Ultracode:            o.Ultracode,
		ForceModel:           o.ForceModel,
		Attachments:          o.Attachments,
		Media:                o.Media,
		Skills:               o.Skills,
		Mentions:             o.Mentions,
		ScheduledTaskID:      o.ScheduledTaskID,
		FreshContext:         o.FreshContext,
		SkipTranslation:      o.SkipTranslation,
		ForceSelectionSwitch: o.ForceSelectionSwitch,
	}
	if extra := strings.TrimSpace(o.ExtraContext); extra != "" {
		opts.UserTurnContext = append(opts.UserTurnContext, extra)
	}
	return opts
}

// ToStartTurnOptions converts a turn request back to the wire options used by
// interactive enqueue/start RPCs.
func (o TurnOptions) ToStartTurnOptions(sessionID, prompt string) StartTurnOptions {
	extraContext := strings.TrimSpace(strings.Join(o.UserTurnContext, "\n\n"))
	return StartTurnOptions{
		SessionID:            sessionID,
		Prompt:               prompt,
		ClientMessageID:      o.ClientMessageID,
		Engine:               o.Engine,
		Model:                o.Model,
		ReasoningEffort:      o.ReasoningEffort,
		RuntimeMode:          o.RuntimeMode,
		ServiceTier:          o.ServiceTier,
		ContextWindow:        o.ContextWindow,
		AlwaysThinking:       o.AlwaysThinking,
		Ultracode:            o.Ultracode,
		ForceModel:           o.ForceModel,
		Attachments:          o.Attachments,
		Media:                o.Media,
		Skills:               o.Skills,
		Mentions:             o.Mentions,
		ExtraContext:         extraContext,
		ScheduledTaskID:      o.ScheduledTaskID,
		FreshContext:         o.FreshContext,
		SkipTranslation:      o.SkipTranslation,
		ForceSelectionSwitch: o.ForceSelectionSwitch,
	}
}

func (qt QueuedTurn) ToTurnOptions() TurnOptions {
	opts := TurnOptions{
		ClientMessageID: qt.ClientMessageID,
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
		ClientMessageID: qt.ClientMessageID,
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

// ItemDetailResult is a turn item in full, for one the session opened with
// in short.
type ItemDetailResult struct {
	TurnID string   `json:"turn_id"`
	ItemID string   `json:"item_id"`
	Item   TurnItem `json:"item"`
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
	DeviceRequirements  *kongproto.DeviceRequirements
	ProjectID           string
	Title               string
	TitleAuto           bool
	Model               string
	ReasoningEffort     string
	ServiceTier         string
	ContextWindow       string
	AlwaysThinking      *bool
	Ultracode           bool
	RuntimeMode         string
	Engine              string
	UserSelection       *ExecutionProfile
	Lineage             *SessionLineage
	Role                string
	WorktreeLeaseID     string
	WorktreePath        string
	AttachedWorkspace   *kongproto.WorkspaceAttachment
	Ephemeral           bool
	WorkspaceAttachMode string
	ScheduledTaskID     string
	BotID               string
}

// ErrRequestNotFound indicates a referenced pending interactive request no longer exists.
var ErrRequestNotFound = errors.New("pending request not found")

// ErrItemNotFound indicates a requested turn item does not exist in persisted or live state.
var ErrItemNotFound = errors.New("turn item not found")

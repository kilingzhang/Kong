package agentproto

import (
	"errors"
	"slices"
	"strings"
)

// TurnTranslation says whether a turn's message is translated before it goes to
// the agent.
type TurnTranslation uint8

const (
	// TranslationUnset sends the message as written. If it has to wait, it is
	// translated when its turn comes.
	TranslationUnset TurnTranslation = iota
	// TranslationSkip sends the message as written, now or later.
	TranslationSkip
	// TranslationOnStart translates the message while the agent starts.
	TranslationOnStart
)

// UserMessageTranslation is the setting for a person's own message, which is
// translated unless they asked for the original.
func UserMessageTranslation(skip bool) TurnTranslation {
	if skip {
		return TranslationSkip
	}
	return TranslationOnStart
}

func waitingTranslation(skip bool) TurnTranslation {
	if skip {
		return TranslationSkip
	}
	return TranslationUnset
}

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
	Translation          TurnTranslation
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
		Translation:          waitingTranslation(o.SkipTranslation),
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
		SkipTranslation:      o.Translation == TranslationSkip,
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
		Translation:     waitingTranslation(qt.SkipTranslation),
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

// OlderTurnsResult is one page of history older than what the caller holds:
// the turns before its oldest one, HasMore reporting that older ones still
// exist, or the steps of one turn before its oldest step.
type OlderTurnsResult struct {
	Turns   []HydrateTurn `json:"turns"`
	HasMore bool          `json:"has_more,omitempty"`
	// BeforeItemID repeats the step asked about when the page is that of one
	// turn's earlier steps.
	BeforeItemID string `json:"before_item_id,omitempty"`
}

// ItemDetailResult is a turn item in full, for one the session opened with
// in short. A request for several gets those that fit a reply in Items.
type ItemDetailResult struct {
	TurnID string     `json:"turn_id"`
	ItemID string     `json:"item_id"`
	Item   TurnItem   `json:"item"`
	Items  []TurnItem `json:"items,omitempty"`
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
	ProjectID string
	// ProjectHost is the device ID of the computer that holds the project,
	// when it is not this one.
	ProjectHost     string
	Title           string
	TitleAuto       bool
	Model           string
	ReasoningEffort string
	ServiceTier     string
	ContextWindow   string
	AlwaysThinking  *bool
	Ultracode       bool
	RuntimeMode     string
	Engine          string
	UserSelection   *ExecutionProfile
	Lineage         *SessionLineage
	Role            string
	WorktreeLeaseID string
	WorktreePath    string
	ScheduledTaskID string
	BotID           string
	BotHost         string
	Helper          *BotHelper // set on work a bot gave to a helper
	// Issue is the task the session works on from the start, and Talk the
	// Workflow or the run it changes.
	Issue *IssueBinding
	Talk  FlowTalk
}

// Selection returns the one execution profile a new session starts with.
//
// UserSelection wins field by field. The top-level choices fill whatever it
// leaves blank, so a caller that only names a device there still gets the agent
// and model it asked for. Choices made for another agent or model never leak in.
func (o CreateSessionOptions) Selection() ExecutionProfile {
	asked := NewUserSelectionProfile(o.Engine, o.Model, o.ReasoningEffort, o.ServiceTier)
	asked.ContextWindow = strings.TrimSpace(o.ContextWindow)
	asked.Ultracode = o.Ultracode
	if o.AlwaysThinking != nil {
		v := *o.AlwaysThinking
		asked.AlwaysThinking = &v
	}
	if o.UserSelection == nil {
		return NormalizeExecutionProfile(asked)
	}
	sel := o.UserSelection.Clone()
	if strings.TrimSpace(sel.Driver) == "" && strings.TrimSpace(sel.ProviderInstanceID) == "" {
		sel.Driver, sel.ProviderInstanceID = asked.Driver, asked.ProviderInstanceID
	}
	sel = NormalizeExecutionProfile(sel)
	if strings.TrimSpace(o.Engine) != "" && EngineForProfile(sel) != EngineForProfile(asked) {
		return sel
	}
	if sel.Model == "" {
		sel.Model = asked.Model
	} else if asked.Model != "" && asked.Model != sel.Model {
		return sel
	}
	if sel.Effort == "" {
		sel.Effort = asked.Effort
	}
	if sel.ServiceTier == "" {
		sel.ServiceTier = asked.ServiceTier
	}
	if sel.ContextWindow == "" {
		sel.ContextWindow = asked.ContextWindow
	}
	if sel.AlwaysThinking == nil {
		sel.AlwaysThinking = asked.AlwaysThinking
	}
	sel.Ultracode = sel.Ultracode || asked.Ultracode
	return sel
}

// ErrRequestNotFound indicates a referenced pending interactive request no longer exists.
var ErrRequestNotFound = errors.New("pending request not found")

// ErrItemNotFound indicates a requested turn item does not exist in persisted or live state.
var ErrItemNotFound = errors.New("turn item not found")

package agentproto

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Bot limits.
const (
	MaxBotNameRunes = 40
	MaxBotRoleRunes = 120
	// MaxBotInstructionsBytes caps BOT.md so the per-turn bot block stays small.
	MaxBotInstructionsBytes = 32 * 1024
	// BotIDPrefix starts every bot ID.
	BotIDPrefix = "bot_"
)

// Who a bot answers pending requests for.
const (
	BotDecidesNone    = "none"
	BotDecidesOwnWork = "own_work"
	BotDecidesAll     = "all"
)

// Bot templates.
const (
	BotTemplateBlank        = ""
	BotTemplateChiefOfStaff = "chief_of_staff"
)

// Computed bot states, in display priority order.
const (
	BotStateNeedsYou = "needs_you"
	BotStateWorking  = "working"
	BotStateQuiet    = "quiet"
)

// Report statuses (bot_report).
const (
	BotReportNothing  = "nothing"
	BotReportUpdate   = "update"
	BotReportNeedsYou = "needs_you"
)

// Report limits.
const (
	MaxBotReportHeadlineRunes = 80
	MaxBotReportDetailsBytes  = 4 * 1024
	MaxBotReportSessionIDs    = 20
)

// BotReport is the bot_report tool input: what an automated turn found.
type BotReport struct {
	Status     string   `json:"status"`
	Headline   string   `json:"headline"`
	Details    string   `json:"details,omitempty"`
	SessionIDs []string `json:"session_ids,omitempty"`
}

// NormalizeBotReport validates a report and trims it to its limits.
func NormalizeBotReport(r BotReport) (BotReport, error) {
	switch strings.TrimSpace(r.Status) {
	case BotReportNothing, BotReportUpdate, BotReportNeedsYou:
		r.Status = strings.TrimSpace(r.Status)
	default:
		return r, fmt.Errorf("status must be %q, %q, or %q", BotReportNothing, BotReportUpdate, BotReportNeedsYou)
	}
	r.Headline = strings.Join(strings.Fields(r.Headline), " ")
	if r.Headline == "" {
		return r, errors.New("headline is required")
	}
	r.Headline = TruncateRunes(r.Headline, MaxBotReportHeadlineRunes)
	r.Details = strings.TrimSpace(r.Details)
	if len(r.Details) > MaxBotReportDetailsBytes {
		r.Details = TruncateUTF8Bytes(r.Details, MaxBotReportDetailsBytes)
	}
	ids := make([]string, 0, len(r.SessionIDs))
	for _, id := range r.SessionIDs {
		if id = strings.TrimSpace(id); id != "" && len(ids) < MaxBotReportSessionIDs && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	r.SessionIDs = ids
	return r, nil
}

// TruncateRunes cuts s to at most n runes, ending with an ellipsis when cut.
func TruncateRunes(s string, n int) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// TruncateUTF8Bytes cuts s to at most n bytes on a rune boundary.
func TruncateUTF8Bytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// Timeline events bots add (SchedulerEventMeta.Module == SchedulerModuleBot).
const (
	SchedulerModuleBot    = "bot"
	BotEventReport        = "bot_report"
	BotEventMemory        = "bot_memory"
	BotEventDecision      = "bot_decision"
	BotEventAnsweredFirst = "answered_first"
	BotEventNewChat       = "new_chat"
	BotEventChatRecreated = "chat_recreated"
)

// BotEventDetail carries the bot-specific fields of a bot timeline event.
type BotEventDetail struct {
	BotID string `json:"bot_id"`
	// Reports.
	Status       string   `json:"status,omitempty"` // BotReportNothing | BotReportUpdate | BotReportNeedsYou
	Headline     string   `json:"headline,omitempty"`
	Details      string   `json:"details,omitempty"`
	SessionIDs   []string `json:"session_ids,omitempty"`
	RoutineID    string   `json:"routine_id,omitempty"`
	RoutineTitle string   `json:"routine_title,omitempty"`
	// Decisions.
	RequestID          string `json:"request_id,omitempty"`
	Action             string `json:"action,omitempty"` // allow | deny | answer | escalate
	Summary            string `json:"summary,omitempty"`
	Reason             string `json:"reason,omitempty"`
	SessionID          string `json:"session_id,omitempty"`
	SessionTitle       string `json:"session_title,omitempty"`
	ReasoningSessionID string `json:"reasoning_session_id,omitempty"`
	// Memory.
	Revision int64 `json:"revision,omitempty"`
}

// Bot errors. kongd maps them to HTTP-style API codes.
var (
	ErrBotNotFound         = errors.New("bot not found")
	ErrBotNameTaken        = errors.New("a bot with this name already exists")
	ErrBotRevisionConflict = errors.New("the file changed since it was loaded")
)

// BotInvalidError reports one invalid bot field.
type BotInvalidError struct {
	Field  string
	Reason string
}

func (e *BotInvalidError) Error() string {
	return fmt.Sprintf("invalid bot %s: %s", e.Field, e.Reason)
}

// Bot is a named, long-lived agent with one permanent chat on its home host.
type Bot struct {
	ID            string           `json:"id"`
	Name          string           `json:"name"`
	Role          string           `json:"role,omitempty"`
	AvatarSeed    uint64           `json:"avatar_seed"`
	Profile       ExecutionProfile `json:"profile"`
	ProjectID     string           `json:"project_id"`
	OwnProject    bool             `json:"own_project,omitempty"`
	ChatSessionID string           `json:"chat_session_id"`
	RuntimeMode   string           `json:"runtime_mode"`
	DecidesFor    string           `json:"decides_for"`
	QuietHours    BotQuietHours    `json:"quiet_hours"`
	Enabled       bool             `json:"enabled"`
	Template      string           `json:"template,omitempty"`
	CreatedAt     int64            `json:"created_at"`
	UpdatedAt     int64            `json:"updated_at"`
}

// Clone returns a deep copy of the bot.
func (b Bot) Clone() Bot {
	b.Profile = b.Profile.Clone()
	return b
}

// BotQuietHours delays phone alerts during a daily window in the home host's local time.
type BotQuietHours struct {
	Enabled bool   `json:"enabled"`
	Start   string `json:"start"` // "22:00"
	End     string `json:"end"`   // "08:00"; Start > End spans midnight
}

// DefaultBotQuietHours is the window a new bot starts with.
func DefaultBotQuietHours() BotQuietHours {
	return BotQuietHours{Enabled: true, Start: "22:00", End: "08:00"}
}

// BotView is the client read model: the bot plus values the home host computes.
type BotView struct {
	Bot
	State           string `json:"state"`
	UnreadCount     int    `json:"unread_count,omitempty"`
	AttentionCount  int    `json:"attention_count,omitempty"`
	LatestHeadline  string `json:"latest_headline,omitempty"`
	LatestReportAt  int64  `json:"latest_report_at,omitempty"`
	NextRoutineAt   string `json:"next_routine_at,omitempty"`
	RoutineCount    int    `json:"routine_count,omitempty"`
	WorkCount       int    `json:"work_count,omitempty"`
	UsageTokens7d   int64  `json:"usage_tokens_7d,omitempty"`
	AlertsAvailable bool   `json:"alerts_available,omitempty"`
	FilesRecreated  bool   `json:"files_recreated,omitempty"`
}

// BotListResult is the agent.bots.list result and the agent_bots_changed payload.
type BotListResult struct {
	Bots     []BotView `json:"bots"`
	TimeZone string    `json:"time_zone"`
}

// BotUpsertInput creates a bot when ID is empty and updates it otherwise.
type BotUpsertInput struct {
	ID          string           `json:"id,omitempty"`
	Name        string           `json:"name"`
	Role        string           `json:"role,omitempty"`
	AvatarSeed  uint64           `json:"avatar_seed,omitempty"`
	Profile     ExecutionProfile `json:"profile"`
	ProjectID   string           `json:"project_id,omitempty"`
	RuntimeMode string           `json:"runtime_mode"`
	DecidesFor  string           `json:"decides_for"`
	QuietHours  BotQuietHours    `json:"quiet_hours"`
	Enabled     bool             `json:"enabled"`
	Template    string           `json:"template,omitempty"`
	// Confirmed must be true to raise the runtime mode of an existing bot.
	Confirmed bool `json:"confirmed,omitempty"`
}

// BotIDInput names one bot.
type BotIDInput struct {
	ID string `json:"id"`
}

// BotInstructionsResult is the agent.bots.instructions.get result.
type BotInstructionsResult struct {
	Text     string `json:"text"`
	Revision int64  `json:"revision"`
}

// BotFileSaveInput saves BOT.md or MEMORY.md when BaseRevision is still current.
type BotFileSaveInput struct {
	ID           string `json:"id"`
	Text         string `json:"text"`
	BaseRevision int64  `json:"base_revision"`
}

// BotRevisionResult reports the revision a write produced.
type BotRevisionResult struct {
	Revision int64 `json:"revision"`
}

// NormalizeBotName trims a bot name and folds inner whitespace runs to one space.
func NormalizeBotName(raw string) string {
	return strings.Join(strings.Fields(raw), " ")
}

// NormalizeBotDecidesFor maps a raw coverage value to a known one; unknown values become BotDecidesNone.
func NormalizeBotDecidesFor(raw string) string {
	switch strings.TrimSpace(raw) {
	case BotDecidesOwnWork:
		return BotDecidesOwnWork
	case BotDecidesAll:
		return BotDecidesAll
	default:
		return BotDecidesNone
	}
}

// ValidateBotName returns the normalized name or a BotInvalidError.
func ValidateBotName(raw string) (string, error) {
	name := NormalizeBotName(raw)
	if name == "" {
		return "", &BotInvalidError{Field: "name", Reason: "required"}
	}
	if utf8.RuneCountInString(name) > MaxBotNameRunes {
		return "", &BotInvalidError{Field: "name", Reason: fmt.Sprintf("at most %d characters", MaxBotNameRunes)}
	}
	return name, nil
}

// ValidateBotRole returns the normalized one-line role or a BotInvalidError.
func ValidateBotRole(raw string) (string, error) {
	role := strings.Join(strings.Fields(raw), " ")
	if utf8.RuneCountInString(role) > MaxBotRoleRunes {
		return "", &BotInvalidError{Field: "role", Reason: fmt.Sprintf("at most %d characters", MaxBotRoleRunes)}
	}
	return role, nil
}

// ValidateBotQuietHours checks both window ends are "HH:MM" when the window is enabled.
func ValidateBotQuietHours(q BotQuietHours) (BotQuietHours, error) {
	q.Start = strings.TrimSpace(q.Start)
	q.End = strings.TrimSpace(q.End)
	if q.Start == "" && q.End == "" && !q.Enabled {
		return DefaultBotQuietHours().withEnabled(false), nil
	}
	sh, sm, ok := ParseTimeOfDay(q.Start)
	if !ok {
		return q, &BotInvalidError{Field: "quiet_hours.start", Reason: "use HH:MM"}
	}
	eh, em, ok := ParseTimeOfDay(q.End)
	if !ok {
		return q, &BotInvalidError{Field: "quiet_hours.end", Reason: "use HH:MM"}
	}
	q.Start, q.End = FormatTimeOfDay(sh, sm), FormatTimeOfDay(eh, em)
	if q.Start == q.End {
		return q, &BotInvalidError{Field: "quiet_hours", Reason: "start and end must differ"}
	}
	return q, nil
}

func (q BotQuietHours) withEnabled(on bool) BotQuietHours {
	q.Enabled = on
	return q
}

// Contains reports whether minuteOfDay (0..1439) falls inside the enabled window.
func (q BotQuietHours) Contains(minuteOfDay int) bool {
	if !q.Enabled {
		return false
	}
	sh, sm, ok1 := ParseTimeOfDay(q.Start)
	eh, em, ok2 := ParseTimeOfDay(q.End)
	start, end := sh*60+sm, eh*60+em
	if !ok1 || !ok2 || start == end {
		return false
	}
	if start < end {
		return minuteOfDay >= start && minuteOfDay < end
	}
	return minuteOfDay >= start || minuteOfDay < end
}

// RuntimeModeRank orders runtime modes from least to most permissive.
// "auto" ranks with full access: it may run commands without asking.
func RuntimeModeRank(mode string) int {
	switch NormalizeRuntimeMode(mode) {
	case RuntimeModeReadOnly:
		return 0
	case RuntimeModeWorkspaceWrite:
		return 1
	default:
		return 2
	}
}

// ClampRuntimeMode returns mode, lowered to ceiling when it is more permissive.
func ClampRuntimeMode(mode, ceiling string) string {
	mode = NormalizeRuntimeMode(mode)
	ceiling = NormalizeRuntimeMode(ceiling)
	if RuntimeModeRank(mode) > RuntimeModeRank(ceiling) {
		return ceiling
	}
	return mode
}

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
	MaxBotNameRunes    = 40
	MaxBotLabelRunes   = 60
	MaxBotSectionRunes = 40
	// MaxBotAvatarImageBytes caps an uploaded picture, after the client has scaled it down.
	MaxBotAvatarImageBytes = 512 * 1024
	// BotIDPrefix starts every bot ID.
	BotIDPrefix = "bot_"
)

// Computed bot states, in display priority order.
const (
	BotStateNeedsYou = "needs_you"
	BotStateWorking  = "working"
	BotStateQuiet    = "quiet"
)

// How an automated turn ends (bot_report).
const (
	BotReportQuiet    = "quiet"
	BotReportMessage  = "message"
	BotReportNeedsYou = "needs_you"
)

// MaxBotReportTextBytes caps the message a bot_report call carries.
const MaxBotReportTextBytes = 16 * 1024

// BotReport is the bot_report tool input: how an automated turn ends. Quiet
// hides the turn; the others show Text, or the turn's last message when Text
// is empty, as a normal message of the bot.
type BotReport struct {
	Status string `json:"status"`
	Text   string `json:"text,omitempty"`
}

// NormalizeBotReport validates a report and trims it to its limits.
func NormalizeBotReport(r BotReport) (BotReport, error) {
	r.Status = strings.TrimSpace(r.Status)
	switch r.Status {
	case BotReportQuiet, BotReportMessage, BotReportNeedsYou:
	default:
		return r, fmt.Errorf("status must be %q, %q, or %q", BotReportQuiet, BotReportMessage, BotReportNeedsYou)
	}
	r.Text = strings.TrimSpace(TruncateUTF8Bytes(strings.TrimSpace(r.Text), MaxBotReportTextBytes))
	if r.Status == BotReportQuiet {
		r.Text = ""
	}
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
	BotEventOffer         = "bot_offer"
	BotEventNewChat       = "new_chat"
	BotEventChatRecreated = "chat_recreated"
	BotEventReview        = "bot_review"
	BotEventConnect       = "bot_connect"
	BotEventDraft         = "bot_draft"
	BotEventSecret        = "bot_secret"
	BotEventDevice        = "bot_device"
	BotEventHandover      = "bot_handover"
)

// BotEventDetail carries the bot-specific fields of a bot timeline event.
type BotEventDetail struct {
	BotID string `json:"bot_id"`
	// Reports: how the automated turn named by the event ended.
	Status string `json:"status,omitempty"` // BotReportQuiet | BotReportMessage | BotReportNeedsYou
	Text   string `json:"text,omitempty"`   // the message to show instead of the turn's last one
	// The routine whose run the report ends, if any.
	RoutineID   string `json:"routine_id,omitempty"`
	RoutineName string `json:"routine_name,omitempty"`
	// Offers.
	Offer *BotOffer `json:"offer,omitempty"`
	// Auto Review.
	Review *BotReviewRecord `json:"review,omitempty"`
	// Apps.
	Connect *BotConnectCard `json:"connect,omitempty"`
	Draft   *BotDraft       `json:"draft,omitempty"`
	Secret  *BotSecretAsk   `json:"secret,omitempty"`
	Device  *BotDeviceAsk   `json:"device,omitempty"`
	// The browser.
	Handover *BotHandover `json:"handover,omitempty"`
}

// Bot errors. kongd maps them to HTTP-style API codes.
var (
	ErrBotNotFound      = errors.New("bot not found")
	ErrBotNameTaken     = errors.New("a bot with this name already exists")
	ErrBotPrimaryExists = errors.New("this computer already has a primary bot")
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
// Its engine, model, and effort are its chat session's.
type Bot struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Label   string    `json:"label,omitempty"` // one line under the name
	Avatar  BotAvatar `json:"avatar"`
	Primary bool      `json:"primary,omitempty"` // the bot the user talks to first; it checks in on its own
	// PrimaryAtMs is when it became the primary bot. With one on two
	// computers, the later one is the user's and the other steps back.
	PrimaryAtMs int64 `json:"primary_at_ms,omitempty"`
	// Language is the UI language when the bot was created or last saved, such as "en" or "zh-Hans".
	Language      string `json:"language,omitempty"`
	ChatSessionID string `json:"chat_session_id"`
	// Roster.
	Pinned  bool   `json:"pinned,omitempty"`
	Hidden  bool   `json:"hidden,omitempty"`  // out of the sidebar; the bot keeps working
	Section string `json:"section,omitempty"` // the section's name; empty is the main list
	Order   int    `json:"order,omitempty"`   // sorts within a section, then by age
	// NotificationsOff keeps the bot's messages and questions from raising a
	// notification on any device. They still show as unread.
	NotificationsOff bool `json:"notifications_off,omitempty"`
	// DraftsOff lets the bot send mail and messages the user asks for without
	// showing a draft first.
	DraftsOff bool `json:"drafts_off,omitempty"`
	// CheckIn is the primary bot's pace for looking for work on its own.
	CheckIn   BotCheckIn `json:"check_in,omitzero"`
	CreatedAt int64      `json:"created_at"`
	UpdatedAt int64      `json:"updated_at"`
}

// BotAvatar is a bot's picture: a built-in shape in a palette color, or an uploaded image.
type BotAvatar struct {
	Shape string `json:"shape,omitempty"`
	Color string `json:"color,omitempty"`
	// Image is the content hash of the uploaded picture; agent.bots.avatar.get returns its bytes.
	Image string `json:"image,omitempty"`
}

// BotAvatarShapes names the built-in avatar shapes, in picker order.
var BotAvatarShapes = []string{"robot", "cat", "ghost", "sprout", "rocket", "bear", "fox", "owl", "alien", "mushroom", "octopus", "star"}

// BotAvatarColors names the avatar colors, in picker order.
var BotAvatarColors = []string{"blue", "violet", "pink", "red", "orange", "amber", "green", "teal", "cyan", "slate"}

// BotAvatarFor picks a shape and a color from a number, for a bot that has none yet.
func BotAvatarFor(seed uint64) BotAvatar {
	return BotAvatar{
		Shape: BotAvatarShapes[seed%uint64(len(BotAvatarShapes))],
		Color: BotAvatarColors[(seed/uint64(len(BotAvatarShapes)))%uint64(len(BotAvatarColors))],
	}
}

// NormalizeBotAvatar drops names the app does not know.
func NormalizeBotAvatar(a BotAvatar) BotAvatar {
	if !slices.Contains(BotAvatarShapes, a.Shape) {
		a.Shape = ""
	}
	if !slices.Contains(BotAvatarColors, a.Color) {
		a.Color = ""
	}
	return a
}

// BotView is the client read model: the bot plus values the home host computes.
type BotView struct {
	Bot
	// Profile is the engine, model, and effort the bot's chat runs on.
	Profile        ExecutionProfile `json:"profile"`
	State          string           `json:"state"`
	UnreadCount    int              `json:"unread_count,omitempty"`
	AttentionCount int              `json:"attention_count,omitempty"`
	LatestText     string           `json:"latest_text,omitempty"` // first line of the bot's latest message
	LatestAtMs     int64            `json:"latest_at_ms,omitempty"`
	Routines       []BotRoutineView `json:"routines,omitempty"`
	Offers         []BotOffer       `json:"offers,omitempty"` // newest last, answered ones included
	CheckedInAtMs  int64            `json:"checked_in_at_ms,omitempty"`
}

// NeedsUser reports whether the bot waits for the user: something it asked is
// unread, a request is open, or a card in its chat has a step for them.
func (v BotView) NeedsUser() bool { return v.AttentionCount > 0 || v.State == BotStateNeedsYou }

// BotListResult is the agent.bots.list result and the agent_bots_changed payload.
type BotListResult struct {
	Bots []BotView `json:"bots"`
	// TimeZone is the zone routines run in; TimeZoneSetting is the user's
	// choice, empty to follow this computer.
	TimeZone        string `json:"time_zone"`
	TimeZoneSetting string `json:"time_zone_setting,omitempty"`
	// Review is Auto Review as this computer has it.
	Review BotReviewSettings `json:"review"`
	// Apps are the apps its bots can use, oldest first.
	Apps []BotApp `json:"apps,omitempty"`
	// Secrets are the names of the secrets its bots can use in commands.
	Secrets []BotSecret `json:"secrets,omitempty"`
}

// BotUpsertInput creates a bot when ID is empty and updates it otherwise.
// Every other field keeps its value when absent, except Name on create.
type BotUpsertInput struct {
	ID       string     `json:"id,omitempty"`
	Name     *string    `json:"name,omitempty"`
	Label    *string    `json:"label,omitempty"`
	Avatar   *BotAvatar `json:"avatar,omitempty"`
	Language *string    `json:"language,omitempty"`
	// Primary is read on create only; agent.bots.set_primary changes it later.
	Primary bool    `json:"primary,omitempty"`
	Pinned  *bool   `json:"pinned,omitempty"`
	Hidden  *bool   `json:"hidden,omitempty"`
	Section *string `json:"section,omitempty"`
	Order   *int    `json:"order,omitempty"`
	// NotificationsOff true stops the bot's notifications on every device.
	NotificationsOff *bool `json:"notifications_off,omitempty"`
	// DraftsOff true stops drafts for mail and messages the user asks for. Only the user may change it.
	DraftsOff *bool       `json:"drafts_off,omitempty"`
	CheckIn   *BotCheckIn `json:"check_in,omitempty"`
	// Profile is the engine, model, and effort of the bot's chat. A new bot
	// without one starts on the primary bot's, or on the first installed engine.
	Profile *ExecutionProfile `json:"profile,omitempty"`
}

// BotPlace is where a bot sits in the sidebar.
type BotPlace struct {
	ID      string `json:"id"`
	Section string `json:"section,omitempty"`
	Pinned  bool   `json:"pinned,omitempty"`
	Order   int    `json:"order"`
}

// BotArrangeInput moves several bots at once, after a drag.
type BotArrangeInput struct {
	Bots []BotPlace `json:"bots"`
}

// BotDuplicateInput copies a bot under a new name.
type BotDuplicateInput struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// BotIDInput names one bot.
type BotIDInput struct {
	ID string `json:"id"`
}

// BotAvatarImage is a picture: agent.bots.avatar.set input, and the result of
// agent.bots.avatar.get and, for the user's own, agent.bots.user_picture.get.
// Empty Data on set removes the picture; in a result there is none.
type BotAvatarImage struct {
	ID   string `json:"id,omitempty"`
	Hash string `json:"hash,omitempty"`
	Data []byte `json:"data,omitempty"` // PNG or JPEG
}

// BotSettingsInput changes what all bots of this computer share.
type BotSettingsInput struct {
	// TimeZone is an IANA name such as "Europe/Paris", or empty to follow this computer.
	TimeZone *string `json:"time_zone,omitempty"`
}

// What bot usage is counted under.
const (
	BotUsageChat    = "chat"
	BotUsageRoutine = "routine"
	BotUsageCheckIn = "check_in"
	BotUsageWork    = "work" // sessions the bot started
)

// BotUsageInput asks for the last Days days of usage (1 to 30; 0 means 7).
type BotUsageInput struct {
	Days int `json:"days,omitempty"`
}

// BotUsageRow is one bot's tokens from one source on one day.
type BotUsageRow struct {
	Day    string `json:"day"` // "YYYY-MM-DD" in the bots' time zone
	BotID  string `json:"bot_id"`
	Source string `json:"source"`
	Tokens int64  `json:"tokens"`
}

// BotUsageResult is the agent.bots.usage result. Days lists every day asked
// for, oldest first, with or without usage.
type BotUsageResult struct {
	Days []string      `json:"days"`
	Rows []BotUsageRow `json:"rows"`
}

// NormalizeBotName trims a bot name and folds inner whitespace runs to one space.
func NormalizeBotName(raw string) string {
	return strings.Join(strings.Fields(raw), " ")
}

// NormalizeBotLanguage keeps a short language tag such as "en" or "zh-Hans" and drops anything else.
func NormalizeBotLanguage(raw string) string {
	tag := strings.TrimSpace(raw)
	if tag == "" || len(tag) > 16 {
		return ""
	}
	for _, r := range tag {
		if !(r == '-' || r == '_' || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || ('0' <= r && r <= '9')) {
			return ""
		}
	}
	return tag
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

// ValidateBotLabel returns the normalized one-line label or a BotInvalidError.
func ValidateBotLabel(raw string) (string, error) {
	return validateBotLine("label", raw, MaxBotLabelRunes)
}

// ValidateBotSection returns the normalized section name or a BotInvalidError.
func ValidateBotSection(raw string) (string, error) {
	return validateBotLine("section", raw, MaxBotSectionRunes)
}

func validateBotLine(field, raw string, limit int) (string, error) {
	line := strings.Join(strings.Fields(raw), " ")
	if utf8.RuneCountInString(line) > limit {
		return "", &BotInvalidError{Field: field, Reason: fmt.Sprintf("at most %d characters", limit)}
	}
	return line, nil
}

// Memory kinds. About-you facts are shared by all the user's bots; the others
// belong to the bot that saved them.
const (
	BotMemoryRule       = "rule"
	BotMemoryPreference = "preference"
	BotMemoryFact       = "fact"
	BotMemoryAboutYou   = "about_you"
	BotMemoryLog        = "log"
)

// Memory limits.
const (
	// MaxBotMemoryTextBytes caps one entry.
	MaxBotMemoryTextBytes = 1024
	// MaxBotMemoryEntries caps a bot's rules, preferences, and facts together,
	// and the shared about-you facts.
	MaxBotMemoryEntries = 300
	// MaxBotMemoryLogEntries is how many work log entries a bot keeps; older ones drop.
	MaxBotMemoryLogEntries = 500
	// MaxBotMemorySearchHits caps one search.
	MaxBotMemorySearchHits = 20
	// BotMemoryIDPrefix starts every memory entry ID.
	BotMemoryIDPrefix = "mem_"
)

// BotMemoryEntry is one thing a bot remembers.
type BotMemoryEntry struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	// SavedBy names the bot that saved a shared about-you fact, when another bot did.
	SavedBy   string `json:"saved_by,omitempty"`
	CreatedMs int64  `json:"created_ms"`
	UpdatedMs int64  `json:"updated_ms"`
}

// BotMemoryArgs is a bot_memory call.
type BotMemoryArgs struct {
	// Action is save, update, forget, list, or search.
	Action string `json:"action"`
	// Kind is rule, preference, fact, about_you, or log. Save defaults to fact; list may filter by it.
	Kind  string `json:"kind,omitempty"`
	Text  string `json:"text,omitempty"`
	ID    string `json:"id,omitempty"`
	Query string `json:"query,omitempty"`
}

// NormalizeBotMemoryKind maps a raw kind to a known one.
func NormalizeBotMemoryKind(raw string) (string, bool) {
	switch k := strings.ToLower(strings.TrimSpace(raw)); k {
	case BotMemoryRule, BotMemoryPreference, BotMemoryFact, BotMemoryAboutYou, BotMemoryLog:
		return k, true
	case "rules":
		return BotMemoryRule, true
	case "preferences":
		return BotMemoryPreference, true
	case "facts":
		return BotMemoryFact, true
	case "logs", "work_log", "work log":
		return BotMemoryLog, true
	case "about-you", "aboutyou", "about you", "about_user", "user":
		return BotMemoryAboutYou, true
	default:
		return "", false
	}
}

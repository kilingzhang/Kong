package agentproto

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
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

// How an automated turn ends, read from its say calls.
const (
	BotReportQuiet    = "quiet"
	BotReportMessage  = "message"
	BotReportNeedsYou = "needs_you"
)

// MaxBotReportTextBytes caps the message a say call carries.
const MaxBotReportTextBytes = 16 * 1024

// BotReport is how an automated turn of a bot ended, read from its say calls. Quiet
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
	SchedulerModuleBot = "bot"
	BotEventReport     = "bot_report"
	// BotEventSideReply is a quick answer beside the running turn. It shows at once.
	BotEventSideReply = "bot_side_reply"
	// BotEventHeld keeps a message of the user that the running turn was not
	// given. It shows as that message.
	BotEventHeld          = "bot_held"
	BotEventVoice         = "bot_voice" // a message of the turn, read aloud
	BotEventOffer         = "bot_offer"
	BotEventNewChat       = "new_chat"
	BotEventChatRecreated = "chat_recreated"
	BotEventCard          = "bot_review"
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
	Quote  string `json:"quote,omitempty"`  // the user's message it answers, when others came after that
	// SayingID names the bot's decision to say this of its own accord, so the
	// user can ask why now, and call it useful or not needed.
	SayingID string `json:"saying_id,omitempty"`
	// Why is the reason it gave for saying this now.
	Why string `json:"why,omitempty"`
	// For is what the user cares about that the bot's own work was for, when
	// this is what came of it.
	For string `json:"for,omitempty"`
	// The routine whose run the report ends, if any.
	RoutineID   string `json:"routine_id,omitempty"`
	RoutineName string `json:"routine_name,omitempty"`
	// What it said aloud.
	Voice *BotSpoken `json:"voice,omitempty"`
	// Offers.
	Offer *BotOffer `json:"offer,omitempty"`
	// How a card ended.
	Card *BotCardRecord `json:"review,omitempty"`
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
	// Companion gives the bot a life of its own: a mood, tiredness, a diary.
	// Unset, the primary bot has one and others have not.
	Companion *bool `json:"companion,omitempty"`
	// Voice is when it answers with its voice, one of BotVoiceSettings. Empty
	// is in answer to a voice message.
	Voice string `json:"voice,omitempty"`
	// CheckIn is when the bot looks after its user on its own.
	CheckIn BotCheckIn `json:"check_in,omitzero"`
	// TalkEffort is how hard the bot thinks while it talks. Empty is low: what
	// takes thought goes to a helper, which uses the effort of the bot's agent.
	TalkEffort string `json:"talk_effort,omitempty"`
	// OwnEffort is how hard its helpers think at work no message of the user
	// asked for: routines, and what it begins of its own accord. Empty is
	// medium; BotOwnEffortAgent is the effort of the bot's agent.
	OwnEffort string `json:"own_effort,omitempty"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// BotTalkEffortDefault is the effort a bot talks with when none is set.
const BotTalkEffortDefault = "low"

// BotTalkEfforts are the efforts a bot can talk with.
var BotTalkEfforts = []string{"low", "medium", "high"}

// TalkingEffort is the effort the bot talks with.
func (b Bot) TalkingEffort() string {
	if e := strings.ToLower(strings.TrimSpace(b.TalkEffort)); e != "" {
		return e
	}
	return BotTalkEffortDefault
}

// BotOwnEffortDefault is the effort of work nobody asked for when none is
// set, and BotOwnEffortAgent the setting that leaves it at the effort of the
// bot's agent.
const (
	BotOwnEffortDefault = "medium"
	BotOwnEffortAgent   = "agent"
)

// BotOwnEfforts are the settings of the effort of work nobody asked for.
var BotOwnEfforts = []string{"low", "medium", "high", BotOwnEffortAgent}

// botEffortRank orders the efforts every agent knows. One it does not hold,
// such as the highest of a single agent, counts as above them all.
var botEffortRank = map[string]int{"none": 1, "minimal": 2, "low": 3, "medium": 4, "high": 5}

// OwnWorkEffort is the effort of a helper that works at what no message of
// the user asked for, given the effort of the bot's agent. It is never above
// that: the setting saves work, it does not add any. Empty leaves the effort
// to the agent.
func (b Bot) OwnWorkEffort(agentEffort string) string {
	agentEffort = strings.ToLower(strings.TrimSpace(agentEffort))
	own := strings.ToLower(strings.TrimSpace(b.OwnEffort))
	if own == "" {
		own = BotOwnEffortDefault
	}
	if own == BotOwnEffortAgent {
		return agentEffort
	}
	if rank, known := botEffortRank[agentEffort]; known && rank < botEffortRank[own] {
		return agentEffort
	}
	return own
}

// FitEffort is want as one of the efforts a model has, listed from least to
// most: itself when the model has it, else the next the model has above it,
// else the next below, and never one that comes after limit in the list.
// A model that lists none takes want as it is. Some models have no medium.
func FitEffort(supported []string, want, limit string) string {
	if want == "" || len(supported) == 0 || slices.Contains(supported, want) {
		return want
	}
	last := slices.Index(supported, limit)
	if last < 0 {
		last = len(supported) - 1
	}
	wanted, known := botEffortRank[want]
	if !known {
		return limit
	}
	above, below := "", ""
	for _, e := range supported[:last+1] {
		rank, known := botEffortRank[e]
		switch {
		case !known:
		case rank > wanted && (above == "" || rank < botEffortRank[above]):
			above = e
		case rank < wanted && (below == "" || rank > botEffortRank[below]):
			below = e
		}
	}
	for _, e := range []string{above, below, limit} {
		if e != "" {
			return e
		}
	}
	return want
}

// HasLife reports whether the bot has a life of its own.
func (b Bot) HasLife() bool {
	if b.Companion != nil {
		return *b.Companion
	}
	return b.Primary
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
	Profile ExecutionProfile `json:"profile"`
	// RuntimeMode is the mode of the Bot's chat.
	RuntimeMode    string           `json:"runtime_mode,omitempty"`
	State          string           `json:"state"`
	UnreadCount    int              `json:"unread_count,omitempty"`
	AttentionCount int              `json:"attention_count,omitempty"`
	LatestText     string           `json:"latest_text,omitempty"` // first line of the bot's latest message
	LatestAtMs     int64            `json:"latest_at_ms,omitempty"`
	Routines       []BotRoutineView `json:"routines,omitempty"`
	Offers         []BotOffer       `json:"offers,omitempty"` // newest last, answered ones included
	CheckedInAtMs  int64            `json:"checked_in_at_ms,omitempty"`
	// Mood is how a companion feels, one of the words of bot_life, and Awake
	// how awake it is. Both are empty for any other bot.
	Mood  string `json:"mood,omitempty"`
	Awake string `json:"awake,omitempty"`
	// Pats are when the user patted it, oldest first.
	Pats []int64 `json:"pats,omitempty"`
	// Reactions are the emoji the user put on messages of its chat.
	Reactions []BotReaction `json:"reactions,omitempty"`
	// Folder is where the bot's files are on its computer, and Files are the
	// ones there now, by name, then its last days of notes, newest first, as
	// "memory/YYYY-MM-DD.md".
	Folder string   `json:"folder,omitempty"`
	Files  []string `json:"files,omitempty"`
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
	DraftsOff *bool `json:"drafts_off,omitempty"`
	// RuntimeMode is what the Bot's sessions may do, one of the modes of a
	// chat. A new Bot without one is in full access. Only the user may change it.
	RuntimeMode *string     `json:"runtime_mode,omitempty"`
	CheckIn     *BotCheckIn `json:"check_in,omitempty"`
	// Companion gives the bot a mood, tiredness, and a diary, or takes them away.
	Companion *bool `json:"companion,omitempty"`
	// Voice is when it answers with its voice: off, inbound, smart, or always.
	Voice *string `json:"voice,omitempty"`
	// Profile is the engine, model, and effort of the bot's chat. A new bot
	// without one starts on the primary bot's, or on the first installed engine.
	Profile *ExecutionProfile `json:"profile,omitempty"`
	// TalkEffort is how hard the bot thinks while it talks: low, medium, or
	// high. Empty goes back to low. Its helpers keep the effort of Profile.
	TalkEffort *string `json:"talk_effort,omitempty"`
	// OwnEffort is how hard its helpers think at routines and at what the bot
	// begins of its own accord: low, medium, high, or agent for the effort of
	// Profile. Empty goes back to medium. Work a message of the user asked for
	// keeps the effort of Profile.
	OwnEffort *string `json:"own_effort,omitempty"`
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

// ModelUse is what model calls used: how many there were, and their tokens.
// Input counts what was read from the cache too. Input, Cached, and Output are
// 0 where the engine does not say.
type ModelUse struct {
	Calls  int64 `json:"calls,omitempty"`
	Tokens int64 `json:"tokens,omitempty"`
	Input  int64 `json:"input,omitempty"`
	Cached int64 `json:"cached,omitempty"`
	Output int64 `json:"output,omitempty"`
}

// Plus adds what other model calls used.
func (u ModelUse) Plus(o ModelUse) ModelUse {
	return ModelUse{Calls: u.Calls + o.Calls, Tokens: u.Tokens + o.Tokens, Input: u.Input + o.Input, Cached: u.Cached + o.Cached, Output: u.Output + o.Output}
}

// Who used a bot's tokens. Every model call of a bot has one owner.
const (
	BotUsageTalk     = "talk"       // turns of its chat that the user started
	BotUsageWork     = "work"       // helpers the user's messages led to
	BotUsageRoutine  = "routine"    // helpers of a routine; Owner names the routine
	BotUsageOwnWork  = "own_work"   // steps of a piece of its own work; Owner names the piece
	BotUsageUpkeep   = "upkeep"     // other helpers it began itself: looking after sessions, notes, and routines
	BotUsageOnItsOwn = "on_its_own" // check-ins, news, and promises
	BotUsageClerk    = "clerk"      // single questions beside the conversation
	BotUsageReview   = "review"     // the engine's own review of commands
)

// BotUsageKinds lists the owners in the order they are shown.
var BotUsageKinds = []string{BotUsageTalk, BotUsageWork, BotUsageRoutine, BotUsageOwnWork, BotUsageUpkeep, BotUsageOnItsOwn, BotUsageClerk, BotUsageReview}

// BotUsageInput asks for the last Days days of usage (1 to 90; 0 means 7).
type BotUsageInput struct {
	Days int `json:"days,omitempty"`
}

// BotUsageRow is what one owner used of one bot's tokens on one day.
type BotUsageRow struct {
	Day   string `json:"day"` // "YYYY-MM-DD" in the bots' time zone
	BotID string `json:"bot_id"`
	Kind  string `json:"kind"`
	// Owner is the routine of a BotUsageRoutine row, or the piece of work of a
	// BotUsageOwnWork row, with its name while it exists.
	Owner     string `json:"owner,omitempty"`
	OwnerName string `json:"owner_name,omitempty"`
	Calls     int64  `json:"calls"` // model calls
	Tokens    int64  `json:"tokens"`
	// Input, Cached, and Output are 0 where the engine does not say.
	Input  int64 `json:"input,omitempty"`
	Cached int64 `json:"cached,omitempty"`
	Output int64 `json:"output,omitempty"`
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

// A bot's files, in its own folder. They are what it is and what it remembers:
// the bot keeps them, and the user can read and edit them.
const (
	BotFileAgents    = "AGENTS.md"    // how it works, and the user's rules
	BotFileSoul      = "SOUL.md"      // character, tone, and limits
	BotFileIdentity  = "IDENTITY.md"  // name and vibe
	BotFileUser      = "USER.md"      // about the user
	BotFileMemory    = "MEMORY.md"    // lasting facts and decisions
	BotFileHeartbeat = "HEARTBEAT.md" // what it checks when it wakes on its own
	BotFileBootstrap = "BOOTSTRAP.md" // a new bot's first steps, deleted when done
	// BotNotesDir holds one file of notes a day, "YYYY-MM-DD.md".
	BotNotesDir = "memory"
	// BotDiaryDir holds the diary of a companion, a file a day, and
	// BotMoodsDir how it feels.
	BotDiaryDir = "diary"
	BotMoodsDir = "emotions"
	// BotTravelsDir holds where it is, where it was, and its journals.
	BotTravelsDir = "travels"
	// BotPhotosDir holds the photos it took, and BotAlbumDir the ones of itself
	// that were liked, which the next go by.
	BotPhotosDir = "photos"
	BotAlbumDir  = "selfies"
)

// BotWorkspaceDir is the folder under <StateDir>/bots that all bots work in.
const BotWorkspaceDir = "workspace"

// BotFileNames lists a bot's files in the order it reads them and the user sees them.
var BotFileNames = []string{BotFileAgents, BotFileSoul, BotFileIdentity, BotFileUser, BotFileMemory, BotFileHeartbeat, BotFileBootstrap}

// BotSay is a bot's decision about something it was not just asked: whether
// the user hears of it, and when.
type BotSay struct {
	Decision string `json:"decision"`
	Text     string `json:"text,omitempty"`
	// Subject is what it is about, as kind:id.
	Subject  string `json:"subject,omitempty"`
	Reason   string `json:"reason,omitempty"`
	At       string `json:"at,omitempty"`     // later: a time
	Moment   string `json:"moment,omitempty"` // later: one of BotMoments, instead of a time
	NeedsYou bool   `json:"needs_you,omitempty"`
}

// What a bot decides with say.
const (
	BotSayNothing = "nothing"
	BotSayNow     = "now"
	BotSayLater   = "later"
)

// Moments a message can wait for.
const (
	BotMomentBreak   = "break"    // a pause in what the user is doing
	BotMomentAway    = "away"     // they have left their computers
	BotMomentCheckIn = "check_in" // the bot's next check-in
)

// BotMoments lists the moments a message can wait for.
var BotMoments = []string{BotMomentBreak, BotMomentAway, BotMomentCheckIn}

// How a saying stands.
const (
	BotSayingUnsaid = "unsaid" // the bot decided to say nothing
	BotSayingHeld   = "held"   // it waits for its moment
	BotSayingSaid   = "said"
	BotSayingBack   = "back" // the user got there first, and it went back to its author
)

// How the user took what a bot said unasked.
const (
	BotTakenOpened   = "opened"
	BotTakenAnswered = "answered"
	BotTakenActed    = "acted"
	BotTakenPutAway  = "put_away"
	BotTakenLeft     = "left"
	BotTakenUseful   = "useful"
	BotTakenUnneeded = "not_needed"
)

const maxBotSayRunes = 16384

// NormalizeBotSay trims a say call and checks it. dueMs is when a later one
// is due by its time, 0 when it waits for a moment.
func NormalizeBotSay(in BotSay, now time.Time) (out BotSay, dueMs int64, err error) {
	out = BotSay{
		Decision: strings.ToLower(strings.TrimSpace(in.Decision)),
		Text:     strings.TrimSpace(in.Text),
		Subject:  TruncateRunes(strings.TrimSpace(in.Subject), 200),
		Reason:   TruncateRunes(strings.Join(strings.Fields(in.Reason), " "), 300),
		NeedsYou: in.NeedsYou,
	}
	switch out.Decision {
	case BotSayNothing:
		out.Text, out.NeedsYou = "", false
		return out, 0, nil
	case BotSayNow, BotSayLater:
	default:
		return out, 0, errors.New("decision is nothing, now, or later")
	}
	if out.Text == "" {
		return out, 0, errors.New("give the text the user is to read")
	}
	if utf8.RuneCountInString(out.Text) > maxBotSayRunes {
		return out, 0, errors.New("the text is too long")
	}
	if out.Decision == BotSayNow {
		return out, 0, nil
	}
	if at := strings.TrimSpace(in.At); at != "" {
		t, perr := time.Parse(time.RFC3339, at)
		if perr != nil {
			return out, 0, errors.New("at is a date and time with its offset, such as 2027-01-31T09:00:00+01:00")
		}
		if !t.After(now) {
			return out, 0, errors.New("at is in the past. Use now, or a later time")
		}
		out.At = t.Format(time.RFC3339)
		return out, t.UnixMilli(), nil
	}
	out.Moment = strings.ToLower(strings.TrimSpace(in.Moment))
	if !slices.Contains(BotMoments, out.Moment) {
		return out, 0, errors.New("later needs at, or a moment: break, away, or check_in")
	}
	return out, 0, nil
}

// BotHelper is what a session knows when a bot gave it work: a helper does
// what the bot, which only talks, does not (docs/specs/bot-runtime.md,
// section 5).
type BotHelper struct {
	// Task is the job as the bot put it, cut for lists.
	Task string `json:"task,omitempty"`
	// About says in a few words what it is about, for the user.
	About string `json:"about,omitempty"`
	// Answer is where its last message goes: to the user as it is, to the bot,
	// or to nobody when no one asked for the work and it speaks with say.
	Answer string `json:"answer,omitempty"`
	// After names the helpers it waited for.
	After []string `json:"after,omitempty"`
	// RoutineID and RunID are the routine and the run it works for.
	RoutineID string `json:"routine_id,omitempty"`
	RunID     string `json:"run_id,omitempty"`
	// WorkID is the piece of the bot's own work it takes a step of (OwnWork).
	WorkID string `json:"work_id,omitempty"`
	// ForUser says the user asked for the work, so it may ask them for what
	// it needs as a turn of their own may. Work nobody asked for reports what
	// is missing instead: nobody sits there to answer a card.
	ForUser bool `json:"for_user,omitempty"`
	// Was is the ID it waited with before it had a session, by which helpers
	// that come after it know it. Quote is the user's message it is for.
	Was   string `json:"was,omitempty"`
	Quote string `json:"quote,omitempty"`
	// Subjects are what it has read about, as kind:id, newest last. What the
	// user does about one of them reaches it while it works.
	Subjects []string `json:"subjects,omitempty"`
	// Places are how far it has read each source, by source. They become the
	// reader's places when it ends well, so what a helper read before it
	// failed is read again by the next one.
	Places map[string]BotReadMark `json:"places,omitempty"`
}

// BotReadMark is how far a reader has read one source, and when it read it.
type BotReadMark struct {
	Mark string `json:"mark"`
	AtMs int64  `json:"at_ms,omitempty"`
}

// MaxBotHelperPlaces is how many sources a helper keeps a place in.
const MaxBotHelperPlaces = 200

// Where a helper's last message goes.
const (
	BotHelperAnswerUser = "user"
	BotHelperAnswerBot  = "me"
	BotHelperAnswerNone = "none"
)

// MaxBotHelperSubjects is how many subjects a helper keeps.
const MaxBotHelperSubjects = 60

// Clone copies a helper record.
func (h *BotHelper) Clone() *BotHelper {
	if h == nil {
		return nil
	}
	cp := *h
	cp.After, cp.Subjects, cp.Places = slices.Clone(h.After), slices.Clone(h.Subjects), maps.Clone(h.Places)
	return &cp
}

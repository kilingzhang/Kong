package agentproto

import "strings"

// What a bot knows of where the user's attention is. Apps report what is in
// front and single acts; the computer of the primary bot keeps them as traces
// (docs/specs/bot-runtime.md, section 8).

// UserFront is what Kong shows in front on a device.
type UserFront struct {
	// Subject is what it is, as kind:id: session, task, flow, bot, file, or url.
	Subject string `json:"subject,omitempty"`
	Title   string `json:"title,omitempty"`
	// SinceMs is since when it has been in front.
	SinceMs int64 `json:"since_ms,omitempty"`
}

// UserOutside is the app in front outside Kong. Apps report it only where the
// user switched screen memory on, which asks for the permission.
type UserOutside struct {
	App     string `json:"app,omitempty"`
	Title   string `json:"title,omitempty"`
	SinceMs int64  `json:"since_ms,omitempty"`
}

// How steadily the user types and clicks. Never which keys.
const (
	UserPaceNone   = 0
	UserPaceLight  = 1
	UserPaceSteady = 2
	UserPaceBusy   = 3
)

// Kinds of single acts of the user.
const (
	UserTraceOpened   = "opened"   // looked at it
	UserTraceRead     = "read"     // read it to its end
	UserTraceWrote    = "wrote"    // wrote in it
	UserTraceAnswered = "answered" // answered or approved what it asked
	UserTraceStopped  = "stopped"  // stopped its turn
	UserTraceMarked   = "marked"   // marked it read
	UserTracePutAway  = "put_away" // put a notice away
	UserTraceUseful   = "useful"   // said a bot's message was useful
	UserTraceUnneeded = "not_needed"
)

// UserTraceKinds lists the kinds an app may report.
var UserTraceKinds = []string{UserTraceOpened, UserTraceRead, UserTraceWrote, UserTraceAnswered, UserTraceStopped, UserTraceMarked, UserTracePutAway, UserTraceUseful, UserTraceUnneeded}

// UserTrace is one act of the user.
type UserTrace struct {
	AtMs    int64  `json:"at_ms,omitempty"`
	Device  string `json:"device,omitempty"`
	Kind    string `json:"kind"`
	Subject string `json:"subject"`
	// Detail says more in a few words, such as a title.
	Detail string `json:"detail,omitempty"`
}

// PeerNoteUserTrace brings an act of the user that a computer saw itself to
// the computer of the primary bot.
const PeerNoteUserTrace = "user_trace"

// UserTraceInput is the agent.user.trace call: an app reports acts.
type UserTraceInput struct {
	Traces []UserTrace `json:"traces"`
}

// Subject kinds.
const (
	SubjectSession = "session"
	SubjectTask    = "task"
	SubjectFlow    = "flow" // a run of a Workflow
	SubjectBot     = "bot"
	SubjectFile    = "file"
	SubjectURL     = "url"
	SubjectMail    = "mail"
	SubjectPerson  = "person"
	SubjectSaying  = "saying"
)

// Subject writes a subject the one way it is written everywhere: kind:id.
func Subject(kind, id string) string {
	id = strings.TrimSpace(id)
	if kind == "" || id == "" {
		return ""
	}
	return kind + ":" + id
}

// SplitSubject reads a subject.
func SplitSubject(subject string) (kind, id string) {
	kind, id, ok := strings.Cut(strings.TrimSpace(subject), ":")
	if !ok || kind == "" || id == "" {
		return "", ""
	}
	return kind, id
}

// BotSenses says which of the senses about the user are on. All are on until
// the user switches one off.
type BotSenses struct {
	FrontOff   bool `json:"front_off,omitempty"`   // what is in front in Kong
	PaceOff    bool `json:"pace_off,omitempty"`    // how steadily they type and click
	OutsideOff bool `json:"outside_off,omitempty"` // the app in front outside Kong
	ActsOff    bool `json:"acts_off,omitempty"`    // what they read, wrote, answered, and put away
	WordsOff   bool `json:"words_off,omitempty"`   // what they write, to learn what they care about
}

// BotAttentionView is the agent.bots.attention.get answer: what the bots know
// of the user right now.
type BotAttentionView struct {
	Senses    BotSenses   `json:"senses"`
	Situation string      `json:"situation"`
	Away      bool        `json:"away,omitempty"`
	Break     bool        `json:"break,omitempty"`
	Traces    []UserTrace `json:"traces,omitempty"`
}

// BotAttentionSetInput is the agent.bots.attention.set call.
type BotAttentionSetInput struct {
	Senses BotSenses `json:"senses"`
}

// BotGuidance is the lines every bot begins with about what the user wants to
// hear of: Kong's text at first, the user's from then on.
type BotGuidance struct {
	Text string `json:"text"`
	// Edited says the user changed it, so Kong no longer replaces its part.
	Edited bool `json:"edited,omitempty"`
}

// BotGuidanceSetInput is the agent.bots.guidance.set call: the whole text as
// the user wants it. An empty text brings Kong's own lines back.
type BotGuidanceSetInput struct {
	Text string `json:"text"`
}

// MaxBotGuidanceRunes caps the guidance.
const MaxBotGuidanceRunes = 6000

// BotSayingsInput is the agent.bots.sayings.list call.
type BotSayingsInput struct {
	BotID   string `json:"bot_id,omitempty"`
	State   string `json:"state,omitempty"`
	SinceMs int64  `json:"since_ms,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

// BotSayingView is one thing a bot wanted to say of its own accord.
type BotSayingView struct {
	ID        string `json:"id"`
	BotID     string `json:"bot_id"`
	AtMs      int64  `json:"at_ms"`
	State     string `json:"state"` // BotSayingUnsaid | Held | Said | Back
	Decision  string `json:"decision"`
	Subject   string `json:"subject,omitempty"`
	Text      string `json:"text,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Moment    string `json:"moment,omitempty"`
	DueMs     int64  `json:"due_ms,omitempty"`
	NeedsYou  bool   `json:"needs_you,omitempty"`
	Helper    string `json:"helper,omitempty"`
	RoutineID string `json:"routine_id,omitempty"`
	SaidMs    int64  `json:"said_ms,omitempty"`
	Taken     string `json:"taken,omitempty"`
	TakenMs   int64  `json:"taken_ms,omitempty"`
	Back      string `json:"back,omitempty"`
}

// BotSayingReactInput is the agent.bots.sayings.react call: Useful or Not needed.
type BotSayingReactInput struct {
	BotID string `json:"bot_id"`
	ID    string `json:"id"`
	Taken string `json:"taken"` // BotTakenUseful | BotTakenUnneeded
}

// How a helper stands.
const (
	BotHelperWaiting  = "waiting" // for a free place, or for the helpers it comes after
	BotHelperWorking  = "working"
	BotHelperNeedsYou = "needs_you" // it waits for the user, on a card
)

// BotHelperView is a helper of a bot as the app and agents see it.
type BotHelperView struct {
	ID    string `json:"id"`
	BotID string `json:"bot_id"`
	// About says in a few words what it works on, and Task how the bot put it.
	About string `json:"about,omitempty"`
	Task  string `json:"task,omitempty"`
	State string `json:"state"`
	// Answer is where its last message goes: BotHelperAnswerUser, Bot, or None.
	Answer     string   `json:"answer,omitempty"`
	After      []string `json:"after,omitempty"`
	RoutineID  string   `json:"routine_id,omitempty"`
	Computer   string   `json:"computer,omitempty"` // the other computer it works on
	StartedMs  int64    `json:"started_ms,omitempty"`
	RanSeconds int64    `json:"ran_seconds,omitempty"`
	// Quote is the user's message it is for.
	Quote string `json:"quote,omitempty"`
}

// BotHelpersInput is the agent.bots.work.list call.
type BotHelpersInput struct {
	BotID string `json:"bot_id,omitempty"`
}

// BotHelperTellInput is the agent.bots.work.tell call.
type BotHelperTellInput struct {
	BotID string `json:"bot_id"`
	ID    string `json:"id"`
	Text  string `json:"text"`
}

// BotHelperStopInput is the agent.bots.work.stop call.
type BotHelperStopInput struct {
	BotID string `json:"bot_id"`
	ID    string `json:"id"`
}

// SessionDigestInput is the agent.session.digest.get call.
type SessionDigestInput struct {
	SessionID string `json:"session_id"`
}

// SessionDigest says in a few lines what a session is for, where it stands,
// and what is open, up to a position of its messages. It belongs to the
// session and is kept on its computer.
type SessionDigest struct {
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
	Position  int    `json:"position"`
	AtMs      int64  `json:"at_ms,omitempty"`
}

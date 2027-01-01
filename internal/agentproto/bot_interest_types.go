package agentproto

import (
	"slices"
	"strings"
	"time"
)

// Interest is something the user cares about, as Kong learned it from what
// they wrote or as they put it on the list themselves. There is one list for
// a user, the same on all their computers, and every Bot begins with it
// (docs/specs/bot-initiative.md, section 3).
type Interest struct {
	ID      string `json:"id"`
	Subject string `json:"subject"`         // what it is, as the user would name it
	About   string `json:"about,omitempty"` // what they want of it or what troubles them
	Kind    string `json:"kind,omitempty"`  // one of InterestKinds
	State   string `json:"state"`
	// BotID is set on what only one Bot knows: health and feelings, which stay
	// with the Bot the user talks with about them.
	BotID string `json:"bot_id,omitempty"`
	// ByUser says that the user chose the state, and Worded that the words are
	// theirs. Kong changes neither, except that something they wrote later can
	// end it.
	ByUser bool `json:"by_user,omitempty"`
	Worded bool `json:"worded,omitempty"`
	// Quotes are what they wrote about it, oldest first, and Days when, as
	// 2006-01-02, oldest first.
	Quotes []InterestQuote `json:"quotes,omitempty"`
	Days   []string        `json:"days,omitempty"`
	// Work is what Bots did about it of their own accord, oldest first.
	Work []InterestWork `json:"work,omitempty"`

	// EndMs is when a resting one ended: what they wrote before does not wake it.
	EndMs     int64 `json:"end_ms,omitempty"`
	MadeMs    int64 `json:"made_ms"`
	ChangedMs int64 `json:"changed_ms"`
	UserMs    int64 `json:"user_ms,omitempty"` // when the user last changed it
}

// InterestQuote is something the user wrote, and where.
type InterestQuote struct {
	Text      string `json:"text"`
	AtMs      int64  `json:"at_ms"`
	Device    string `json:"device,omitempty"` // host ID of the chat's computer
	SessionID string `json:"session_id,omitempty"`
	BotID     string `json:"bot_id,omitempty"` // written to this Bot
}

// How an interest stands.
const (
	InterestNoticed = "noticed" // seen on one day only, not shown to anybody
	InterestActive  = "active"
	InterestResting = "resting"
	InterestRemoved = "removed" // the user does not want it; kept so that it does not come back
	InterestGone    = "gone"    // it became part of another or came to nothing; kept until every computer knows
)

// What an interest is.
const (
	InterestProject  = "project"
	InterestQuestion = "question"
	InterestWorry    = "worry"
	InterestPlan     = "plan"
	InterestTopic    = "topic"
)

// InterestKinds are the kinds in the order a form shows them.
var InterestKinds = []string{InterestProject, InterestQuestion, InterestWorry, InterestPlan, InterestTopic}

// The longest an interest may be.
const (
	MaxInterestSubjectRunes = 80
	MaxInterestAboutRunes   = 240
)

// Shown reports whether an interest is on the list as a Bot and its page show it.
func (it Interest) Shown(botID string) bool {
	return (it.State == InterestActive || it.State == InterestResting) && (it.BotID == "" || it.BotID == botID)
}

// LastMs is when the user last wrote about it, or put it on the list.
func (it Interest) LastMs() int64 {
	at := it.MadeMs
	if n := len(it.Quotes); n > 0 {
		at = it.Quotes[n-1].AtMs
	}
	if it.ByUser || it.Worded {
		at = max(at, it.UserMs)
	}
	return at
}

// Clone copies an interest with its lists.
func (it Interest) Clone() Interest {
	it.Quotes, it.Days, it.Work = slices.Clone(it.Quotes), slices.Clone(it.Days), slices.Clone(it.Work)
	return it
}

// CompareInterests puts active ones before resting ones, and the one they
// wrote about last first.
func CompareInterests(a, b Interest) int {
	if x, y := a.State == InterestActive, b.State == InterestActive; x != y {
		if x {
			return -1
		}
		return 1
	}
	if d := b.LastMs() - a.LastMs(); d != 0 {
		return int(max(-1, min(1, d)))
	}
	return strings.Compare(a.ID, b.ID)
}

// interestDayBegins is when a new day begins for an interest: an evening that
// goes on after midnight is one day.
const interestDayBegins = 5 * time.Hour

// InterestDay is the day a message counts for.
func InterestDay(at time.Time) string { return at.Add(-interestDayBegins).Format("2006-01-02") }

// UserWord is a message the user wrote, as a computer keeps it for a while so
// that Kong can learn from it what they care about.
type UserWord struct {
	ID        int64  `json:"id"`
	AtMs      int64  `json:"at_ms"`
	Text      string `json:"text"`
	SessionID string `json:"session_id,omitempty"`
	BotID     string `json:"bot_id,omitempty"` // written to a Bot
	Title     string `json:"title,omitempty"`  // of the chat
	Project   string `json:"project,omitempty"`
}

// UserWordsInput asks a computer for what the user wrote in its chats.
type UserWordsInput struct {
	AfterID int64 `json:"after_id,omitempty"`
	Limit   int   `json:"limit,omitempty"`
}

// UserWordsResult is the agent.user.words answer, oldest first.
type UserWordsResult struct {
	Words []UserWord `json:"words,omitempty"`
	More  bool       `json:"more,omitempty"`
}

// PeerNoteInterests brings interests that changed on one of the user's
// computers to another.
const PeerNoteInterests = "interests"

// InterestsNote is the body of a PeerNoteInterests note.
type InterestsNote struct {
	Interests []Interest `json:"interests"`
}

// BotInterestsInput asks for the list as one Bot knows it.
type BotInterestsInput struct {
	BotID string `json:"bot_id"`
}

// BotInterestsView is the agent.bots.interests.list answer.
type BotInterestsView struct {
	Interests []Interest `json:"interests,omitempty"`
	// Reader is the Bot that reads what the user wrote, when it lives on this
	// computer. It is another computer's otherwise.
	Reader string `json:"reader,omitempty"`
	// ReadMs is when it last did, Reading that it does now, and Error why the
	// last try failed.
	ReadMs  int64  `json:"read_ms,omitempty"`
	Reading bool   `json:"reading,omitempty"`
	Error   string `json:"error,omitempty"`
	Off     bool   `json:"off,omitempty"` // the user switched the learning off
}

// BotInterestSaveInput adds an interest, or changes one. A field left out
// stays as it is.
type BotInterestSaveInput struct {
	ID      string  `json:"id,omitempty"` // empty adds one
	Subject *string `json:"subject,omitempty"`
	About   *string `json:"about,omitempty"`
	Kind    *string `json:"kind,omitempty"`
	State   *string `json:"state,omitempty"` // active or resting
	// BotID keeps a new one with one Bot, for health and feelings.
	BotID string `json:"bot_id,omitempty"`
}

// BotInterestRemoveInput takes an interest off the list for good.
type BotInterestRemoveInput struct {
	ID string `json:"id"`
}

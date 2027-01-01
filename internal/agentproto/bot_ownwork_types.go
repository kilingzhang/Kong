package agentproto

import "slices"

// OwnWork is a piece of work a Bot carries on of its own accord: something it
// takes further for its user that nobody asked it for. It belongs to one
// interest and goes on over days, one step at a time, until the user has
// something in hand (docs/specs/bot-initiative.md, section 4).
type OwnWork struct {
	ID         string `json:"id"`
	BotID      string `json:"bot_id"`
	InterestID string `json:"interest_id"`
	// For is the interest in the words it had when the work began.
	For   string `json:"for"`
	Title string `json:"title"` // in a few words, for the user
	Goal  string `json:"goal"`  // what the user has in hand at the end
	Why   string `json:"why,omitempty"`
	State string `json:"state"` // one of the OwnWork states

	Next  string        `json:"next,omitempty"`  // what the next step does
	Notes string        `json:"notes,omitempty"` // what it has to know
	Steps []OwnWorkStep `json:"steps,omitempty"` // the last ones, oldest first
	// Count is how many steps there were, Dry those in a row that brought nothing
	// new, and Failed those in a row that broke off.
	Count  int `json:"count,omitempty"`
	Dry    int `json:"dry,omitempty"`
	Failed int `json:"failed,omitempty"`

	// StepMs is when the step under way began, 0 between steps, and Kept what
	// that step said about how the work goes on.
	StepMs int64        `json:"step_ms,omitempty"`
	Kept   *OwnWorkKept `json:"kept,omitempty"`
	// UntilMs is when the next step begins, and Session the session it waits
	// for, whichever comes first.
	UntilMs int64  `json:"until_ms,omitempty"`
	Session string `json:"session,omitempty"`
	// Heard is what the user said about the work since the last step, and
	// Subjects what its steps read about, newest last.
	Heard    []string `json:"heard,omitempty"`
	Subjects []string `json:"subjects,omitempty"`
	// Loose says that its agent broke off in the lock of a step before any ever
	// got through one there (docs/specs/bot-initiative.md, section 5). Its steps
	// run without the lock, and change no code.
	Loose bool `json:"loose,omitempty"`
	// Copy is the project whose code the work changes, nil without one.
	Copy *OwnWorkCopy `json:"copy,omitempty"`

	// Result says in a line what came of it, or why it was given up. Saying
	// is the message that brought it, and How how the user took it, one of the
	// BotTaken values.
	Result string `json:"result,omitempty"`
	Saying string `json:"saying,omitempty"`
	How    string `json:"how,omitempty"`

	MadeMs int64 `json:"made_ms"`
	EndMs  int64 `json:"end_ms,omitempty"`
	// Tokens is what it used so far. Only a list has it.
	Tokens int64 `json:"tokens,omitempty"`
}

// OwnWorkCopy is a copy of a project on a branch of its own, the only place
// where a Bot changes code nobody asked it to change. The folder is there while
// the work goes on. The branch stays, with what was committed on it, until the
// user takes it over or deletes it.
type OwnWorkCopy struct {
	ProjectID string `json:"project_id"`
	Project   string `json:"project"` // its name
	Path      string `json:"path"`
	Lease     string `json:"lease,omitempty"` // of the worktree, "" once the folder is gone
	Branch    string `json:"branch"`
	Base      string `json:"base"` // the branch it began from
	// Files is how many files the branch changes, 0 before the first commit.
	Files int `json:"files,omitempty"`
	// Reminded is set once the user was told that the branch is still there.
	Reminded bool `json:"reminded,omitempty"`
}

// Committed reports whether there is work on the branch.
func (c *OwnWorkCopy) Committed() bool { return c != nil && c.Files > 0 }

// OwnWorkStep is a step that ended.
type OwnWorkStep struct {
	AtMs      int64  `json:"at_ms"`
	Brought   string `json:"brought,omitempty"` // what is new since the step before
	SessionID string `json:"session_id,omitempty"`
}

// OwnWorkKept is what a step under way said about how the work goes on.
type OwnWorkKept struct {
	Brought string `json:"brought,omitempty"`
	Next    string `json:"next,omitempty"`
	UntilMs int64  `json:"until_ms,omitempty"`
	Session string `json:"session,omitempty"`
	End     string `json:"end,omitempty"` // OwnWorkFinished or OwnWorkGivenUp
	Reason  string `json:"reason,omitempty"`
}

// Decided reports whether a step said how the work goes on.
func (k *OwnWorkKept) Decided() bool { return k != nil && (k.Next != "" || k.End != "") }

// How a piece of work stands.
const (
	OwnWorkOpen     = "open"     // a step is under way, or the next one is due
	OwnWorkResting  = "resting"  // it waits for a time or a session
	OwnWorkFinished = "finished" // the user has something in hand
	OwnWorkGivenUp  = "given_up"
)

// OwnWorkGoesOn reports whether work in a state is not over yet.
func OwnWorkGoesOn(state string) bool { return state == OwnWorkOpen || state == OwnWorkResting }

// GoesOn reports whether the work is not over yet.
func (w OwnWork) GoesOn() bool { return OwnWorkGoesOn(w.State) }

// Clone copies a piece of work with its lists.
func (w OwnWork) Clone() OwnWork {
	w.Steps, w.Heard, w.Subjects = slices.Clone(w.Steps), slices.Clone(w.Heard), slices.Clone(w.Subjects)
	if w.Kept != nil {
		kept := *w.Kept
		w.Kept = &kept
	}
	if w.Copy != nil {
		at := *w.Copy
		w.Copy = &at
	}
	return w
}

// InterestWork is what a Bot did about an interest of its own accord, as every
// computer of the user knows it. One that is not over keeps the interest from
// every other Bot.
type InterestWork struct {
	ID    string `json:"id"` // of the OwnWork
	BotID string `json:"bot_id"`
	Title string `json:"title"`
	State string `json:"state"`
	// UntilMs is when the next step of one that rests begins.
	UntilMs   int64  `json:"until_ms,omitempty"`
	Result    string `json:"result,omitempty"`
	How       string `json:"how,omitempty"` // how the user took it
	MadeMs    int64  `json:"made_ms"`
	EndMs     int64  `json:"end_ms,omitempty"`
	ChangedMs int64  `json:"changed_ms"`
}

// BotOwnWorkInput asks for the work Bots began of their own accord, of one
// Bot or of all Bots of a computer.
type BotOwnWorkInput struct {
	BotID string `json:"bot_id,omitempty"`
}

// BotOwnWorkView is the agent.bots.own.list answer, newest first.
type BotOwnWorkView struct {
	Work []OwnWork `json:"work"`
	// Looked says for each Bot when it last looked for something to take
	// further, and why it found nothing.
	Looked []BotOwnWorkLook `json:"looked,omitempty"`
}

// BotOwnWorkLook is a Bot's last look for work of its own.
type BotOwnWorkLook struct {
	BotID   string `json:"bot_id"`
	AtMs    int64  `json:"at_ms,omitempty"`
	Nothing string `json:"nothing,omitempty"`
	Error   string `json:"error,omitempty"`
}

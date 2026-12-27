package agentproto

// Hives, Bots, and scheduled tasks own chats that may be on another computer.
// The owner link is what the two computers tell each other about such a chat.
// See docs/specs/chat-home.md 8.

// OwnerTurnInput asks an owner on another computer what it adds to a turn of
// one of its chats, just before the turn starts.
type OwnerTurnInput struct {
	Session *Session `json:"session"`
	// Device is the computer that holds the chat.
	Device string `json:"device,omitempty"`
	// Folder is where the agent works, as the agent sees it.
	Folder string `json:"folder,omitempty"`
	// Room asks for the part of this hive, and of no other owner.
	Room string `json:"room,omitempty"`
	// Issue asks for the part of this task, and of no other owner. The agent
	// knows it up to the record IssueTold, or not at all when that is 0.
	Issue     string `json:"issue,omitempty"`
	IssueTold int64  `json:"issue_told,omitempty"`
	// Flow asks for the part of this Workflow run, and of no other owner.
	Flow string `json:"flow,omitempty"`
}

// OwnerTurnOutput is the owner's part of the turn.
type OwnerTurnOutput struct {
	Bot *GuestBot `json:"bot,omitempty"`
	// Room is nil for a chat that is not in the hive any more.
	Room *RoomTurn `json:"room,omitempty"`
	// Issue is nil for a task that is gone.
	Issue *IssueTurn `json:"issue,omitempty"`
	// Flow is nil for a session the run has no work for now.
	Flow *FlowTurn `json:"flow,omitempty"`
}

// GuestBot is what a computer knows of a Bot on another one whose work it runs.
type GuestBot struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Language string `json:"language,omitempty"`
	// Chat is the Bot's chat, where its work reports.
	Chat string `json:"chat,omitempty"`
	// Rules is the Bot's AGENTS.md, which holds for its work too.
	Rules string `json:"rules,omitempty"`
	// Voice is the Bot's character in a few lines, for a helper that writes
	// to the user in its name.
	Voice string `json:"voice,omitempty"`
	// Guidance is the user's guidance on what is worth a word, for a helper
	// that decides itself what they hear.
	Guidance string `json:"guidance,omitempty"`
}

// Kinds of notes about the chats of an owner.
const (
	// PeerNoteBotCard brings a card of a Bot's work to the Bot's chat, and the
	// answer back.
	PeerNoteBotCard = "bot_card"
	// PeerNoteBotChanged tells the computers that run a Bot's work about the Bot.
	PeerNoteBotChanged = "bot_changed"
	// PeerNoteGoOn lets a Bot's work go on after the user did what it asked for.
	PeerNoteGoOn = "go_on"
	// PeerNoteTurnEnded tells an owner how a turn of its chat ended.
	PeerNoteTurnEnded = "turn_ended"
	// PeerNoteServiceEnded tells a chat that a command it left running on its
	// project's computer has ended.
	PeerNoteServiceEnded = "service_ended"
	// PeerNoteChatDeleted tells the computer of a scheduled task that a chat of
	// the task is gone.
	PeerNoteChatDeleted = "chat_deleted"
)

// ScheduledRun has the computer where a scheduled task runs start one run, in
// a new chat or in the one the task goes on in.
type ScheduledRun struct {
	// ID names the run, so that a Workflow is started once for it.
	ID string `json:"id,omitempty"`
	// Host is the computer the task is on, empty for the one that runs it.
	Host string        `json:"host,omitempty"`
	Task ScheduledTask `json:"task"`
	// Prompt is what this run says.
	Prompt string `json:"prompt"`
	// Repeats skips the run while an earlier one still waits in the chat.
	Repeats bool `json:"repeats,omitempty"`
}

// ScheduledRunStarted is the chat of a run, and its turn once that is known.
type ScheduledRunStarted struct {
	SessionID string `json:"session_id,omitempty"`
	TurnID    string `json:"turn_id,omitempty"`
	// Waiting says that nothing was started: the last run is "queued" behind
	// other work of the chat, or "held" until the user goes on.
	Waiting string `json:"waiting,omitempty"`
	// FlowID is the Workflow run that was started in place of a chat. Busy says
	// that none was: FlowID is not over yet, and one runs at a time.
	FlowID string `json:"flow_id,omitempty"`
	Busy   bool   `json:"busy,omitempty"`
	// Error is why the chat was made and its turn did not start.
	Error string `json:"error,omitempty"`
}

// ChatDeleted names a chat that is gone for good.
type ChatDeleted struct {
	SessionID string `json:"session_id"`
}

// BotCard is a card that the user sees in the Bot's chat for work the Bot has
// on another computer. Both computers keep it, and the first answer counts.
type BotCard struct {
	ID    string `json:"id"`
	BotID string `json:"bot_id,omitempty"`
	// WorkID is the session that waits for the answer.
	WorkID string `json:"work_id,omitempty"`
	Key    string `json:"key,omitempty"`
	// Request opens the card. Without it, the card has ended.
	Request *PendingRequest  `json:"request,omitempty"`
	Answer  *RequestDecision `json:"answer,omitempty"`
	// Ended says how it ended without the user's answer.
	Ended string `json:"ended,omitempty"`
}

// BotChanged is news about a Bot for the computers that run its work.
type BotChanged struct {
	BotID       string `json:"bot_id"`
	RuntimeMode string `json:"runtime_mode,omitempty"`
	// Deleted turns the Bot's work into the user's own chats.
	Deleted bool `json:"deleted,omitempty"`
}

// GoOn is what the user decided or did for a Bot's work, as their message.
type GoOn struct {
	SessionID string `json:"session_id"`
	MessageID string `json:"message_id"`
	Text      string `json:"text"`
	AskedAtMs int64  `json:"asked_at_ms,omitempty"`
	// Aside is a word of Kong to the turn under way that nobody else sees.
	Aside bool `json:"aside,omitempty"`
}

// TurnEnded is what an owner hears about a turn of its chat that ended.
type TurnEnded struct {
	SessionID string `json:"session_id"`
	BotID     string `json:"bot_id,omitempty"`
	TaskID    string `json:"task_id,omitempty"` // of a scheduled task
	TurnID    string `json:"turn_id,omitempty"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
	Origin    string `json:"origin,omitempty"`
	Tokens    int64  `json:"tokens,omitempty"`
	// Use is what the turn used, where its computer counts it.
	Use ModelUse `json:"use,omitzero"`
}

// ServiceEnded is a service of a chat that ended on its project's computer,
// with the last it wrote.
type ServiceEnded struct {
	Service SessionService `json:"service"`
	Tail    string         `json:"tail,omitempty"`
}

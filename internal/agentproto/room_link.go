package agentproto

// A hive stays on the computer of its project, and a member's chat lives on the
// computer that runs its agent. This is what the two tell each other when they
// are not the same one. See docs/specs/chat-home.md 8.

const (
	// PeerNoteRoomNews tells a member's chat what the hive has for it.
	PeerNoteRoomNews = "room_news"
	// PeerNoteRoomReport tells a hive what one of its members did.
	PeerNoteRoomReport = "room_report"
	// PeerNoteRoomBot tells a Bot about a hive it opened on another computer.
	PeerNoteRoomBot = "room_bot"
)

// RoomMemberStart has a computer start the chat of a hive's member.
type RoomMemberStart struct {
	// Host is the computer that holds the hive and its project.
	Host        string           `json:"host"`
	ProjectID   string           `json:"project_id"`
	Title       string           `json:"title,omitempty"`
	RuntimeMode string           `json:"runtime_mode,omitempty"`
	Selection   ExecutionProfile `json:"selection"`
	BotID       string           `json:"bot_id,omitempty"`
	BotHost     string           `json:"bot_host,omitempty"`
	// SpawnedBy is the chat that asked for the member.
	SpawnedBy SessionRef `json:"spawned_by,omitzero"`
	// Issue is the task the hive works on, for the chat it will live in.
	Issue *IssueBinding `json:"issue,omitempty"`
}

// RoomTurn is the hive's part of a turn of one of its members.
type RoomTurn struct {
	Brief string `json:"brief"`
	// Files are those the brief names that the member does not have in its
	// folder. They are on the hive's computer.
	Files []string `json:"files,omitempty"`
	// Heard says the turn answers the person.
	Heard bool `json:"heard,omitempty"`
	// AtMs is the time on the hive's computer.
	AtMs int64 `json:"at_ms"`
}

// RoomNews is what a hive tells the chat of a member. It names the member every
// time, so a chat that missed something learns where it belongs.
type RoomNews struct {
	SessionID string `json:"session_id"`
	RoomID    string `json:"room_id"`
	MemberID  string `json:"member_id"`
	// Title is a new title for the chat.
	Title string `json:"title,omitempty"`
	// Goal puts a goal on the chat, and PauseGoal stops it.
	Goal      string `json:"goal,omitempty"`
	PauseGoal bool   `json:"pause_goal,omitempty"`
	// Wake starts a turn with this prompt.
	Wake string `json:"wake,omitempty"`
	// Left says the chat is no member any more. Stop also ends the turn it is
	// in, and Archive puts away a chat that Kong started for the hive.
	Left    bool `json:"left,omitempty"`
	Stop    bool `json:"stop,omitempty"`
	Archive bool `json:"archive,omitempty"`
}

// RoomReport is what a hive hears about one of its members. Exactly one of
// Steps, Turn, Lost and Gone is set.
type RoomReport struct {
	SessionID string `json:"session_id"`
	RoomID    string `json:"room_id"`
	// Steps is the plan of the turn under way.
	Steps []RoomStep `json:"steps,omitempty"`
	// Turn is how a turn ended.
	Turn *RoomTurnEnd `json:"turn,omitempty"`
	// Lost says a wake or a turn came to nothing through no doing of the
	// member, such as when its computer restarted.
	Lost bool `json:"lost,omitempty"`
	// Gone says the chat does not exist any more.
	Gone bool `json:"gone,omitempty"`
}

// RoomTurnEnd is what a hive goes by when a turn of a member ended. Times are
// those of the hive's computer.
type RoomTurnEnd struct {
	Status string `json:"status"`
	Reply  string `json:"reply,omitempty"`
	Error  string `json:"error,omitempty"`
	// Heard is what the hive said when the turn began. A hive that restarted
	// since does not remember it.
	Heard   bool          `json:"heard,omitempty"`
	Checks  []CheckRun    `json:"checks,omitempty"`
	Changes []FileChanges `json:"changes,omitempty"`
	// Use is every model call of the turn added up, and WorkMs how long it
	// took. A Workflow run that the hive works for counts them.
	TurnID string   `json:"turn_id,omitempty"`
	Use    ModelUse `json:"use,omitzero"`
	WorkMs int64    `json:"work_ms,omitempty"`
}

// CheckRun is a check command that a turn ran.
type CheckRun struct {
	Command string `json:"command"`
	Passed  bool   `json:"passed"`
	// Unclear says that the command line hides how the check came out, as
	// one piped into tail does.
	Unclear bool `json:"unclear,omitempty"`
	// Output is the end of a failing check's output.
	Output string `json:"output,omitempty"`
	AtMs   int64  `json:"at_ms,omitempty"`
}

// FileChanges are the files, relative to the project, that a turn changed at
// one time.
type FileChanges struct {
	Files []string `json:"files"`
	AtMs  int64    `json:"at_ms,omitempty"`
}

// RoomChat names a chat of the computer Device to its hive on another one.
type RoomChat struct {
	Device    string `json:"device"`
	SessionID string `json:"session_id"`
}

// RoomChatState is what a chat whose hive is on another computer has to know
// when a turn of it ends.
type RoomChatState struct {
	// Working says the hive still has work, so a goal of the chat waits.
	Working bool `json:"working,omitempty"`
	// HoldsGoal says the chat leads the hive and its job is not done.
	HoldsGoal bool `json:"holds_goal,omitempty"`
}

// RoomBotNews is what a Bot hears of a hive it opened, which may be on another
// computer.
type RoomBotNews struct {
	BotID  string `json:"bot_id"`
	RoomID string `json:"room_id"`
	// Line says where the hive stands. It is empty once the hive is done.
	Line string `json:"line,omitempty"`
	// Over says the user ended or deleted the hive.
	Over bool `json:"over,omitempty"`
	// Text wakes the Bot, and End marks the hive's end. Files are the ones the
	// text names, on the hive's computer.
	Text  string   `json:"text,omitempty"`
	End   bool     `json:"end,omitempty"`
	Files []string `json:"files,omitempty"`
}

// RoomOfBot is a hive that a Bot opened on another computer than its own.
type RoomOfBot struct {
	ID       string
	Computer string
	// AtWork says it is not done, as last heard.
	AtWork bool
}

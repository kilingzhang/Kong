package agentproto

// What a row of a bot's Today page is about.
const (
	BotTodayRoutine = "routine"  // a run of a routine
	BotTodayCheckIn = "check_in" // the bot looked after its user
	BotTodayWork    = "work"     // work it did or handed off, or news it saw to
	BotTodayCard    = "card"     // a card in the chat waits for the user
	BotTodaySession = "session"  // a session of the user's waits for them
)

// BotTodayFailed is the status of a row whose turn did not end well. The others
// are those of BotReport.
const BotTodayFailed = "failed"

// MaxBotTodayDays is how far back a bot's Today page goes.
const MaxBotTodayDays = 31

// BotTodayInput asks for a bot's Today page.
type BotTodayInput struct {
	ID string `json:"id"`
	// Days is how many days it covers, today being the last; 0 means 1.
	Days int `json:"days,omitempty"`
}

// BotTodayRow is one thing on the page.
type BotTodayRow struct {
	Kind   string `json:"kind"`
	Status string `json:"status,omitempty"`
	Title  string `json:"title,omitempty"` // a routine's or a session's name
	Text   string `json:"text,omitempty"`  // one line in the bot's words
	AtMs   int64  `json:"at_ms,omitempty"`
	TurnID string `json:"turn_id,omitempty"`
	// RoutineID and SessionID are what the row opens; neither opens the chat.
	RoutineID string `json:"routine_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

// BotTodayResult is the agent.bots.today result: what waits for the user, what
// came of the bot's own work, newest first, and what had nothing to report.
type BotTodayResult struct {
	Waiting []BotTodayRow `json:"waiting,omitempty"`
	Done    []BotTodayRow `json:"done,omitempty"`
	Quiet   []BotTodayRow `json:"quiet,omitempty"`
	Running int           `json:"running,omitempty"` // sessions at work for the bot
}

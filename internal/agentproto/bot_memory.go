package agentproto

// BotPeopleDir holds what a bot knows about the people in its user's life, a
// file each.
const BotPeopleDir = "people"

// BotMemory is one thing a bot remembers about its user.
type BotMemory struct {
	ID        string `json:"id"`
	Content   string `json:"content"`
	Temporary bool   `json:"temporary,omitempty"` // true for a while only
	SaidAtMs  int64  `json:"said_at_ms,omitempty"`
}

// BotPerson is what a bot knows about somebody in its user's life.
type BotPerson struct {
	Name  string   `json:"name"`
	File  string   `json:"file"` // in the bot's folder
	Facts []string `json:"facts,omitempty"`
}

// BotMemoriesInput asks for what a bot remembers.
type BotMemoriesInput struct {
	ID string `json:"id"`
	// Query narrows it to what shares words with it, best first; empty lists
	// all, newest first.
	Query string `json:"query,omitempty"`
}

// BotMemoriesResult is the agent.bots.memories result.
type BotMemoriesResult struct {
	Memories []BotMemory `json:"memories,omitempty"`
	People   []BotPerson `json:"people,omitempty"`
}

// BotForgetInput names a memory a bot is to forget for good.
type BotForgetInput struct {
	ID       string `json:"id"`
	MemoryID string `json:"memory_id"`
}

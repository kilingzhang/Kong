package kit

import (
	"kong/internal/agentproto"
	"kong/locales"
)

// HiveAgent is an agent and its model, on a computer: a server id, "" for the
// project's own.
type HiveAgent struct {
	Engine, Model, Effort, Tier string
	Computer                    string
}

// HivePlace is the chat whose message box starts a hive.
type HivePlace struct {
	BlockID   string
	ProjectID string
	// SessionID is the chat the hive grows out of, whose agent is its first
	// member; "" for a new chat.
	SessionID string
	// First is what a new chat is set to run on, which its first member does.
	First HiveAgent
	// RuntimeMode is the permission mode of a new chat, and Issue the task it is
	// for.
	RuntimeMode string
	Issue       *agentproto.IssueRef
}

// HiveBox is the message box of a block that a hive starts in, as the parts
// drawn into it need it. Height is that of the buttons beside them.
type HiveBox struct {
	Palette Palette
	Surface AgentSurfaceSpec
	Tx      locales.Messages
	BlockID string
	Height  float32
	// Place is the chat it belongs to as it is now.
	Place func() HivePlace
	// PutAway takes the row of people away, as too few would be left in it.
	PutAway func()
}

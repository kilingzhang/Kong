package agentproto

import "time"

// How long a user can ask Kong to keep waiting for silent work.
const (
	DefaultStallWait = 30 * time.Minute
	MaxStallWait     = 24 * time.Hour
)

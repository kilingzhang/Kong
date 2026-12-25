package agentproto

import "maps"

// FolderWait is set on a chat that has a message waiting for the computer with
// the project's files. That computer did not answer in time, and the message
// goes out by itself once it does (docs/specs/chat-home.md 4.2).
type FolderWait struct {
	SinceMs int64 `json:"since_ms"`
	// Queue and QueueOpts keep the waiting messages over a restart.
	Queue     []QueuedTurn           `json:"queue,omitempty"`
	QueueOpts map[string]TurnOptions `json:"queue_options,omitempty"`
}

func (w *FolderWait) Clone() *FolderWait {
	if w == nil {
		return nil
	}
	cp := *w
	cp.Queue = CloneQueuedTurnSlice(w.Queue)
	cp.QueueOpts = maps.Clone(w.QueueOpts)
	return &cp
}

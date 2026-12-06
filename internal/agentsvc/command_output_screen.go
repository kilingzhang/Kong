//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"strings"
	"sync"
)

// TerminalOutputScreenState aliases the shared ANSI/CR screen-state reducer.
type TerminalOutputScreenState = agentproto.TerminalOutputScreenState

// CommandOutputHub maintains lazy TerminalOutputScreenState instances for active
// command items whose output contains \r overwrites or ANSI CSI control sequences.
type CommandOutputHub struct {
	mu     sync.Mutex
	states map[string]*TerminalOutputScreenState
}

// NewCommandOutputHub creates an empty CommandOutputHub.
func NewCommandOutputHub() *CommandOutputHub {
	return &CommandOutputHub{
		states: make(map[string]*TerminalOutputScreenState),
	}
}

func commandOutputHubKey(sessionID, itemID string) string {
	return sessionID + "\x00" + itemID
}

// Append folds delta onto existing output for (sessionID, itemID), lazily instantiating
// a screen state only when \r or ESC sequences are observed.
func (h *CommandOutputHub) Append(sessionID, itemID, existing, delta string) string {
	if h == nil || itemID == "" {
		if agentproto.NeedsTerminalScreenState(existing) || agentproto.NeedsTerminalScreenState(delta) {
			var st TerminalOutputScreenState
			st.Write(existing)
			st.Write(delta)
			return truncateHeadTailUTF8Bytes(st.String(), maxItemOutputBytes)
		}
		return truncateHeadTailUTF8Bytes(existing+delta, maxItemOutputBytes)
	}
	key := commandOutputHubKey(sessionID, itemID)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.states == nil {
		h.states = make(map[string]*TerminalOutputScreenState)
	}
	st := h.states[key]
	if st == nil {
		if !agentproto.NeedsTerminalScreenState(existing) && !agentproto.NeedsTerminalScreenState(delta) {
			return truncateHeadTailUTF8Bytes(existing+delta, maxItemOutputBytes)
		}
		st = &TerminalOutputScreenState{}
		st.Write(existing)
		h.states[key] = st
	}
	st.Write(delta)
	return truncateHeadTailUTF8Bytes(st.String(), maxItemOutputBytes)
}

// ClearItem removes any screen state tracked for (sessionID, itemID).
func (h *CommandOutputHub) ClearItem(sessionID, itemID string) {
	if h == nil || sessionID == "" || itemID == "" {
		return
	}
	h.mu.Lock()
	delete(h.states, commandOutputHubKey(sessionID, itemID))
	h.mu.Unlock()
}

// ClearSession removes all screen states belonging to sessionID.
func (h *CommandOutputHub) ClearSession(sessionID string) {
	if h == nil || sessionID == "" {
		return
	}
	prefix := sessionID + "\x00"
	h.mu.Lock()
	for k := range h.states {
		if strings.HasPrefix(k, prefix) {
			delete(h.states, k)
		}
	}
	h.mu.Unlock()
}

func (st *sessionStreamState) lookupLiveCommandItemLocked(ev agentproto.SessionEvent, turnID string) *liveStreamItem {
	if ev.ItemID == "" {
		return nil
	}
	if st.activeTurnID != "" && ev.TurnID != "" && ev.TurnID != st.activeTurnID {
		return nil
	}
	if li := st.lookupLiveItemLocked(turnID, ev.ItemID); li != nil {
		return li
	}
	for i := len(st.liveOrder) - 1; i >= 0; i-- {
		li := st.liveItems[st.liveOrder[i]]
		if li != nil && li.item.ID == ev.ItemID {
			return li
		}
	}
	return nil
}

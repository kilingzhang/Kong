//go:build !ios && !android

package agentsvc

import (
	"strings"
	"time"

	"kong/internal/agentproto"
)

const (
	// nodeWordsRoom is how much of what an agent says it does is kept: a line
	// on the canvas.
	nodeWordsRoom = 90
	// nodeWordsPause is how long the apps wait at least for the next words of
	// all nodes together, since each tells every app what changed.
	nodeWordsPause = 2 * time.Second
)

// nodeWords is what the agents that do nodes here say they are doing, by their
// chats. Agents say it between their steps ("Now the line height on the
// phone"), and a run shows it instead of "Working".
type nodeWords struct {
	by   map[string]string
	tell *time.Timer // set while the apps are about to be told
}

// noteNodeDoing hears what a session does. Only the words of one that does a
// node are kept, and only while its turn runs.
func (s *Service) noteNodeDoing(ev agentproto.SessionEvent) {
	desk := &s.sched.flows
	switch {
	case desk.mod == nil || ev.SessionID == "":
	case ev.Type == "turn_started", ev.Type == "turn_completed":
		// The end of a turn changes how the chat stands, which the apps hear of
		// anyway.
		desk.mu.Lock()
		delete(desk.doing.by, ev.SessionID)
		desk.mu.Unlock()
	case ev.Type == "item_completed" && saysWhatItDoes(ev.Item):
		words := agentproto.FirstWords(ev.Item.Text, nodeWordsRoom)
		if sess, _, ok := s.store.FindSession(ev.SessionID); words == "" || !ok || sess.Schedulers.Flow == nil {
			return
		}
		s.nodeDoes(ev.SessionID, words)
	}
}

// saysWhatItDoes reports whether an item is a message an agent wrote between
// its steps. Its last message says what came of the work, not what it does.
func saysWhatItDoes(it *agentproto.TurnItem) bool {
	return it != nil && (it.Kind == "commentary" || it.Kind == "assistant" && it.Phase == "commentary")
}

func (s *Service) nodeDoes(sessionID, words string) {
	desk := &s.sched.flows
	desk.mu.Lock()
	defer desk.mu.Unlock()
	if desk.doing.by[sessionID] == words {
		return
	}
	if desk.doing.by == nil {
		desk.doing.by = map[string]string{}
	}
	desk.doing.by[sessionID] = strings.Clone(words)
	if desk.doing.tell != nil {
		return
	}
	desk.doing.tell = time.AfterFunc(nodeWordsPause, func() {
		desk.mu.Lock()
		desk.doing.tell = nil
		desk.mu.Unlock()
		if !s.closed.Load() {
			s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
		}
	})
}

// nodesDoing is what each chat here that does a node says it is doing.
func (s *Service) nodesDoing() map[string]string {
	desk := &s.sched.flows
	desk.mu.Lock()
	defer desk.mu.Unlock()
	if len(desk.doing.by) == 0 {
		return nil
	}
	out := make(map[string]string, len(desk.doing.by))
	for id, words := range desk.doing.by {
		out[id] = words
	}
	return out
}

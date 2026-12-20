//go:build !ios && !android

package kongd

import (
	"sync"
	"time"
)

// roomChangedDelay gathers the records one organizer step commits into one
// agent_room_changed per room.
const roomChangedDelay = 120 * time.Millisecond

// roomEvents holds the rooms that changed since the last agent_room_changed.
type roomEvents struct {
	mu      sync.Mutex
	pending map[string]bool
	timer   *time.Timer
}

// noteRoomChanged marks a room changed. The room module calls it under its
// lock, so it only notes the room and leaves the rest to a timer.
func (s *Server) noteRoomChanged(roomID string) {
	ev := &s.agentSubState.rooms
	ev.mu.Lock()
	defer ev.mu.Unlock()
	if ev.pending == nil {
		ev.pending = map[string]bool{}
	}
	ev.pending[roomID] = true
	if ev.timer == nil {
		ev.timer = time.AfterFunc(roomChangedDelay, s.flushRoomChanges)
	}
}

// flushRoomChanges tells every client each changed room as it is now. A
// client that shows the room fetches the new records with agent.room.delta.
func (s *Server) flushRoomChanges() {
	ev := &s.agentSubState.rooms
	ev.mu.Lock()
	ids := ev.pending
	ev.pending, ev.timer = nil, nil
	ev.mu.Unlock()
	sched := s.sched
	if sched == nil || sched.Room == nil {
		return
	}
	for id := range ids {
		r, ok := sched.Room.Room(id)
		if !ok {
			continue
		}
		s.mu.Lock()
		s.broadcastAllLocked("agent_room_changed", r)
		s.mu.Unlock()
	}
}

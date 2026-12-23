//go:build !ios && !android

package room

import (
	"context"
	"fmt"

	"kong/internal/agentproto"
)

// A Goal on a hive's lead (docs/specs/hive.md 4.11): the chat keeps working
// toward the goal once the hive has finished, until it holds.

// Goals is Kong's Goal module as rooms use it.
type Goals interface {
	// Prepare reads text as a goal's objective and budget flags. start puts
	// that goal on a session without starting a turn.
	Prepare(text string) (objective string, start func(ctx context.Context, sessionID string) error, err error)
	// Pause stops the session's goal, when it has an active one.
	Pause(ctx context.Context, sessionID string)
}

// HoldsGoal reports whether the session leads a room whose job is not done, so
// its goal cannot be called complete yet. A lead that split nothing does the
// job alone and may complete it.
func (m *Module) HoldsGoal(sessionID string) bool {
	if m.host != nil {
		if sess, _, ok := m.host.FindSession(sessionID); ok {
			if hive := roomElsewhere(&sess); hive != "" {
				return m.stateElsewhere(hive, sess).HoldsGoal
			}
		}
	}
	return m.ChatState("", sessionID).HoldsGoal
}

// wakeGoalLead wakes the lead of a finished room whose goal slept while the
// others worked. by is the member that finished it, whose own turn carries the
// goal on when it is the lead.
func (m *Module) wakeGoalLead(ctx context.Context, roomID, by string) {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil || m.host == nil || lr.state.lead() == by {
		m.mu.Unlock()
		return
	}
	lead, ok := lr.state.member(lr.state.lead())
	if !ok {
		m.mu.Unlock()
		return
	}
	member, computer, sessionID := lead.ID, lead.Computer, lead.SessionID
	why := "The hive finished with this conclusion:\n" + lr.state.conclusion + "\n\nYour goal is still active, so check the result against it. "
	if lr.state.open.Files == agentproto.RoomFilesOwn {
		why += fmt.Sprintf("The work is on the room branch: bring it into your copy with `git merge %s` first. ", lr.state.open.Branch)
	}
	why += "If something is missing, add it with room_task add or do it yourself. When the goal holds, call goal_complete."
	m.mu.Unlock()

	sess, ok := m.memberChat(computer, sessionID)
	if !ok || sess.Schedulers.Goal == nil || sess.Schedulers.Goal.Status != "active" {
		return
	}

	m.mu.Lock()
	var fx effects
	if lr := m.rooms[roomID]; lr != nil {
		fx, _ = m.wakeLocked(lr, member, why, agentproto.KongWake(agentproto.RoomWakeFinished, ""))
	}
	m.mu.Unlock()
	m.apply(ctx, fx)
}

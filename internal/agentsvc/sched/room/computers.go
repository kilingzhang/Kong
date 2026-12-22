//go:build !ios && !android

package room

import (
	"context"
	"fmt"
	"time"

	"kong/internal/agentproto"
)

// Computers tells the organizer about the user's computers
// (docs/specs/hive.md 4.9). A room lives on its project's computer; a member
// elsewhere is a session driven from here over Kong's network.
type Computers interface {
	// Resolve finds one of the user's computers by its name or id, and
	// reports local for this one.
	Resolve(ref string) (id, name string, local bool, err error)
	// Reachable reports whether Kong's network reaches the computer now.
	Reachable(id string) bool
	// CannotHold says why a computer cannot open the project's files, for
	// the caller to read; "" when it can.
	CannotHold(id string) string
	// Agents lists the agents installed on a computer, as it says itself.
	Agents(ctx context.Context, id string) ([]string, error)
	// Models lists what an agent offers on a computer, as it says itself.
	Models(ctx context.Context, id, agent string) ([]agentproto.ModelOption, error)
}

// awayFor is how long a member's computer may be out of reach before its
// tasks go back to the list and asks waiting on it fail.
const awayFor = 30 * time.Minute

// awayCheckEvery is how often the organizer looks at members on other
// computers while nothing else happens in their rooms.
const awayCheckEvery = time.Minute

// AskFailer is the part of Kong that fails the asks waiting on a session.
type AskFailer interface {
	FailAsksTo(sessionID, why string)
}

// awayLocked reports whether a member's computer is out of reach.
func (m *Module) awayLocked(mem agentproto.RoomMember) bool {
	return mem.Computer != "" && m.computers != nil && !m.computers.Reachable(mem.Computer)
}

// awayLongLocked follows members whose computers are out of reach. It
// returns the members away for 30 minutes whose tasks have not gone back
// yet; the records freeing their tasks are added to recs.
func (m *Module) awayLongLocked(lr *liveRoom) (gone []agentproto.RoomMember, recs []agentproto.RoomRecord) {
	now := m.now()
	for _, mem := range lr.state.members {
		if mem.Left {
			continue
		}
		if !m.awayLocked(mem) {
			delete(lr.awaySince, mem.ID)
			delete(lr.freed, mem.ID)
			continue
		}
		since, ok := lr.awaySince[mem.ID]
		if !ok {
			lr.awaySince[mem.ID] = now
			continue
		}
		if now.Sub(since) < awayFor || lr.freed[mem.ID] {
			continue
		}
		lr.freed[mem.ID] = true
		why := fmt.Sprintf("%s's computer has been out of reach for %d minutes", mem.Name, int(awayFor/time.Minute))
		recs = append(recs, m.freeRecords(lr, mem.ID, why)...)
		gone = append(gone, mem)
	}
	return gone, recs
}

// watchAway looks at rooms with members on other computers every minute, so
// a computer that stays away frees its member's tasks even when nothing else
// happens in the room.
func (m *Module) watchAway(ctx context.Context) {
	if m.computers == nil {
		return
	}
	t := time.NewTicker(awayCheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		for _, id := range m.roomsWithComputers() {
			m.organize(ctx, id, "")
		}
	}
}

func (m *Module) roomsWithComputers() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for id, lr := range m.rooms {
		for _, mem := range lr.state.members {
			if !mem.Left && mem.Computer != "" {
				out = append(out, id)
				break
			}
		}
	}
	return out
}

// lateResultLocked keeps a result from a member that no longer holds its
// task as a note on the task, not as its result (docs/specs/hive.md 4.9),
// and returns what to tell the member.
func (m *Module) lateResultLocked(lr *liveRoom, member string, c agentproto.RoomTaskChange) (string, bool) {
	mem, ok := lr.state.member(member)
	if !ok || c.Action != agentproto.RoomTaskFinish || c.Result == "" {
		return "", false
	}
	t, ok := lr.state.task(c.Task)
	if !ok || t.Holder == member && (t.State == agentproto.RoomTaskDoing || t.State == agentproto.RoomTaskAsking) {
		return "", false
	}
	note := fmt.Sprintf("A result from %s, who no longer held it: %s", mem.Name, agentproto.TruncateRunes(c.Result, 2000))
	if m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: t.ID, Action: agentproto.RoomTaskNote, Note: note}}) != nil {
		return "", false
	}
	where := "is free again"
	switch {
	case t.State == agentproto.RoomTaskDone:
		where = "is done already"
	case t.Holder != "":
		where = "moved to " + displayName(lr.state, t.Holder)
	}
	return fmt.Sprintf("Task %s %s meanwhile, so Kong kept your result as a note on it.", t.ID, where), true
}

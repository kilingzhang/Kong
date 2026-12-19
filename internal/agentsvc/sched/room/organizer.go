//go:build !ios && !android

package room

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// maxRounds is how many wakes a room goes without the person before it
// pauses and asks whether to go on (docs/specs/hive.md 4.8).
const maxRounds = 60

// passReply is the whole reply of a member a message to everybody was not for.
const passReply = "PASS"

// ErrNoRoom is returned for a room this computer does not have.
var ErrNoRoom = errors.New("room: no such room")

// effects are what the organizer does outside its lock: waking members and
// marking sessions as members.
type effects struct {
	wakes []wakeCall
	bind  []bindCall
}

type wakeCall struct {
	roomID, member, sessionID, prompt string
}

type bindCall struct {
	sessionID string
	binding   *agentproto.RoomBinding // nil clears it
	title     string                  // a new title for the session, when set
}

func (fx *effects) add(o effects) {
	fx.wakes = append(fx.wakes, o.wakes...)
	fx.bind = append(fx.bind, o.bind...)
}

func (m *Module) apply(ctx context.Context, fx effects) {
	if m.host == nil {
		return
	}
	for _, b := range fx.bind {
		binding, title := b.binding, b.title
		if _, err := m.host.UpdateSession(b.sessionID, func(s *agentproto.Session) {
			s.Schedulers.Room = binding.Clone()
			if title != "" {
				s.Title = title
			}
		}); err == nil {
			// Joining or leaving a room changes the session's tools.
			if gw := m.host.Gateway(); gw != nil {
				gw.NotifyToolsChanged(b.sessionID)
			}
		}
	}
	for _, w := range fx.wakes {
		if err := m.host.WakeSession(ctx, w.sessionID, w.prompt, nil, nil); err != nil {
			m.mu.Lock()
			if lr := m.rooms[w.roomID]; lr != nil {
				lr.queued[w.member] = false
			}
			m.mu.Unlock()
		}
	}
}

// commitLocked stores a batch of records and moves the room on.
func (m *Module) commitLocked(lr *liveRoom, recs ...agentproto.RoomRecord) error {
	at := m.now().UnixMilli()
	for i := range recs {
		if recs[i].AtMs == 0 {
			recs[i].AtMs = at
		}
	}
	next, _, err := Commit(m.db, lr.state, recs)
	if err != nil {
		return err
	}
	lr.state = next
	return nil
}

// wakeLocked wakes a member unless a wake is already on its way to it. Every
// wake counts toward the room's rounds; the round after the last one pauses
// the room for the person instead.
func (m *Module) wakeLocked(lr *liveRoom, member, why string) (effects, bool) {
	mem, ok := lr.state.member(member)
	if !ok || mem.Left || lr.queued[member] {
		return effects{}, false
	}
	if lr.rounds >= maxRounds {
		if !lr.state.paused && lr.state.phase != phaseFinished {
			_ = m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{
				On: true, By: agentproto.RoomAuthorKong, Why: fmt.Sprintf("%d rounds without you: say something to let the room go on", maxRounds),
			}})
		}
		return effects{}, false
	}
	lr.rounds++
	lr.queued[member] = true
	prompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:   agentproto.TurnItemSourceRoomWake,
		Status: agentproto.SubagentStatusCompleted,
		Title:  lr.state.open.Title,
		Detail: why,
		Ref:    lr.state.id,
		Body:   strings.ReplaceAll(why, "</kong_system_event>", ""),
	})
	return effects{wakes: []wakeCall{{roomID: lr.state.id, member: member, sessionID: mem.SessionID, prompt: prompt}}}, true
}

// memberStatus is what the organizer knows about a member's session.
type memberStatus struct{ busy, gone bool }

// statuses looks up every present member's session, outside the lock.
func (m *Module) statuses(roomID, resting string) map[string]memberStatus {
	m.mu.Lock()
	lr := m.rooms[roomID]
	var members []agentproto.RoomMember
	if lr != nil {
		for _, mem := range lr.state.members {
			if !mem.Left {
				members = append(members, mem)
			}
		}
	}
	m.mu.Unlock()
	out := map[string]memberStatus{}
	for _, mem := range members {
		if m.host == nil {
			continue
		}
		sess, _, ok := m.host.FindSession(mem.SessionID)
		if !ok {
			out[mem.ID] = memberStatus{gone: true}
			continue
		}
		busy := sess.Status == "running"
		if wh, ok := m.host.(agentsvc.SessionWorkHost); ok && wh.SessionHasActiveWork(mem.SessionID) {
			busy = true
		}
		if mem.ID == resting {
			busy = false
		}
		out[mem.ID] = memberStatus{busy: busy}
	}
	return out
}

// organize applies the organizer's rules to a room (docs/specs/hive.md 4.4).
// resting names a member whose turn has just ended, which counts as idle.
func (m *Module) organize(ctx context.Context, roomID, resting string) {
	st := m.statuses(roomID, resting)
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return
	}
	fx := m.organizeLocked(lr, st)
	m.mu.Unlock()
	m.apply(ctx, fx)
}

func (m *Module) organizeLocked(lr *liveRoom, st map[string]memberStatus) effects {
	var fx effects
	s := lr.state
	// A member whose session is gone leaves, giving its tasks back first.
	for _, mem := range s.members {
		if mem.Left || !st[mem.ID].gone {
			continue
		}
		recs := m.freeRecords(lr, mem.ID, mem.Name+"'s session is gone")
		recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMemberLeft, MemberLeft: &agentproto.RoomMemberLeft{Member: mem.ID, Why: "its session is gone"}})
		if s.phase == phaseReviewing && s.reviewer == mem.ID {
			continue // the review is handed on in a later group; keep the member until then
		}
		if m.commitLocked(lr, recs...) == nil {
			delete(m.bySession, mem.SessionID)
		}
		s = lr.state
	}
	if s.phase != phaseWorking || s.paused {
		return fx
	}
	idle := func(id string) bool { return !st[id].busy && !lr.queued[id] }
	anyBusy := false
	for _, mem := range s.members {
		if !mem.Left && !idle(mem.ID) {
			anyBusy = true
		}
	}
	// A member working on a task is not offered another. One waiting on the
	// person's answer is: it can do other work meanwhile.
	holding := map[string]bool{}
	for _, t := range s.tasks {
		if t.State == agentproto.RoomTaskDoing {
			holding[t.Holder] = true
		}
	}
	offered := map[string]bool{}
	for task, mem := range lr.offer {
		t, ok := s.task(task)
		if !ok || t.State != agentproto.RoomTaskOpen || !s.canWork(mem) {
			delete(lr.offer, task)
			continue
		}
		if idle(mem) {
			// Its turn ended without taking the task: it let it go by.
			delete(lr.offer, task)
			lr.pass(task, mem)
			continue
		}
		offered[mem] = true
	}
	// A member holding a task with no wake on its way (after a restart, or a
	// wake that could not be delivered) is reminded of it once.
	for _, t := range s.tasks {
		if t.State == agentproto.RoomTaskDoing && idle(t.Holder) && !lr.reminded[t.Holder] {
			if w, ok := m.wakeLocked(lr, t.Holder, fmt.Sprintf("You hold task %s: %s", t.ID, t.Title)); ok {
				lr.reminded[t.Holder] = true
				fx.add(w)
			}
		}
	}
	for i := range s.tasks {
		if lr.state.paused {
			break
		}
		t := &s.tasks[i]
		if t.State != agentproto.RoomTaskOpen || t.Waiting || !s.needsMet(t) {
			continue
		}
		if _, ok := s.overlapping(t); ok {
			continue
		}
		if _, ok := lr.offer[t.ID]; ok {
			continue
		}
		var pending, free []string
		for _, mem := range s.members {
			if !s.canWork(mem.ID) || (t.For != "" && t.For != mem.ID) || lr.passed[t.ID][mem.ID] {
				continue
			}
			pending = append(pending, mem.ID)
			// A member whose wake is on its way can take an offer with it:
			// its turn is told about the room when it starts.
			if !st[mem.ID].busy && !holding[mem.ID] && !offered[mem.ID] {
				free = append(free, mem.ID)
			}
		}
		if len(free) > 0 {
			mem := free[0]
			if lr.queued[mem] {
				lr.offer[t.ID] = mem
				offered[mem] = true
			} else if w, ok := m.wakeLocked(lr, mem, fmt.Sprintf("Task %s is free for you: %s", t.ID, t.Title)); ok {
				lr.offer[t.ID] = mem
				offered[mem] = true
				fx.add(w)
			}
			continue
		}
		if len(pending) > 0 || anyBusy {
			continue // somebody may still take it once free
		}
		if !lr.given[t.ID] {
			target := ""
			for _, mem := range s.members {
				if s.canWork(mem.ID) && !holding[mem.ID] && (t.For == "" || t.For == mem.ID) {
					target = mem.ID
					break
				}
			}
			if target == "" {
				continue
			}
			taskID, title := t.ID, t.Title
			if m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: taskID, Action: agentproto.RoomTaskGive, Member: target}}) != nil {
				continue
			}
			s = lr.state
			lr.given[taskID] = true
			holding[target] = true
			if w, ok := m.wakeLocked(lr, target, fmt.Sprintf("Nobody took task %s, so it is yours: %s", taskID, title)); ok {
				fx.add(w)
				anyBusy = true
			}
			continue
		}
		// Given out once and still nobody can do it: it waits for the person.
		if m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: t.ID, Action: agentproto.RoomTaskWait, Reason: "nobody in the room could do it"}}) == nil {
			s = lr.state
		}
	}
	return fx
}

func (lr *liveRoom) pass(task, member string) {
	if lr.passed[task] == nil {
		lr.passed[task] = map[string]bool{}
	}
	lr.passed[task][member] = true
}

// freeRecords gives back every task member holds.
func (m *Module) freeRecords(lr *liveRoom, member, why string) []agentproto.RoomRecord {
	var recs []agentproto.RoomRecord
	for _, id := range lr.state.holds(member) {
		recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: id, Action: agentproto.RoomTaskDrop, Reason: why}})
	}
	return recs
}

// OnSessionIdle runs when a member's turn has ended and rests: the reply to
// the person goes back to them, offers it let go by pass on, a task it still
// holds gets one reminder and is then freed, and a member that cannot go on
// gives its tasks back (docs/specs/hive.md 4.4).
func (m *Module) OnSessionIdle(ctx context.Context, s *agentproto.Session, outcome agentsvc.TurnOutcome) error {
	m.mu.Lock()
	lr, member, ok := m.memberForLocked(s)
	if !ok {
		m.mu.Unlock()
		return nil
	}
	fx := m.restLocked(lr, member, outcome)
	roomID := lr.state.id
	m.mu.Unlock()
	m.apply(ctx, fx)
	m.organize(ctx, roomID, member)
	return nil
}

func (m *Module) restLocked(lr *liveRoom, member string, outcome agentsvc.TurnOutcome) effects {
	var fx effects
	mem, ok := lr.state.member(member)
	if !ok || mem.Left || lr.state.phase == phaseEnded {
		return fx
	}
	name := mem.Name
	// A wake sent while the turn ran is still on its way, unless the person
	// stopped the member, which drops it.
	if !lr.inTurn[member] || outcome.Status == "interrupted" {
		lr.queued[member] = false
	}
	lr.inTurn[member] = false
	if lr.heard[member] {
		lr.heard[member] = false
		reply := strings.TrimSpace(firstNonEmpty(outcome.AssistantItemText, outcome.AssistantText))
		if reply != "" && !strings.EqualFold(reply, passReply) && outcome.Status == "completed" {
			_ = m.commitLocked(lr, agentproto.RoomRecord{Author: member, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: reply, To: agentproto.RoomAuthorPerson}})
		}
	}
	switch outcome.Status {
	case "interrupted":
		// Stopping any member pauses the whole room until the person speaks.
		if !lr.state.paused && lr.state.phase != phaseFinished {
			_ = m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: true, By: agentproto.RoomAuthorPerson, Why: "you stopped " + name}})
		}
		return fx
	case "failed":
		why := strings.TrimSpace(outcome.ErrorText)
		if why == "" {
			why = "its turn failed"
		}
		recs := m.freeRecords(lr, member, name+" cannot go on: "+agentproto.TruncateRunes(why, 200))
		if lr.state.phase == phaseReviewing && lr.state.reviewer == member {
			return fx
		}
		if mem.Trouble == "" {
			recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTrouble, Trouble: &agentproto.RoomTrouble{Member: member, Why: agentproto.TruncateRunes(why, 200)}})
		}
		if len(recs) > 0 {
			_ = m.commitLocked(lr, recs...)
		}
		// If the opener cannot go on before the job is split, the next member splits it.
		if len(lr.state.tasks) == 0 && lr.state.open.Mode == agentproto.RoomModeSplit {
			if next := lr.state.opener(); next != "" && next != member {
				if w, ok := m.wakeLocked(lr, next, "You split the job now: "+name+" cannot go on"); ok {
					fx.add(w)
				}
			}
		}
		return fx
	}
	held := false
	for _, t := range lr.state.tasks {
		if t.Holder == member && t.State == agentproto.RoomTaskDoing {
			held = true
		}
	}
	if !held {
		lr.reminded[member] = false
		return fx
	}
	if !lr.reminded[member] {
		lr.reminded[member] = true
		if w, ok := m.wakeLocked(lr, member, "You stopped while holding a task: finish it, or give it back with why"); ok {
			fx.add(w)
		}
		return fx
	}
	lr.reminded[member] = false
	if recs := m.freeRecords(lr, member, name+" stopped twice while holding it"); len(recs) > 0 {
		var kept []agentproto.RoomRecord
		for _, r := range recs {
			if t, ok := lr.state.task(r.Task.Task); ok && t.State == agentproto.RoomTaskDoing {
				kept = append(kept, r)
			}
		}
		if len(kept) > 0 {
			_ = m.commitLocked(lr, kept...)
		}
	}
	return fx
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

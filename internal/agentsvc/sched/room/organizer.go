//go:build !ios && !android

package room

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// maxRounds is how many wakes a room goes without the person before it
// pauses and asks whether to go on (docs/specs/hive.md 4.8).
const maxRounds = 60

// reviewReminder wakes a reviewer that stopped without finishing.
const reviewReminder = "You are reviewing the whole: finish with room_task done and your conclusion, or say in the room why you cannot"

// passReply is the whole reply of a member a message to everybody was not for.
const passReply = "PASS"

// ErrNoRoom is returned for a room this computer does not have.
var ErrNoRoom = errors.New("room: no such room")

// effects are what the organizer does outside its lock: waking members and
// marking sessions as members.
type effects struct {
	wakes   []newsCall
	bind    []newsCall
	refresh []refreshCall
	merges  []mergeCall
	fails   []failCall
	back    []backCall
}

// failCall fails the asks waiting on a session that cannot answer them.
type failCall struct{ sessionID, why string }

// refreshCall moves a member's copy up to the room branch before its wake.
type refreshCall struct{ roomID, member, sessionID, branch string }

// mergeCall brings a finished task's work into the room branch.
type mergeCall struct{ roomID, task string }

func (fx *effects) add(o effects) {
	fx.wakes = append(fx.wakes, o.wakes...)
	fx.bind = append(fx.bind, o.bind...)
	fx.refresh = append(fx.refresh, o.refresh...)
	fx.merges = append(fx.merges, o.merges...)
	fx.fails = append(fx.fails, o.fails...)
	fx.back = append(fx.back, o.back...)
}

func (m *Module) apply(ctx context.Context, fx effects) {
	if m.host == nil {
		return
	}
	// The records say these happen, though the call that led to them may be
	// cut off: its agent was stopped, or its computer went away.
	ctx = context.WithoutCancel(ctx)
	for _, b := range fx.bind {
		_ = m.tell(ctx, b)
	}
	if af, ok := m.host.(AskFailer); ok {
		for _, f := range fx.fails {
			af.FailAsksTo(f.sessionID, f.why)
		}
	}
	for _, rc := range fx.refresh {
		// A copy left behind is in the member's next brief.
		if note := m.refresh(ctx, rc); note != "" {
			m.mu.Lock()
			if lr := m.rooms[rc.roomID]; lr != nil {
				lr.behind[rc.member] = note
			}
			m.mu.Unlock()
		}
	}
	for _, b := range fx.back {
		m.goBack(ctx, b)
	}
	for _, mc := range fx.merges {
		if _, err := m.mergeTask(ctx, mc.roomID, mc.task, true); err == nil {
			defer m.organize(ctx, mc.roomID, "")
		}
	}
	for _, w := range fx.wakes {
		if err := m.tell(ctx, w); err != nil {
			m.mu.Lock()
			if lr := m.rooms[w.news.RoomID]; lr != nil {
				lr.queued[w.news.MemberID] = false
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
	if m.onChanged != nil {
		m.onChanged(next.id)
	}
	m.tellBotLocked(lr, recs)
	return nil
}

// wakeLocked wakes a member unless a wake is already on its way to it. Every
// wake counts toward the room's rounds; the round after the last one pauses
// the room for the person instead. why is what the member reads, note what
// its chat shows the person (docs/specs/hive.md 7.4).
func (m *Module) wakeLocked(lr *liveRoom, member, why string, note agentproto.RoomWakeNote) (effects, bool) {
	mem, ok := lr.state.member(member)
	if !ok || mem.Left || lr.queued[member] {
		return effects{}, false
	}
	if lr.rounds >= maxRounds {
		if !lr.state.paused && lr.state.phase != phaseFinished {
			_ = m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{
				On: true, By: agentproto.RoomAuthorKong, Why: agentproto.RoomWhyRounds.Text(strconv.Itoa(maxRounds)),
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
		Detail: note.Detail(),
		Ref:    lr.state.id,
		Body:   strings.ReplaceAll(why, "</kong_system_event>", ""),
	})
	wake := newsTo(lr.state.id, *mem)
	wake.news.Wake = prompt
	return effects{wakes: []newsCall{wake}}, true
}

// memberStatus is what the organizer knows about a member's session.
type memberStatus struct{ busy, gone bool }

// statuses looks up every present member's session, outside the lock.
func (m *Module) statuses(roomID, resting string) map[string]memberStatus {
	m.mu.Lock()
	lr := m.rooms[roomID]
	var members []agentproto.RoomMember
	known := map[string]memberStatus{}
	unsure := map[string]bool{}
	if lr != nil {
		for _, mem := range lr.state.members {
			if !mem.Left {
				members = append(members, mem)
				known[mem.ID] = memberStatus{busy: lr.inTurn[mem.ID], gone: lr.gone[mem.ID]}
				unsure[mem.ID] = lr.unsure[mem.ID]
			}
		}
	}
	m.mu.Unlock()
	out := map[string]memberStatus{}
	for _, mem := range members {
		if m.host == nil {
			continue
		}
		st := known[mem.ID]
		if m.chatAt(mem.Computer, mem.SessionID) != "" {
			// Its turns are asked for and reported here.
			st.busy = st.busy || unsure[mem.ID] && m.mayWork(mem)
		} else if sess, _, ok := m.host.FindSession(mem.SessionID); ok {
			st = memberStatus{busy: m.working(sess)}
		} else {
			st = memberStatus{gone: true}
		}
		if mem.ID == resting {
			st.busy = false
		}
		out[mem.ID] = st
	}
	return out
}

// working says whether a chat here is in a turn, or has work that goes on.
func (m *Module) working(sess agentproto.Session) bool {
	wh, ok := m.host.(agentsvc.SessionWorkHost)
	return sess.Status == "running" || ok && wh.SessionHasActiveWork(sess.ID)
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

// leaveLocked lets members go that cannot go on: a member whose session is
// gone leaves, and one whose computer stays out of reach gives its work back.
func (m *Module) leaveLocked(lr *liveRoom, st map[string]memberStatus) effects {
	var fx effects
	s := lr.state
	// A member whose session is gone leaves, giving its tasks and its review
	// to the others first.
	for _, mem := range s.members {
		if mem.Left || !st[mem.ID].gone {
			continue
		}
		if s.phase == phaseReviewing && s.reviewer == mem.ID {
			fx.add(m.startReviewLocked(lr, mem.ID, agentproto.RoomWhySessionGone.Text()))
			if lr.state.reviewer == mem.ID {
				continue // nobody took the review over; the member stays until somebody does
			}
		}
		recs := m.freeRecords(lr, mem.ID, agentproto.RoomWhySessionGoneOf.Text(mem.Name))
		recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMemberLeft, MemberLeft: &agentproto.RoomMemberLeft{Member: mem.ID, Why: agentproto.RoomWhySessionGone.Text()}})
		if m.commitLocked(lr, recs...) == nil {
			delete(m.bySession, mem.SessionID)
		}
		s = lr.state
	}
	// A member whose computer stays out of reach gives its tasks and its
	// review back, and the asks waiting on it fail (docs/specs/hive.md 4.9).
	gone, recs := m.awayLongLocked(lr)
	if len(recs) > 0 {
		_ = m.commitLocked(lr, recs...)
	}
	for _, mem := range gone {
		why := agentproto.RoomWhyComputerAway.Text(mem.Name)
		fx.fails = append(fx.fails, failCall{sessionID: mem.SessionID, why: why})
		if lr.state.phase == phaseReviewing && lr.state.reviewer == mem.ID {
			fx.add(m.startReviewLocked(lr, mem.ID, why))
		}
	}
	return fx
}

func (m *Module) organizeLocked(lr *liveRoom, st map[string]memberStatus) effects {
	fx := m.leaveLocked(lr, st)
	s := lr.state
	if s.paused {
		return fx
	}
	if s.phase == phaseReviewing {
		// A reviewer with no wake on its way (after a restart, or once the
		// person let a paused room go on) is reminded of the review once.
		if r := s.reviewer; !st[r].busy && !lr.queued[r] && !lr.reminded[r] {
			if w, ok := m.wakeLocked(lr, r, reviewReminder, agentproto.KongWake(agentproto.RoomWakeReviewReminder, "")); ok {
				lr.reminded[r] = true
				fx.add(w)
			}
		}
		return fx
	}
	if s.phase != phaseWorking {
		return fx
	}
	away := func(id string) bool {
		mem, ok := s.member(id)
		return ok && m.awayLocked(*mem)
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
			if w, ok := m.wakeLocked(lr, t.Holder, fmt.Sprintf("You hold task %s: %s", t.ID, t.Title), agentproto.KongWake(agentproto.RoomWakeTaskHeld, t.Title)); ok {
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
			if !s.canWork(mem.ID) || away(mem.ID) || (t.For != "" && t.For != mem.ID) || lr.passed[t.ID][mem.ID] {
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
			} else if w, ok := m.wakeLocked(lr, mem, fmt.Sprintf("Task %s is free for you: %s", t.ID, t.Title), agentproto.KongWake(agentproto.RoomWakeTaskFree, t.Title)); ok {
				if rc := refreshFor(lr, mem); rc.sessionID != "" {
					w.refresh = append(w.refresh, rc)
				}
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
				if s.canWork(mem.ID) && !away(mem.ID) && !holding[mem.ID] && (t.For == "" || t.For == mem.ID) {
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
			m.holdLocked(lr, target, taskID)
			if rc := refreshFor(lr, target); rc.sessionID != "" {
				fx.refresh = append(fx.refresh, rc)
			}
			if w, ok := m.wakeLocked(lr, target, fmt.Sprintf("Nobody took task %s, so it is yours: %s", taskID, title), agentproto.KongWake(agentproto.RoomWakeTaskYours, title)); ok {
				fx.add(w)
				anyBusy = true
			}
			continue
		}
		// Given out once and still nobody can do it: it waits for the person.
		if m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: t.ID, Action: agentproto.RoomTaskWait, Reason: agentproto.RoomWhyNobodyCould.Text()}}) == nil {
			s = lr.state
		}
	}
	// Finished work not merged yet (after a restart, or once the person let
	// the room go on after a failed merge) is merged now.
	if s.open.Files == agentproto.RoomFilesOwn {
		for _, t := range s.tasks {
			if t.State == agentproto.RoomTaskDone && !t.Merged && !lr.merging[t.ID] {
				fx.merges = append(fx.merges, mergeCall{roomID: s.id, task: t.ID})
			}
		}
	}
	if reviewDueLocked(lr) {
		fx.add(m.startReviewLocked(lr, "", ""))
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
// the person goes back to them, what Kong saw the turn do is recorded on its
// tasks, offers it let go by pass on, a task it still holds gets one
// reminder and is then freed, and a member that cannot go on gives its
// tasks back (docs/specs/hive.md 4.4, 4.6).
func (m *Module) OnSessionIdle(ctx context.Context, s *agentproto.Session, outcome agentsvc.TurnOutcome) error {
	if s == nil {
		return nil
	}
	root := s.WorktreePath
	if root == "" && m.host != nil {
		if _, proj, ok := m.host.FindSession(s.ID); ok {
			root = proj.OwnRoot()
		}
	}
	hive := roomElsewhere(s)
	switch {
	case hive == "":
		m.turnEnded(ctx, s.ID, "", turnEnd(root, outcome))
	case outcome.ProjectAway():
		m.reportLost(hive, s)
	default:
		m.reportTurn(hive, s, turnEnd(root, outcome))
	}
	return nil
}

// turnEnded goes on with a room once the turn of a member has ended. from is
// the computer the member's chat is on, "" for this one.
func (m *Module) turnEnded(ctx context.Context, sessionID, from string, end agentproto.RoomTurnEnd) {
	m.mu.Lock()
	lr, member, ok := m.seatLocked(sessionID, from)
	if !ok {
		m.mu.Unlock()
		return
	}
	if !lr.inTurn[member] && end.Heard {
		lr.heard[member] = true // this computer restarted since the turn began
	}
	delete(lr.unsure, member)
	delete(lr.cutOff, member)
	fx := m.restLocked(lr, member, end)
	roomID := lr.state.id
	m.mu.Unlock()
	m.apply(ctx, fx)
	m.organize(ctx, roomID, member)
	if m.onRested != nil {
		m.onRested(roomID, sessionID, end)
	}
}

func (m *Module) restLocked(lr *liveRoom, member string, end agentproto.RoomTurnEnd) effects {
	var fx effects
	mem, ok := lr.state.member(member)
	if !ok || mem.Left || lr.state.phase == phaseEnded {
		return fx
	}
	name := mem.Name
	// A wake sent while the turn ran is still on its way, unless the person
	// stopped the member, which drops it.
	if !lr.inTurn[member] || end.Status == "interrupted" {
		lr.queued[member] = false
	}
	lr.inTurn[member] = false
	replied := lr.heard[member]
	if lr.heard[member] {
		lr.heard[member] = false
		if end.Reply != "" && !strings.EqualFold(end.Reply, passReply) && end.Status == "completed" {
			_ = m.commitLocked(lr, agentproto.RoomRecord{Author: member, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: end.Reply, To: agentproto.RoomAuthorPerson}})
		}
	}
	fx.add(m.evidenceLocked(lr, member, end))
	switch end.Status {
	case "completed":
		m.goesOnLocked(lr, member)
	case "interrupted":
		// Stopping any member pauses the whole room until the person speaks.
		lr.joining[member] = false
		if !lr.state.paused && lr.state.phase != phaseFinished {
			_ = m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: true, By: agentproto.RoomAuthorPerson, Why: agentproto.RoomWhyYouStopped.Text(name)}})
		}
		return fx
	case "failed":
		lr.joining[member] = false
		why := end.Error
		if why == "" {
			why = agentproto.RoomWhyTurnFailed.Text()
		}
		why = agentproto.TruncateRunes(why, 200)
		if lr.state.phase == phaseReviewing && lr.state.reviewer == member {
			fx.add(m.startReviewLocked(lr, member, agentproto.RoomWhyCannotGoOn.Text(name, why)))
		}
		recs := m.freeRecords(lr, member, agentproto.RoomWhyCannotGoOn.Text(name, why))
		if mem.Trouble == "" && !(lr.state.phase == phaseReviewing && lr.state.reviewer == member) {
			recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTrouble, Trouble: &agentproto.RoomTrouble{Member: member, Why: why}})
		}
		if len(recs) > 0 {
			_ = m.commitLocked(lr, recs...)
		}
		// If the opener cannot go on before the job is split, the next member splits it.
		if len(lr.state.tasks) == 0 && lr.state.open.Mode == agentproto.RoomModeSplit {
			if next := lr.state.opener(); next != "" && next != member {
				if w, ok := m.wakeLocked(lr, next, "You split the job now: "+name+" cannot go on", agentproto.KongWake(agentproto.RoomWakeSplitNow, name)); ok {
					fx.add(w)
				}
			}
		}
		return fx
	}
	// This turn opened the room without its tools; the next one has them,
	// and with own copies runs in the member's copy.
	if lr.joining[member] {
		lr.joining[member] = false
		if !lr.state.paused && lr.state.phase == phaseWorking {
			why := "The room is open and its tools are yours now: go on with the room"
			if lr.state.open.Files == agentproto.RoomFilesOwn {
				why = "The room is open, its tools are yours now, and you work in your own copy: go on with the room"
			}
			if w, ok := m.wakeLocked(lr, member, why, agentproto.KongWake(agentproto.RoomWakeToolsReady, "")); ok {
				fx.add(w)
			}
		}
		return fx
	}
	if lr.state.phase == phaseReviewing && lr.state.reviewer == member {
		if lr.queued[member] {
			// The review came while this turn ran; the wake on its way
			// starts the review, so this turn did not stop on it.
			return fx
		}
		if !lr.reminded[member] {
			lr.reminded[member] = true
			if !lr.state.paused {
				if w, ok := m.wakeLocked(lr, member, reviewReminder, agentproto.KongWake(agentproto.RoomWakeReviewReminder, "")); ok {
					fx.add(w)
				}
			}
			return fx
		}
		lr.reminded[member] = false
		fx.add(m.startReviewLocked(lr, member, name+" stopped twice without finishing it"))
		return fx
	}
	held := false
	for _, t := range lr.state.tasks {
		if t.Holder == member && t.State == agentproto.RoomTaskDoing {
			held = true
		}
	}
	if !held {
		if !replied && m.standsStillLocked(lr) {
			return m.nudgeLocked(lr, member, name)
		}
		lr.reminded[member] = false
		return fx
	}
	if !lr.reminded[member] {
		lr.reminded[member] = true
		if w, ok := m.wakeLocked(lr, member, "You stopped while holding a task: finish it, or give it back with why", agentproto.KongWake(agentproto.RoomWakeTaskStopped, "")); ok {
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

// goesOnLocked records that a member that was stuck has worked again, unless
// it is kept from work for want of its own copy, which a turn does not mend.
func (m *Module) goesOnLocked(lr *liveRoom, member string) {
	mem, ok := lr.state.member(member)
	if !ok || mem.Stuck == "" {
		return
	}
	if why, _ := agentproto.ParseRoomWhy(mem.Trouble); why == agentproto.RoomWhyNoCopy {
		return
	}
	_ = m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTrouble, Trouble: &agentproto.RoomTrouble{Member: member, Clear: true}})
}

// standsStillLocked reports whether a room that splits its work has nothing
// to move it on: no task on the list, nobody working or about to, and no
// word from a member since the last thing Kong or the person did.
func (m *Module) standsStillLocked(lr *liveRoom) bool {
	s := lr.state
	if s.phase != phaseWorking || s.paused || len(s.tasks) > 0 {
		return false
	}
	if _, byMember := s.member(s.lastAuthor); byMember {
		return false
	}
	for _, mem := range s.members {
		if !mem.Left && (lr.inTurn[mem.ID] || lr.queued[mem.ID]) {
			return false
		}
	}
	return true
}

// nudgeLocked reminds a member that stopped with the room standing still
// once; the second time, Kong pauses the room for the person, so it never
// shows Working with nothing going on.
func (m *Module) nudgeLocked(lr *liveRoom, member, name string) effects {
	if !lr.reminded[member] {
		lr.reminded[member] = true
		if w, ok := m.wakeLocked(lr, member, standStillReminder, agentproto.KongWake(agentproto.RoomWakeStandStill, "")); ok {
			return w
		}
		return effects{}
	}
	lr.reminded[member] = false
	_ = m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{
		On: true, By: agentproto.RoomAuthorKong, Why: agentproto.RoomWhyIdle.Text(name),
	}})
	return effects{}
}

// standStillReminder wakes a member that stopped while the room has no tasks
// and nobody works.
const standStillReminder = "You stopped, but the room has nothing on its list and nobody is working. " +
	"If the job splits, put its parts on the list with room_task and take one. " +
	"If you did it alone, say what you found in the room, and finish the room with room_task done and your conclusion " +
	"(or have another member look it over first)."

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func sameBinding(a, b *agentproto.RoomBinding) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

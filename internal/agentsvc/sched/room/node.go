//go:build !ios && !android

package room

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// A node of a Workflow run that a hive does (docs/specs/workflows.md 3.3). The
// chat Kong started for the node leads the hive and is its home; the Workflow
// engine opens it, brings its work in, and ends it. For the hive it is a room
// like any other.

// NodeOpen is the hive a node of a run asks for.
type NodeOpen struct {
	// Lead is the chat of the node.
	Lead  string
	Title string
	Goal  string
	// With are the members beside the lead.
	With []With
	// Name is what the lead is called, and NamesFrom what the names of all
	// are picked from.
	Name, NamesFrom string
	// Files is how the members share files; what the project allows when empty.
	Files string
	// After is the hive that did the node before under the same lead. Its
	// members take their places again where they still fit, so they know the
	// work.
	After string
}

// OpenForNode opens a hive around the chat of a node and wakes that chat.
func (m *Module) OpenForNode(ctx context.Context, in NodeOpen) (agentproto.Room, error) {
	if m.host == nil || m.startMember == nil {
		return agentproto.Room{}, errors.New("hives are not available here")
	}
	lead, ok := m.chatOnProjectHere(in.Lead)
	if !ok {
		return agentproto.Room{}, fmt.Errorf("no session %s", in.Lead)
	}
	sel := lead.EffectiveUserSelection()
	members := []MemberSpec{{SessionID: lead.ID, Name: in.Name, Agent: agentproto.EngineForProfile(sel), Model: sel.Model, Computer: lead.Computer, ComputerName: lead.ComputerName}}
	before, _ := m.Room(in.After)
	if before.Home != lead.ID {
		before = agentproto.Room{}
	}
	var start []With // members who need a chat, and where they go
	var at []int
	for i, w := range in.With {
		if again, ok := m.sitsAgain(before, i+1, w); ok {
			members = append(members, again)
			continue
		}
		start, at = append(start, w), append(at, len(members))
		members = append(members, MemberSpec{})
	}
	started, err := m.startMembers(ctx, lead, start, in.Title)
	if err != nil {
		return agentproto.Room{}, err
	}
	for i, spec := range started {
		members[at[i]] = spec
	}
	return m.Open(ctx, OpenOptions{
		ProjectID: lead.ProjectID,
		Title:     in.Title,
		Goal:      in.Goal,
		Files:     in.Files,
		Members:   members,
		By:        agentproto.RoomAuthorKong,
		From:      lead.ID,
		NamesFrom: in.NamesFrom,
	})
}

// sitsAgain is the member of an earlier hive that had the same name, or without
// one was at place i, when it is
// what is asked for there now and its chat is still free to come.
func (m *Module) sitsAgain(before agentproto.Room, i int, w With) (MemberSpec, bool) {
	if w.Name != "" {
		i = slices.IndexFunc(before.Members, func(m agentproto.RoomMember) bool { return strings.EqualFold(m.Name, w.Name) })
	}
	if i < 0 || i >= len(before.Members) {
		return MemberSpec{}, false
	}
	mem := before.Members[i]
	computer := "" // the one of the project
	if m.computers != nil {
		id, _, local, err := m.computers.Resolve(strings.TrimSpace(w.Computer))
		if err != nil {
			return MemberSpec{}, false
		}
		if !local {
			computer = id
		}
	}
	switch {
	case mem.SessionID == "",
		w.Agent != "" && !strings.EqualFold(agentproto.NormalizeEngine(w.Agent), mem.Agent),
		w.Model != "" && w.Model != mem.Model,
		!strings.EqualFold(computer, mem.Computer):
		return MemberSpec{}, false
	}
	if _, _, taken := m.RoomOf(mem.SessionID); taken {
		return MemberSpec{}, false
	}
	if at := m.chatAt(mem.Computer, mem.SessionID); at != "" {
		if m.computers == nil || !m.computers.Reachable(at) {
			return MemberSpec{}, false
		}
	} else if sess, _, ok := m.host.FindSession(mem.SessionID); !ok || sess.ArchivedAt != nil {
		return MemberSpec{}, false
	}
	return MemberSpec{
		SessionID: mem.SessionID, Name: cmp.Or(w.Name, mem.Name), Agent: mem.Agent, Model: mem.Model,
		Computer: mem.Computer, ComputerName: mem.ComputerName, Retitle: true,
	}, true
}

// AtRest reports whether no member of a room is in a turn or about to be.
func (m *Module) AtRest(roomID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	lr := m.rooms[roomID]
	if lr == nil {
		return true
	}
	for _, mem := range lr.state.members {
		if !mem.Left && (lr.inTurn[mem.ID] || lr.queued[mem.ID]) {
			return false
		}
	}
	return true
}

// Halt pauses a room and stops the turns its members are in, because the run
// it works for was paused. A room that has finished is left to rest.
func (m *Module) Halt(ctx context.Context, roomID string) error {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return ErrNoRoom
	}
	if lr.state.phase == phaseFinished {
		m.mu.Unlock()
		return nil
	}
	if !lr.state.paused {
		if err := m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{
			On: true, By: agentproto.RoomAuthorKong, Why: agentproto.RoomWhyRunPaused.Text(),
		}}); err != nil {
			m.mu.Unlock()
			return err
		}
	}
	var fx effects
	for _, mem := range lr.state.members {
		if mem.Left || !lr.inTurn[mem.ID] && !lr.queued[mem.ID] {
			continue
		}
		stop := newsTo(roomID, mem)
		stop.news.Stop = true
		fx.bind = append(fx.bind, stop)
	}
	m.mu.Unlock()
	m.apply(ctx, fx)
	return nil
}

// WaitsForPerson says in a line what a room that is not over waits for the
// person to say or do, or "".
func WaitsForPerson(r agentproto.Room, resting bool) string {
	name := func(id string) string {
		for _, mem := range r.Members {
			if mem.ID == id {
				return mem.Name
			}
		}
		return "A member"
	}
	if r.State == agentproto.RoomStatePaused {
		return cmp.Or(r.PausedWhy, agentproto.RoomWhyPaused.Text())
	}
	for _, t := range r.Tasks {
		if t.State == agentproto.RoomTaskAsking {
			return agentproto.RoomWhyAsks.Text(name(t.Holder), t.Question)
		}
	}
	if !resting {
		return ""
	}
	for _, t := range r.Tasks {
		if t.Waiting && t.State == agentproto.RoomTaskOpen {
			return agentproto.RoomWhyTaskWaits.Text(t.Title, cmp.Or(t.Reason, agentproto.RoomWhyNobodyCould.Text()))
		}
	}
	if r.AskedBy != "" {
		return agentproto.RoomWhyAnswer.Text(name(r.AskedBy))
	}
	return ""
}

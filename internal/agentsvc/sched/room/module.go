//go:build !ios && !android

package room

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongdb"
)

// ModuleID is the room scheduler module's id.
const ModuleID = "room"

var (
	_ agentsvc.SchedulerModule       = (*Module)(nil)
	_ agentsvc.IdleObserver          = (*Module)(nil)
	_ agentsvc.SwarmPendingInspector = (*Module)(nil)
)

// Options tunes a Module.
type Options struct {
	// DB is kong.db; Start opens the host's when it is nil.
	DB  *kongdb.DB
	Now func() time.Time
	// StartMember starts the sessions of members Kong adds; without it,
	// room_open and room_invite are not available.
	StartMember MemberStarter
}

// Module is the organizer: it keeps every room on this computer moving,
// wakes members, and never calls a model (docs/specs/hive.md 4.4).
type Module struct {
	host        agentsvc.SchedulerHost
	db          *kongdb.DB
	now         func() time.Time
	startMember MemberStarter

	mu        sync.Mutex
	rooms     map[string]*liveRoom
	bySession map[string]memberRef
	ids       uint64
}

type memberRef struct{ room, member string }

// liveRoom is a room and what the organizer keeps about it in memory.
type liveRoom struct {
	state *State
	reads map[string]int64 // how far each member has read
	// queued marks members a room wake is on its way to; inTurn, members
	// whose turn has started and not settled.
	queued map[string]bool
	inTurn map[string]bool
	// toHear marks members the person spoke to whose turns have not seen it
	// yet; heard, members whose turn now has: its reply goes to the person.
	toHear map[string]bool
	heard  map[string]bool
	// offer is the member each free task is offered to now; passed lists the
	// members that let it go by; given marks tasks Kong gave out once.
	offer    map[string]string
	passed   map[string]map[string]bool
	given    map[string]bool
	reminded map[string]bool        // members reminded once about the task they hold
	rounds   int                    // wakes since the person last spoke
	said     map[string][]time.Time // when each member last said things, for its rate
}

func newLiveRoom(s *State, reads map[string]int64) *liveRoom {
	if reads == nil {
		reads = map[string]int64{}
	}
	return &liveRoom{
		state:    s,
		reads:    reads,
		queued:   map[string]bool{},
		inTurn:   map[string]bool{},
		toHear:   map[string]bool{},
		heard:    map[string]bool{},
		offer:    map[string]string{},
		passed:   map[string]map[string]bool{},
		given:    map[string]bool{},
		reminded: map[string]bool{},
		said:     map[string][]time.Time{},
	}
}

// New returns the organizer for host.
func New(host agentsvc.SchedulerHost, opts ...Options) *Module {
	m := &Module{host: host, now: time.Now, rooms: map[string]*liveRoom{}, bySession: map[string]memberRef{}}
	for _, o := range opts {
		if o.DB != nil {
			m.db = o.DB
		}
		if o.Now != nil {
			m.now = o.Now
		}
		if o.StartMember != nil {
			m.startMember = o.StartMember
		}
	}
	return m
}

// ID returns "room".
func (m *Module) ID() string { return ModuleID }

// Order returns agentsvc.OrderRoom.
func (m *Module) Order() int { return agentsvc.OrderRoom }

// Start loads every room that is not over from kong.db, so rooms survive a
// restart (docs/specs/hive.md 4.10). A member whose task the restart left
// hanging is reminded of it once.
func (m *Module) Start(ctx context.Context) error {
	if m.db == nil {
		if m.host == nil || strings.TrimSpace(m.host.StateDir()) == "" {
			return errors.New("room: no state directory")
		}
		db, err := kongdb.OpenStateDir(m.host.StateDir())
		if err != nil {
			return err
		}
		m.db = db
	}
	rows, err := m.db.ListRooms()
	if err != nil {
		return err
	}
	var loaded []string
	for _, row := range rows {
		if row.State == agentproto.RoomStateEnded {
			continue
		}
		s, err := Load(m.db, row.ID)
		if err != nil {
			continue
		}
		reads, err := m.db.LoadRoomReads(row.ID)
		if err != nil {
			continue
		}
		m.mu.Lock()
		m.rooms[row.ID] = newLiveRoom(s, reads)
		m.indexLocked(m.rooms[row.ID])
		m.mu.Unlock()
		loaded = append(loaded, row.ID)
	}
	for _, id := range loaded {
		m.restore(ctx, id)
	}
	return nil
}

// restore binds a loaded room's members to their sessions again and reminds
// members whose task a restart interrupted.
func (m *Module) restore(ctx context.Context, roomID string) {
	var fx effects
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return
	}
	for _, mem := range lr.state.members {
		if mem.Left {
			continue
		}
		fx.bind = append(fx.bind, bindCall{sessionID: mem.SessionID, binding: &agentproto.RoomBinding{RoomID: roomID, MemberID: mem.ID}})
	}
	m.mu.Unlock()
	m.apply(ctx, fx)
	m.organize(ctx, roomID, "")
}

func (m *Module) indexLocked(lr *liveRoom) {
	for _, mem := range lr.state.members {
		if mem.Left {
			delete(m.bySession, mem.SessionID)
			continue
		}
		m.bySession[mem.SessionID] = memberRef{room: lr.state.id, member: mem.ID}
	}
}

// memberFor returns the live room and member a session is, if any.
func (m *Module) memberForLocked(s *agentproto.Session) (*liveRoom, string, bool) {
	if s == nil {
		return nil, "", false
	}
	ref, ok := m.bySession[s.ID]
	if !ok {
		return nil, "", false
	}
	lr := m.rooms[ref.room]
	if lr == nil {
		return nil, "", false
	}
	return lr, ref.member, true
}

// BeforeTurnStart gives a member's turn the room as it is now: its task, the
// tasks it may take, and what is new since it last looked. Built here, when
// the turn starts, it is never stale (docs/specs/hive.md 4.3).
func (m *Module) BeforeTurnStart(ctx context.Context, s *agentproto.Session, plan *agentsvc.TurnPlan) error {
	// All under the lock, as every commit is: a record stored while the turn
	// starts is either in this brief or wakes the member again.
	m.mu.Lock()
	lr, member, ok := m.memberForLocked(s)
	if !ok {
		m.mu.Unlock()
		return nil
	}
	roomID := lr.state.id
	lr.queued[member] = false
	lr.inTurn[member] = true
	lr.heard[member] = lr.toHear[member]
	lr.toHear[member] = false
	heard := lr.heard[member]
	var unread []agentproto.RoomRecord
	if rows, err := m.db.LoadRoomRecords(roomID, lr.reads[member], 0); err == nil {
		for _, row := range rows {
			if rec, err := DecodeRecord(row); err == nil {
				unread = append(unread, rec)
			}
		}
	}
	text, readTo := brief(lr, member, unread)
	var save map[string]int64
	if readTo > lr.reads[member] {
		lr.reads[member] = readTo
		save = map[string]int64{member: readTo}
	}
	m.mu.Unlock()
	if save != nil {
		_ = m.db.SaveRoomReads(roomID, save)
	}
	// The person spoke: what the member asks now belongs to a new request.
	if r, ok := m.host.(interface{ RenewAsks(string) }); ok && heard {
		r.RenewAsks(s.ID)
	}
	if plan != nil && text != "" {
		plan.UserTurnContext = append(plan.UserTurnContext, text)
	}
	return nil
}

// OnApprovalRequest lets every request through: a room never approves anything for the person.
func (m *Module) OnApprovalRequest(context.Context, *agentproto.Session, agentsvc.ApprovalRequest) (agentsvc.ApprovalDecision, error) {
	return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
}

// OnStepObserved does nothing yet; checks are recorded from steps in a later group.
func (m *Module) OnStepObserved(context.Context, *agentproto.Session, agentsvc.StepEvent) error {
	return nil
}

// OnTurnSettled lets the turn rest; the organizer acts once it does (OnSessionIdle).
func (m *Module) OnTurnSettled(context.Context, *agentproto.Session, agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
	return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
}

// HasPendingWork reports whether the room s is in still has work, so a Goal
// running in s sleeps until the room is done (docs/specs/hive.md 4.11).
func (m *Module) HasPendingWork(s *agentproto.Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	lr, _, ok := m.memberForLocked(s)
	if !ok {
		return false
	}
	phase := lr.state.phase
	return phase == phaseWorking || phase == phaseReviewing
}

// Room returns a room as it is now.
func (m *Module) Room(id string) (agentproto.Room, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lr := m.rooms[id]
	if lr == nil {
		return agentproto.Room{}, false
	}
	return lr.state.View(), true
}

// RoomOf returns the room a session is a member of and its member id.
func (m *Module) RoomOf(sessionID string) (roomID, memberID string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ref, ok := m.bySession[sessionID]
	return ref.room, ref.member, ok
}

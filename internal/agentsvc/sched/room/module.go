//go:build !ios && !android

package room

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
	_ agentsvc.SchedulerModule      = (*Module)(nil)
	_ agentsvc.IdleObserver         = (*Module)(nil)
	_ agentsvc.PendingWorkInspector = (*Module)(nil)
)

// Options tunes a Module.
type Options struct {
	// DB is kong.db; Start opens the host's when it is nil.
	DB  *kongdb.DB
	Now func() time.Time
	// StartMember starts the sessions of members Kong adds; without it,
	// room_open and room_invite are not available.
	StartMember MemberStarter
	// Copies gives members their own copies; without it, members share the
	// project folder.
	Copies Copies
	// Computers says which of the user's computers are in reach; without
	// it, every member runs on the project's computer.
	Computers Computers
	// Link reaches the user's other computers; without it, every chat is here.
	Link Link
	// OnChanged hears every room whose records grew. It is called with the
	// module's lock held, so it must not block or call back into the module.
	OnChanged func(roomID string)
	// OnRested hears how the turn of a member's chat ended, once the room has
	// done what follows from it. No lock is held.
	OnRested func(roomID, sessionID string, end agentproto.RoomTurnEnd)
	// TellBot tells the bot that opened a room, on the computer host or on
	// this one, what is for the person and that the room ended. It is called
	// with the module's lock held, so it must not block or call back into the
	// module.
	TellBot func(host string, news agentproto.RoomBotNews)
	// Goals runs a Goal on a room's lead; without it, a room cannot be
	// opened with one (docs/specs/hive.md 4.11).
	Goals Goals
	// IssueOf is the person's task that the chat a room lives in works on, or
	// nil. It is called with the module's lock held, so it must not wait.
	IssueOf func(home string) *agentproto.IssueRef
}

// Module is the organizer: it keeps every room on this computer moving,
// wakes members, and never calls a model (docs/specs/hive.md 4.4).
type Module struct {
	host        agentsvc.SchedulerHost
	db          *kongdb.DB
	now         func() time.Time
	startMember MemberStarter
	copies      Copies
	computers   Computers
	link        Link
	goals       Goals
	issueOf     func(home string) *agentproto.IssueRef
	onChanged   func(roomID string)
	onRested    func(roomID, sessionID string, end agentproto.RoomTurnEnd)
	tellBot     func(host string, news agentproto.RoomBotNews)

	mu        sync.Mutex
	rooms     map[string]*liveRoom
	bySession map[string]memberRef
	// ended keeps how each ended room looked at its end. An ended room is
	// no longer organized, but the person still sees it whole: its members,
	// and the Bot that opened it, which keeps it out of the sidebar.
	ended map[string]agentproto.Room
	ids   uint64
	// started says the rooms are loaded, so other computers can speak of them.
	started bool
	// stopped is closed when Kong stops.
	stopped <-chan struct{}
	// turns are the running turns of chats here whose rooms are elsewhere.
	turns map[string]*awayTurn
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
	// joining marks a member whose own turn opened the room. That turn has
	// none of the room's tools, which an agent gets only when a turn starts,
	// and with own copies it still runs where it started; Kong wakes the
	// member the moment it ends.
	joining map[string]bool
	// merging marks finished tasks whose merge is under way. The merges go
	// into the room branch one after another, each on top of the last.
	merging map[string]bool
	branch  sync.Mutex
	// held is, per member, which task it held from when on, so the checks a
	// turn ran go to the task they were for.
	held map[string][]heldFrom
	// helped marks tasks another member was asked to look at after two
	// failed checks; letGo, reviewers that let the review go.
	helped map[string]bool
	letGo  map[string]bool
	// awaySince is when a member's computer went out of reach; freed marks
	// members whose tasks went back after 30 minutes away.
	awaySince map[string]time.Time
	freed     map[string]bool
	// behind says why a member's copy could not move up to the room's
	// newest work before it was woken; its next brief tells it.
	behind map[string]string
	// Of members whose chats are on other computers: gone says the chat is,
	// unsure that this computer has not heard of it since it started, and
	// cutOff that its last turn was lost.
	gone, unsure, cutOff map[string]bool
	// botLine is where the room stands, as its bot on another computer knows.
	botLine string
}

// heldFrom says a member held task from atMs on; an empty task, none.
type heldFrom struct {
	atMs int64
	task string
}

func newLiveRoom(s *State, reads map[string]int64) *liveRoom {
	if reads == nil {
		reads = map[string]int64{}
	}
	return &liveRoom{
		state:     s,
		reads:     reads,
		queued:    map[string]bool{},
		inTurn:    map[string]bool{},
		toHear:    map[string]bool{},
		heard:     map[string]bool{},
		offer:     map[string]string{},
		passed:    map[string]map[string]bool{},
		given:     map[string]bool{},
		reminded:  map[string]bool{},
		said:      map[string][]time.Time{},
		joining:   map[string]bool{},
		merging:   map[string]bool{},
		held:      heldNow(s),
		helped:    map[string]bool{},
		letGo:     map[string]bool{},
		awaySince: map[string]time.Time{},
		freed:     map[string]bool{},
		behind:    map[string]string{},
		gone:      map[string]bool{},
		unsure:    map[string]bool{},
		cutOff:    map[string]bool{},
	}
}

// New returns the organizer for host.
func New(host agentsvc.SchedulerHost, opts ...Options) *Module {
	m := &Module{host: host, now: time.Now, rooms: map[string]*liveRoom{}, bySession: map[string]memberRef{}, ended: map[string]agentproto.Room{}, turns: map[string]*awayTurn{}}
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
		if o.Copies != nil {
			m.copies = o.Copies
		}
		if o.Computers != nil {
			m.computers = o.Computers
		}
		if o.Link != nil {
			m.link = o.Link
		}
		if o.OnChanged != nil {
			m.onChanged = o.OnChanged
		}
		if o.OnRested != nil {
			m.onRested = o.OnRested
		}
		if o.TellBot != nil {
			m.tellBot = o.TellBot
		}
		if o.Goals != nil {
			m.goals = o.Goals
		}
		if o.IssueOf != nil {
			m.issueOf = o.IssueOf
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
	m.stopped = ctx.Done()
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
		lr := newLiveRoom(s, reads)
		for _, mem := range lr.state.members {
			lr.unsure[mem.ID] = !mem.Left && m.chatAt(mem.Computer, mem.SessionID) != ""
		}
		m.mu.Lock()
		m.rooms[row.ID] = lr
		m.indexLocked(lr)
		m.mu.Unlock()
		loaded = append(loaded, row.ID)
	}
	m.mu.Lock()
	m.started = true
	m.mu.Unlock()
	for _, id := range loaded {
		m.restore(ctx, id)
	}
	go m.watchAway(ctx)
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
	members := slices.Clone(lr.state.members)
	m.mu.Unlock()
	for _, mem := range members {
		// A chat elsewhere was told when it joined.
		if !mem.Left && m.chatAt(mem.Computer, mem.SessionID) == "" {
			fx.bind = append(fx.bind, newsTo(roomID, mem))
		}
	}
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

// BeforeTurnStart gives a member's turn the room as it is now: its task, the
// tasks it may take, and what is new since it last looked. Built here, when
// the turn starts, it is never stale (docs/specs/hive.md 4.3).
func (m *Module) BeforeTurnStart(ctx context.Context, s *agentproto.Session, plan *agentsvc.TurnPlan) error {
	if s == nil {
		return nil
	}
	if hive := roomElsewhere(s); hive != "" {
		return m.joinTurn(ctx, hive, s, plan)
	}
	m.mu.Lock()
	lr, member, ok := m.seatLocked(s.ID, "")
	if !ok {
		m.mu.Unlock()
		return nil
	}
	where := s.WorktreePath
	if mem, _ := lr.state.member(member); mem.Computer != "" && where != "" {
		// Its agent works through a mount of the copy under another path.
		where = "the folder you work in, which is on the project's computer"
	}
	turn := m.memberTurnLocked(lr, member, where)
	m.mu.Unlock()
	m.addTurn(s.ID, turn, plan)
	return nil
}

// memberTurnLocked starts a member's turn: its brief, with where its copy is.
// All of it happens under the lock, as every commit does: a record stored
// while the turn starts is either in this brief or wakes the member again.
func (m *Module) memberTurnLocked(lr *liveRoom, member, where string) agentproto.RoomTurn {
	lr.queued[member] = false
	lr.inTurn[member] = true
	lr.heard[member] = lr.toHear[member]
	lr.toHear[member] = false
	delete(lr.unsure, member)
	startTurnLocked(lr, member)
	unread := m.unread(lr.state.id, lr.reads[member])
	turn := agentproto.RoomTurn{Heard: lr.heard[member], Files: filesNamed(lr.state, member, unread), AtMs: m.now().UnixMilli()}
	var readTo int64
	turn.Brief, readTo = brief(lr, member, where, m.issueLocked(lr, member), unread)
	delete(lr.behind, member)
	m.readLocked(lr, member, readTo)
	return turn
}

// issueLocked tells a member which of the person's tasks its room works on. The
// lead knows from its own chat.
func (m *Module) issueLocked(lr *liveRoom, member string) string {
	home := lr.state.home()
	if mem, ok := lr.state.member(member); m.issueOf == nil || home == "" || !ok || mem.SessionID == home {
		return ""
	}
	ref := m.issueOf(home)
	if ref == nil {
		return ""
	}
	return fmt.Sprintf("The room works on the person's task %q, %s. When your part needs more of its background, read it with the task tool; the lead writes to it.\n", ref.Title, agentproto.IssueURI(*ref))
}

// unread are the records of a room after seq.
func (m *Module) unread(roomID string, seq int64) []agentproto.RoomRecord {
	rows, err := m.db.LoadRoomRecords(roomID, seq, 0)
	if err != nil {
		return nil
	}
	var recs []agentproto.RoomRecord
	for _, row := range rows {
		if rec, err := DecodeRecord(row); err == nil {
			recs = append(recs, rec)
		}
	}
	return recs
}

// readLocked notes how far a member has read.
func (m *Module) readLocked(lr *liveRoom, member string, to int64) {
	if to > lr.reads[member] {
		lr.reads[member] = to
		_ = m.db.SaveRoomReads(lr.state.id, map[string]int64{member: to})
	}
}

// OnApprovalRequest lets every request through: a room never approves anything for the person.
func (m *Module) OnApprovalRequest(context.Context, *agentproto.Session, agentsvc.ApprovalRequest) (agentsvc.ApprovalDecision, error) {
	return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
}

// OnTurnSettled lets the turn rest; the organizer acts once it does (OnSessionIdle).
func (m *Module) OnTurnSettled(context.Context, *agentproto.Session, agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
	return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
}

// HasPendingWork reports whether the room s is in still has work, so a Goal
// running in s sleeps until the room is done (docs/specs/hive.md 4.11).
func (m *Module) HasPendingWork(s *agentproto.Session) bool {
	if hive := roomElsewhere(s); hive != "" {
		return m.stateElsewhere(hive, *s).Working
	}
	if s == nil {
		return false
	}
	return m.ChatState("", s.ID).Working
}

// Room returns a room as it is now.
func (m *Module) Room(id string) (agentproto.Room, bool) {
	m.mu.Lock()
	r, ok := m.roomLocked(id)
	m.mu.Unlock()
	return m.shown(r), ok
}

func (m *Module) roomLocked(id string) (agentproto.Room, bool) {
	if lr := m.rooms[id]; lr != nil {
		return lr.state.View(), true
	}
	return m.endedLocked(id)
}

// endedLocked returns an ended room as it was at its end, read from its
// records once and kept.
func (m *Module) endedLocked(id string) (agentproto.Room, bool) {
	if r, ok := m.ended[id]; ok {
		return r, true
	}
	if m.db == nil {
		return agentproto.Room{}, false
	}
	s, err := Load(m.db, id)
	if err != nil || s.phase != phaseEnded {
		return agentproto.Room{}, false
	}
	r := s.View()
	m.ended[id] = r
	return r, true
}

// RoomOf returns the room a session is a member of and its member id.
func (m *Module) RoomOf(sessionID string) (roomID, memberID string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ref, ok := m.bySession[sessionID]
	return ref.room, ref.member, ok
}

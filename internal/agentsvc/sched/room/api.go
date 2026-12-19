//go:build !ios && !android

package room

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"kong/internal/agentproto"
)

// MemberSpec is one member of a room being opened: a session that exists.
type MemberSpec struct {
	SessionID string
	Name      string // a name from the room's theme when empty
	Agent     string
	Model     string
	Computer  string
	Work      string
	// Retitle names the session after the member, for a session Kong started for the room.
	Retitle bool
}

// OpenOptions describes a room to open (docs/specs/hive.md 4.1).
type OpenOptions struct {
	ProjectID  string
	Title      string
	Goal       string
	Mode       string // split by default
	Files      string // shared by default
	BaseBranch string
	Branch     string
	Members    []MemberSpec
	// Starters are the members woken first, by name or id; the opener alone when empty.
	Starters []string
	// Opening is the person's message the room opens with.
	Opening string
	// By is who opens the room: the person by default, or Kong.
	By string
	// Caller is a member whose turn is opening the room; it is told about
	// the room in that turn instead of being woken.
	Caller string
}

// Open opens a room with its members and wakes its starters.
func (m *Module) Open(ctx context.Context, opts OpenOptions) (agentproto.Room, error) {
	if m.db == nil {
		return agentproto.Room{}, errors.New("room: not started")
	}
	if len(opts.Members) == 0 {
		return agentproto.Room{}, errors.New("room: a room needs at least one member")
	}
	if opts.Mode == "" {
		opts.Mode = agentproto.RoomModeSplit
	}
	if opts.Files == "" {
		opts.Files = agentproto.RoomFilesShared
	}
	by := opts.By
	if by == "" {
		by = agentproto.RoomAuthorPerson
	}
	for _, spec := range opts.Members {
		if m.host == nil {
			break
		}
		if _, _, ok := m.host.FindSession(spec.SessionID); !ok {
			return agentproto.Room{}, fmt.Errorf("room: no session %s", spec.SessionID)
		}
	}

	m.mu.Lock()
	m.ids++
	id := fmt.Sprintf("room-%d-%d", m.now().UnixMilli(), m.ids)
	for _, spec := range opts.Members {
		if _, taken := m.bySession[spec.SessionID]; taken {
			m.mu.Unlock()
			return agentproto.Room{}, fmt.Errorf("room: session %s is already in a room", spec.SessionID)
		}
	}
	recs := []agentproto.RoomRecord{{Author: by, Kind: agentproto.RoomRecordOpen, Open: &agentproto.RoomOpen{
		ProjectID: opts.ProjectID, Title: opts.Title, Goal: opts.Goal, Mode: opts.Mode, Files: opts.Files,
		BaseBranch: opts.BaseBranch, Branch: opts.Branch,
	}}}
	names := themeNames(id)
	taken := map[string]bool{}
	for _, spec := range opts.Members {
		if spec.Name != "" {
			taken[strings.ToLower(spec.Name)] = true
		}
	}
	var memberIDs []string
	for i, spec := range opts.Members {
		name := strings.TrimSpace(spec.Name)
		for name == "" && len(names) > 0 {
			if !taken[strings.ToLower(names[0])] {
				name = names[0]
				taken[strings.ToLower(name)] = true
			}
			names = names[1:]
		}
		if name == "" {
			name = "Member " + strconv.Itoa(i+1)
		}
		mid := "m" + strconv.Itoa(i+1)
		memberIDs = append(memberIDs, mid)
		recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &agentproto.RoomMember{
			ID: mid, Name: name, SessionID: spec.SessionID, Agent: spec.Agent, Model: spec.Model, Computer: spec.Computer, Work: spec.Work,
		}})
	}
	for _, ref := range opts.Starters {
		for _, rec := range recs[1:] {
			if mem := rec.Member; mem.ID == ref || strings.EqualFold(mem.Name, ref) {
				recs[0].Open.Starters = append(recs[0].Open.Starters, mem.ID)
			}
		}
	}
	starters := recs[0].Open.Starters
	if len(starters) == 0 {
		starters = memberIDs[:1]
	}
	if strings.TrimSpace(opts.Opening) != "" {
		recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: opts.Opening, Opening: true}})
	}
	lr := newLiveRoom(NewState(id), nil)
	if err := m.commitLocked(lr, recs...); err != nil {
		m.mu.Unlock()
		return agentproto.Room{}, err
	}
	m.rooms[id] = lr
	m.indexLocked(lr)
	var fx effects
	for i, mid := range memberIDs {
		b := bindCall{sessionID: opts.Members[i].SessionID, binding: &agentproto.RoomBinding{RoomID: id, MemberID: mid}}
		if opts.Members[i].Retitle {
			mem, _ := lr.state.member(mid)
			b.title = mem.Name + " · " + opts.Title
		}
		fx.bind = append(fx.bind, b)
	}
	for _, mid := range starters {
		if mem, _ := lr.state.member(mid); mem.SessionID == opts.Caller && opts.Caller != "" {
			continue
		}
		why := "The room opened: read up, and take a part as soon as there is one for you"
		if mid == lr.state.opener() {
			why = "The room opened and you split the job"
		}
		if w, ok := m.wakeLocked(lr, mid, why); ok {
			fx.add(w)
		}
	}
	view := lr.state.View()
	m.mu.Unlock()
	m.apply(ctx, fx)
	return view, nil
}

// resolveLocked turns member names or ids into ids, keeping only members present.
func (m *Module) resolveLocked(lr *liveRoom, refs []string) []string {
	var out []string
	for _, ref := range refs {
		for _, mem := range lr.state.members {
			if !mem.Left && (mem.ID == ref || strings.EqualFold(mem.Name, ref)) {
				out = append(out, mem.ID)
			}
		}
	}
	return out
}

// Invite adds members to an open room. They read up when they are first
// woken, which is when there is a task for them.
func (m *Module) Invite(ctx context.Context, roomID, author string, specs []MemberSpec) ([]agentproto.RoomMember, error) {
	for _, spec := range specs {
		if m.host == nil {
			break
		}
		if _, _, ok := m.host.FindSession(spec.SessionID); !ok {
			return nil, fmt.Errorf("room: no session %s", spec.SessionID)
		}
	}
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return nil, ErrNoRoom
	}
	if author != agentproto.RoomAuthorPerson && author != lr.state.opener() {
		m.mu.Unlock()
		return nil, errors.New("room: only the person or the opener adds members")
	}
	taken := map[string]bool{}
	for _, mem := range lr.state.members {
		taken[strings.ToLower(mem.Name)] = true
	}
	names := themeNames(roomID)
	var recs []agentproto.RoomRecord
	var fx effects
	next := len(lr.state.members)
	for _, spec := range specs {
		if _, in := m.bySession[spec.SessionID]; in {
			m.mu.Unlock()
			return nil, fmt.Errorf("room: session %s is already in a room", spec.SessionID)
		}
		name := strings.TrimSpace(spec.Name)
		for name == "" && len(names) > 0 {
			if !taken[strings.ToLower(names[0])] {
				name = names[0]
			}
			names = names[1:]
		}
		next++
		if name == "" {
			name = "Member " + strconv.Itoa(next)
		}
		taken[strings.ToLower(name)] = true
		mid := "m" + strconv.Itoa(next)
		recs = append(recs, agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordMember, Member: &agentproto.RoomMember{
			ID: mid, Name: name, SessionID: spec.SessionID, Agent: spec.Agent, Model: spec.Model, Computer: spec.Computer, Work: spec.Work,
		}})
		b := bindCall{sessionID: spec.SessionID, binding: &agentproto.RoomBinding{RoomID: roomID, MemberID: mid}}
		if spec.Retitle {
			b.title = name + " · " + lr.state.open.Title
		}
		fx.bind = append(fx.bind, b)
	}
	if err := m.commitLocked(lr, recs...); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	m.indexLocked(lr)
	var added []agentproto.RoomMember
	for _, rec := range recs {
		mem, _ := lr.state.member(rec.Member.ID)
		added = append(added, *mem)
	}
	m.mu.Unlock()
	m.apply(ctx, fx)
	m.organize(ctx, roomID, "")
	return added, nil
}

var mentionRE = regexp.MustCompile(`@([\p{L}\p{N}_-]+)`)

// Say records a message in the room and wakes who it is for
// (docs/specs/hive.md 4.3): the person's words wake the member they are for,
// or everybody; an agent's words wake only the member they name.
func (m *Module) Say(ctx context.Context, roomID, author string, say agentproto.RoomSay) error {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return ErrNoRoom
	}
	if err := m.commitLocked(lr, agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordSay, Say: &say}); err != nil {
		m.mu.Unlock()
		return err
	}
	var fx effects
	var wake []string
	switch {
	case author == agentproto.RoomAuthorPerson:
		lr.personSpoke()
		if say.To != "" {
			wake = []string{say.To}
		} else {
			for _, mem := range lr.state.members {
				if !mem.Left {
					wake = append(wake, mem.ID)
				}
			}
		}
		for _, id := range wake {
			lr.toHear[id] = true
		}
	case author != agentproto.RoomAuthorKong:
		if say.To != "" && say.To != agentproto.RoomAuthorPerson {
			wake = append(wake, say.To)
		}
		for _, match := range mentionRE.FindAllStringSubmatch(say.Text, -1) {
			for _, id := range m.resolveLocked(lr, []string{match[1]}) {
				if id != author {
					wake = append(wake, id)
				}
			}
		}
	}
	from := author
	if mem, ok := lr.state.member(author); ok {
		from = mem.Name
	}
	for _, id := range wake {
		if w, ok := m.wakeLocked(lr, id, from+": "+agentproto.TruncateRunes(firstLine(say.Text), 120)); ok {
			fx.add(w)
		}
	}
	m.mu.Unlock()
	m.apply(ctx, fx)
	m.organize(ctx, roomID, "")
	return nil
}

// personSpoke is the organizer's side of the person speaking: the round
// count starts over and every free task is offered afresh.
func (lr *liveRoom) personSpoke() {
	lr.rounds = 0
	lr.passed = map[string]map[string]bool{}
	lr.given = map[string]bool{}
	lr.reminded = map[string]bool{}
}

// AddTasks puts tasks on the list in one batch and offers the free ones.
func (m *Module) AddTasks(ctx context.Context, roomID, author string, adds []agentproto.RoomTaskAdd) ([]string, error) {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return nil, ErrNoRoom
	}
	n := len(lr.state.tasks)
	var recs []agentproto.RoomRecord
	var ids []string
	for i := range adds {
		add := adds[i]
		if add.ID == "" {
			add.ID = "t" + strconv.Itoa(n+i+1)
		}
		ids = append(ids, add.ID)
		recs = append(recs, agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &add})
	}
	if err := m.commitLocked(lr, recs...); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if author == agentproto.RoomAuthorPerson {
		lr.rounds = 0
	}
	m.mu.Unlock()
	m.organize(ctx, roomID, "")
	return ids, nil
}

// ChangeTask records something that happens to a task and does what follows
// from it: a task given to a member wakes it, an answer wakes the member that
// asked, and a finished task gives everybody a fresh look at the free ones.
func (m *Module) ChangeTask(ctx context.Context, roomID, author string, c agentproto.RoomTaskChange) error {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return ErrNoRoom
	}
	if err := m.commitLocked(lr, agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordTask, Task: &c}); err != nil {
		m.mu.Unlock()
		return err
	}
	t, _ := lr.state.task(c.Task)
	var fx effects
	switch c.Action {
	case agentproto.RoomTaskTake, agentproto.RoomTaskGive:
		delete(lr.offer, c.Task)
		lr.reminded[t.Holder] = false
		if c.Action == agentproto.RoomTaskGive && author == agentproto.RoomAuthorPerson {
			lr.rounds = 0
			if w, ok := m.wakeLocked(lr, t.Holder, fmt.Sprintf("You were given task %s: %s", t.ID, t.Title)); ok {
				fx.add(w)
			}
		}
	case agentproto.RoomTaskFinish:
		lr.reminded[author] = false
		lr.passed = map[string]map[string]bool{}
	case agentproto.RoomTaskDrop:
		lr.reminded[author] = false
		if _, isMember := lr.state.member(author); isMember {
			lr.pass(c.Task, author)
		}
	case agentproto.RoomTaskAnswer:
		lr.rounds = 0
		if w, ok := m.wakeLocked(lr, t.Holder, fmt.Sprintf("The person answered about task %s: %s", t.ID, agentproto.TruncateRunes(firstLine(c.Answer), 120))); ok {
			fx.add(w)
		}
	}
	m.mu.Unlock()
	m.apply(ctx, fx)
	m.organize(ctx, roomID, "")
	return nil
}

// Pause pauses a room: nobody is woken until the person speaks or resumes it.
func (m *Module) Pause(roomID, why string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	lr := m.rooms[roomID]
	if lr == nil {
		return ErrNoRoom
	}
	return m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: true, By: agentproto.RoomAuthorPerson, Why: why}})
}

// Resume lets a paused room go on.
func (m *Module) Resume(ctx context.Context, roomID string) error {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return ErrNoRoom
	}
	if err := m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: false}}); err != nil {
		m.mu.Unlock()
		return err
	}
	lr.personSpoke()
	m.mu.Unlock()
	m.organize(ctx, roomID, "")
	return nil
}

// End ends a room for good. Its members' sessions stay as ordinary sessions.
func (m *Module) End(ctx context.Context, roomID string) error {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return ErrNoRoom
	}
	if err := m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Ended: true}}); err != nil {
		m.mu.Unlock()
		return err
	}
	var fx effects
	for _, mem := range lr.state.members {
		if !mem.Left {
			delete(m.bySession, mem.SessionID)
			fx.bind = append(fx.bind, bindCall{sessionID: mem.SessionID})
		}
	}
	delete(m.rooms, roomID)
	m.mu.Unlock()
	m.apply(ctx, fx)
	return nil
}

// themes name a room's members; a room takes one, picked from its id.
var themes = [][]string{
	{"Jade", "Opal", "Amber", "Onyx", "Pearl", "Ruby", "Topaz", "Garnet", "Beryl", "Coral"},
	{"Oak", "Pine", "Cedar", "Birch", "Maple", "Willow", "Aspen", "Elm", "Rowan", "Hazel"},
	{"Wren", "Finch", "Robin", "Heron", "Lark", "Swift", "Kite", "Crane", "Plover", "Tern"},
	{"Vega", "Lyra", "Orion", "Altair", "Deneb", "Rigel", "Sirius", "Mira", "Castor", "Spica"},
}

func themeNames(roomID string) []string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(roomID))
	return append([]string(nil), themes[int(h.Sum32()%uint32(len(themes)))]...)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

// Rooms lists a project's rooms, or every room when projectID is empty,
// most recently changed first. Rooms still going come in full; ended ones
// with their title and state only.
func (m *Module) Rooms(projectID string) ([]agentproto.Room, error) {
	if m.db == nil {
		return nil, errors.New("room: not started")
	}
	rows, err := m.db.ListRooms()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	var out []agentproto.Room
	for _, row := range rows {
		if projectID != "" && row.ProjectID != projectID {
			continue
		}
		if lr := m.rooms[row.ID]; lr != nil {
			out = append(out, lr.state.View())
			continue
		}
		out = append(out, agentproto.Room{
			ID: row.ID, ProjectID: row.ProjectID, Title: row.Title, State: row.State,
			LastSeq: row.LastSeq, OpenedAtMs: row.CreatedAtMs, ChangedMs: row.UpdatedAtMs,
		})
	}
	m.mu.Unlock()
	slices.SortStableFunc(out, func(a, b agentproto.Room) int { return cmp.Compare(b.ChangedMs, a.ChangedMs) })
	return out, nil
}

// Remove takes a member out of a room, giving its tasks back first. Its
// session stays as an ordinary session.
func (m *Module) Remove(ctx context.Context, roomID, member, why string) error {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return ErrNoRoom
	}
	mem, ok := lr.state.member(member)
	if !ok || mem.Left {
		m.mu.Unlock()
		return fmt.Errorf("room: %s is not in the room", member)
	}
	sessionID, name := mem.SessionID, mem.Name
	recs := m.freeRecords(lr, member, "the person removed "+name)
	recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordMemberLeft, MemberLeft: &agentproto.RoomMemberLeft{Member: member, Why: why}})
	if err := m.commitLocked(lr, recs...); err != nil {
		m.mu.Unlock()
		return err
	}
	delete(m.bySession, sessionID)
	m.mu.Unlock()
	m.apply(ctx, effects{bind: []bindCall{{sessionID: sessionID}}})
	m.organize(ctx, roomID, "")
	return nil
}

// Delta returns a room's records after afterSeq, at most maxBytes of them
// (at least one). The last frame carries the room as it is now.
func (m *Module) Delta(roomID string, afterSeq int64, maxBytes int) (agentproto.RoomDelta, error) {
	if m.db == nil {
		return agentproto.RoomDelta{}, errors.New("room: not started")
	}
	if maxBytes <= 0 || maxBytes > MaxDeltaBytes {
		maxBytes = MaxDeltaBytes
	}
	room, live := m.Room(roomID)
	if !live {
		st, err := Load(m.db, roomID)
		if err != nil {
			return agentproto.RoomDelta{}, err
		}
		room = st.View()
	}
	rows, err := m.db.LoadRoomRecords(roomID, afterSeq, 0)
	if err != nil {
		return agentproto.RoomDelta{}, err
	}
	out := agentproto.RoomDelta{RoomID: roomID, AfterSeq: afterSeq}
	size := 0
	for _, row := range rows {
		if row.Seq > room.LastSeq {
			break
		}
		rec, err := DecodeRecord(row)
		if err != nil {
			return agentproto.RoomDelta{}, err
		}
		b, _ := json.Marshal(rec)
		if len(out.Records) > 0 && size+len(b) > maxBytes {
			out.More = true
			break
		}
		size += len(b)
		out.Records = append(out.Records, rec)
	}
	if !out.More {
		out.Room = &room
	}
	return out, nil
}

// MaxDeltaBytes bounds one frame of a room's records (docs/specs/hive.md 8.3).
const MaxDeltaBytes = 32 * 1024

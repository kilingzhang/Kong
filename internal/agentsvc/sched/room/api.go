//go:build !ios && !android

package room

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	// Computer is the server id of the computer the session runs on, and
	// ComputerName its name; both empty for this computer.
	Computer     string
	ComputerName string
	// Retitle names the session after the member, for a session Kong started for the room.
	Retitle bool
}

// OpenOptions describes a room to open (docs/specs/hive.md 4.1).
type OpenOptions struct {
	// ID is the room's id when the app picked it, so that it can show the
	// room before it is open; a new one when empty.
	ID        string
	ProjectID string
	Title     string
	Goal      string
	Mode      string // split by default
	Files     string // own copies when the project can have them, unless set
	Members   []MemberSpec
	// Starters are the members woken first, by name or id; the opener alone when empty.
	Starters []string
	// Opening is the person's message the room opens with.
	Opening string
	// By is who opens the room: the person by default, or Kong.
	By string
	// Caller is a member whose turn is opening the room; it is told about
	// the room in that turn instead of being woken.
	Caller string
	// From is the session whose checkout the room branch starts from, with
	// own copies; the project's folder when empty.
	From string
	// Bot is the bot that opens the room for the person, if one does, and
	// BotHost its computer when that is another one.
	Bot, BotHost string
	// NamesFrom is what the members' names are picked from, the room's id when
	// empty.
	NamesFrom string
	// KeepGoing is the goal, with its budget flags, that the lead gets
	// before anybody is woken; none when empty.
	KeepGoing string
}

// newID makes the id of a room nobody picked one for.
func (m *Module) newID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ids++
	return agentproto.NewRoomID(m.now().UnixMilli(), uint64(m.ids))
}

// Open opens a room with its members and wakes its starters. With own
// copies, Kong makes the room branch and gives every member its own copy of
// it before anybody is woken (docs/specs/hive.md 4.1, 4.5).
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
	by := opts.By
	if by == "" {
		by = agentproto.RoomAuthorPerson
	}
	if err := m.checkChats(opts.Members); err != nil {
		return agentproto.Room{}, err
	}
	dir, err := m.planFiles(ctx, &opts)
	if err != nil {
		return agentproto.Room{}, err
	}
	id := opts.ID
	if id == "" {
		id = m.newID()
	}
	base, branch := "", ""
	if opts.Files == agentproto.RoomFilesOwn {
		branch = roomBranch(id)
		if base, err = m.copies.Branch(ctx, opts.ProjectID, dir, branch); err != nil {
			return agentproto.Room{}, fmt.Errorf("room: make the room branch: %w", err)
		}
	}

	elsewhere := make([]bool, len(opts.Members))
	for i, spec := range opts.Members {
		elsewhere[i] = m.chatAt(spec.Computer, spec.SessionID) != ""
	}

	m.mu.Lock()
	for _, spec := range opts.Members {
		if _, taken := m.bySession[spec.SessionID]; taken {
			m.mu.Unlock()
			return agentproto.Room{}, fmt.Errorf("room: session %s is already in a room", spec.SessionID)
		}
	}
	recs := []agentproto.RoomRecord{{Author: by, Kind: agentproto.RoomRecordOpen, Open: &agentproto.RoomOpen{
		ProjectID: opts.ProjectID, Title: opts.Title, Goal: opts.Goal, Mode: opts.Mode, Files: opts.Files,
		BaseBranch: base, Branch: branch, From: dir, Bot: opts.Bot, BotHost: opts.BotHost, NamesFrom: opts.NamesFrom,
	}}}
	recs = append(recs, joinRecords(cmp.Or(opts.NamesFrom, id), opts.Members)...)
	memberIDs := make([]string, len(opts.Members))
	for i := range opts.Members {
		memberIDs[i] = recs[1+i].Member.ID
	}
	for _, ref := range opts.Starters {
		for _, rec := range recs[1:] {
			if mem := rec.Member; mem.ID == ref || strings.EqualFold(mem.Name, ref) {
				recs[0].Open.Starters = append(recs[0].Open.Starters, mem.ID)
			}
		}
	}
	starters := recs[0].Open.Starters
	switch {
	case opts.Mode == agentproto.RoomModeEach:
		// Every member works the same question out alone (docs/specs/hive.md 4.7).
		starters = memberIDs
		for i, mid := range memberIDs {
			name := recs[1+i].Member.Name
			recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{
				ID: "t" + strconv.Itoa(i+1), Title: name + "'s answer", For: mid, ChangesNothing: true,
				Details: "Work the goal out on your own: ask nobody in the room, and change no files. Finish this task with room_task done and your answer as its result, its point on the first line.",
			}})
		}
	case len(starters) == 0:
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
	for i, mid := range memberIDs {
		// A chat of another computer that opened the room may be in a turn.
		lr.unsure[mid] = elsewhere[i] && !opts.Members[i].Retitle
	}
	m.rooms[id] = lr
	m.indexLocked(lr)
	var fx effects
	for i, mid := range memberIDs {
		mem, _ := lr.state.member(mid)
		b := newsTo(id, *mem)
		if opts.Members[i].Retitle {
			b.news.Title = mem.Name + " · " + opts.Title
			if mem.SessionID == lr.state.home() {
				// The first chat of a fresh hive is the hive's own chat.
				b.news.Title = opts.Title
			}
		}
		fx.bind = append(fx.bind, b)
	}
	members := slices.Clone(lr.state.members)
	m.mu.Unlock()

	m.giveCopies(ctx, id, members)

	m.mu.Lock()
	if opts.Mode == agentproto.RoomModeEach {
		// Each member's answer task is its own from the start.
		for i, mid := range memberIDs {
			taskID := "t" + strconv.Itoa(i+1)
			if m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: taskID, Action: agentproto.RoomTaskGive, Member: mid}}) == nil {
				m.holdLocked(lr, mid, taskID)
			}
		}
	}
	for _, mem := range lr.state.members {
		if opts.Caller != "" && mem.SessionID == opts.Caller {
			// The caller's turn has none of the room's tools; it is woken
			// as soon as that turn ends (docs/specs/hive.md 4.1).
			lr.joining[mem.ID] = mem.Trouble == ""
			lr.inTurn[mem.ID] = true
		}
	}
	for _, mid := range starters {
		mem, _ := lr.state.member(mid)
		if opts.Caller != "" && mem.SessionID == opts.Caller {
			continue
		}
		why, reason := "The room opened: read up, and take a part as soon as there is one for you", agentproto.RoomWakeOpenJoin
		switch {
		case opts.Mode == agentproto.RoomModeEach:
			why, reason = "The room opened: work the question out on your own", agentproto.RoomWakeOpenEach
		case mid == lr.state.opener():
			why, reason = "The room opened and you split the job", agentproto.RoomWakeOpenSplit
		}
		if w, ok := m.wakeLocked(lr, mid, why, agentproto.KongWake(reason, "")); ok {
			fx.add(w)
		}
	}
	view := lr.state.View()
	var goal newsCall
	if lead, ok := lr.state.member(lr.state.lead()); ok {
		goal = newsTo(id, *lead)
	}
	m.mu.Unlock()
	// Set first, so the lead's first turn already works toward it.
	var goalErr error
	if opts.KeepGoing != "" {
		goal.news.Goal = opts.KeepGoing
		goalErr = m.tell(ctx, goal)
	}
	m.apply(ctx, fx)
	view = m.shown(view)
	if goalErr != nil {
		return view, fmt.Errorf("room: the room opened, but its goal could not be set: %w", goalErr)
	}
	return view, nil
}

// joinRecords are the records of a new room's members. Whoever has no name yet
// gets one of the room's names nobody took.
func joinRecords(seed string, members []MemberSpec) []agentproto.RoomRecord {
	names := agentproto.RoomMemberNames(seed)
	taken := map[string]bool{}
	for _, spec := range members {
		if spec.Name != "" {
			taken[strings.ToLower(spec.Name)] = true
		}
	}
	var recs []agentproto.RoomRecord
	for i, spec := range members {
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
		recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &agentproto.RoomMember{
			ID: "m" + strconv.Itoa(i+1), Name: name, SessionID: spec.SessionID, Agent: spec.Agent, Model: spec.Model,
			Computer: spec.Computer, ComputerName: spec.ComputerName,
		}})
	}
	return recs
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

// checkChats refuses members whose chats do not exist. One on another computer
// was started or found there a moment ago.
func (m *Module) checkChats(specs []MemberSpec) error {
	for _, spec := range specs {
		if m.host == nil || m.chatAt(spec.Computer, spec.SessionID) != "" {
			continue
		}
		if _, _, ok := m.host.FindSession(spec.SessionID); !ok {
			return fmt.Errorf("room: no session %s", spec.SessionID)
		}
	}
	return nil
}

// Invite adds members to an open room. They read up when they are first
// woken, which is when there is a task for them.
func (m *Module) Invite(ctx context.Context, roomID, author string, specs []MemberSpec) ([]agentproto.RoomMember, error) {
	if err := m.checkChats(specs); err != nil {
		return nil, err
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
	names := agentproto.RoomMemberNames(cmp.Or(lr.state.open.NamesFrom, roomID))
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
		mem := agentproto.RoomMember{
			ID: mid, Name: name, SessionID: spec.SessionID, Agent: spec.Agent, Model: spec.Model,
			Computer: spec.Computer, ComputerName: spec.ComputerName,
		}
		recs = append(recs, agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordMember, Member: &mem})
		b := newsTo(roomID, mem)
		if spec.Retitle {
			b.news.Title = name + " · " + lr.state.open.Title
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
	m.giveCopies(ctx, roomID, added)
	m.apply(ctx, fx)
	m.organize(ctx, roomID, "")
	return added, nil
}

// Say records a message in the room and wakes who it is for
// (docs/specs/hive.md 4.3): the person's words wake the member they are for,
// every member when they are for everybody, or else the lead or its stand-in,
// and whoever they name with an @; an agent's words wake only the members they
// name.
func (m *Module) Say(ctx context.Context, roomID, author string, say agentproto.RoomSay) error {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return ErrNoRoom
	}
	if _, isMember := lr.state.member(author); isMember && lr.state.open.Mode == agentproto.RoomModeEach && !lr.state.allDone() && say.To != agentproto.RoomAuthorPerson {
		m.mu.Unlock()
		return fmt.Errorf("%w: in Each on their own, members work alone until every answer is in; say it to the person (to: you) or put it in your answer", ErrDenied)
	}
	// PASS says a member had nothing for the room: it is no message.
	if _, isMember := lr.state.member(author); isMember && len(say.Files) == 0 && strings.EqualFold(strings.TrimSpace(say.Text), passReply) {
		m.mu.Unlock()
		return nil
	}
	if author == agentproto.RoomAuthorPerson && say.To == "" && !say.All {
		say.To = lr.state.standIn()
	}
	if err := m.commitLocked(lr, agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordSay, Say: &say}); err != nil {
		m.mu.Unlock()
		return err
	}
	// A member that answers the person in the room has given its reply: its
	// turn's last words do not go to the person as well.
	if lr.heard[author] && (say.To == "" || say.To == agentproto.RoomAuthorPerson) {
		lr.heard[author] = false
	}
	var fx effects
	var wake []string
	switch {
	case author == agentproto.RoomAuthorPerson:
		lr.personSpoke()
		switch {
		case say.To != "":
			wake = []string{say.To}
		case say.All:
			for _, mem := range lr.state.members {
				if !mem.Left {
					wake = append(wake, mem.ID)
				}
			}
		default:
			if lead := lr.state.lead(); lead != "" {
				wake = []string{lead}
			}
		}
		// Whoever the words name with an @ hears them too, so one message can
		// go to several members.
		for _, id := range agentproto.MentionedMembers(say.Text, lr.state.members) {
			if !slices.Contains(wake, id) {
				wake = append(wake, id)
			}
		}
		for _, id := range wake {
			lr.toHear[id] = true
		}
	case author != agentproto.RoomAuthorKong:
		if say.To != "" && say.To != agentproto.RoomAuthorPerson {
			wake = append(wake, say.To)
		}
		for _, id := range agentproto.MentionedMembers(say.Text, lr.state.members) {
			if id != author && !slices.Contains(wake, id) {
				wake = append(wake, id)
			}
		}
	}
	from := author
	if mem, ok := lr.state.member(author); ok {
		from = mem.Name
	}
	for _, id := range wake {
		said := agentproto.TruncateRunes(firstLine(say.Text), 120)
		if w, ok := m.wakeLocked(lr, id, from+": "+said, agentproto.RoomWakeNote{From: from, Text: said}); ok {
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
	lr.letGo = map[string]bool{}
}

// AddTasks puts tasks on the list in one batch and offers the free ones.
func (m *Module) AddTasks(ctx context.Context, roomID, author string, adds []agentproto.RoomTaskAdd) ([]string, error) {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return nil, ErrNoRoom
	}
	// In a shared folder a task that names no files waits for every other
	// task and every task waits for it, so a member names them.
	if _, isMember := lr.state.member(author); isMember && lr.state.open.Files == agentproto.RoomFilesShared {
		for _, add := range adds {
			if len(add.Changes) == 0 && !add.ChangesNothing {
				m.mu.Unlock()
				return nil, fmt.Errorf("in a shared folder every task names the files and folders it changes (changes), or says it changes none (changes_nothing), so tasks on other files can run at the same time; %q names neither, and no task was added", add.Title)
			}
		}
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
// asked, and a finished task is merged and gives everybody a fresh look at
// the free ones.
func (m *Module) ChangeTask(ctx context.Context, roomID, author string, c agentproto.RoomTaskChange) error {
	_, _, err := m.changeTask(ctx, roomID, author, c)
	return err
}

// changeTask is ChangeTask, also returning what a member's own call should
// tell it: where its copy stands or how its merge went. A result that came
// late is kept as a note, and late says so.
func (m *Module) changeTask(ctx context.Context, roomID, author string, c agentproto.RoomTaskChange) (note string, late bool, err error) {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return "", false, ErrNoRoom
	}
	before, _ := lr.state.task(c.Task)
	var was string
	if before != nil {
		was = before.Holder
	}
	if err := m.commitLocked(lr, agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordTask, Task: &c}); err != nil {
		note, late := m.lateResultLocked(lr, author, c)
		m.mu.Unlock()
		if late {
			return note, true, nil
		}
		return "", false, err
	}
	t, _ := lr.state.task(c.Task)
	holder := t.Holder
	var fx effects
	var refresh refreshCall
	merge := false
	switch c.Action {
	case agentproto.RoomTaskTake, agentproto.RoomTaskGive:
		delete(lr.offer, c.Task)
		lr.reminded[holder] = false
		m.holdLocked(lr, holder, c.Task)
		if was != "" && was != holder {
			m.holdNextLocked(lr, was)
		}
		refresh = refreshFor(lr, holder)
		if c.Action == agentproto.RoomTaskGive && author == agentproto.RoomAuthorPerson {
			lr.rounds = 0
			if w, ok := m.wakeLocked(lr, holder, fmt.Sprintf("You were given task %s: %s", t.ID, t.Title), agentproto.KongWake(agentproto.RoomWakeTaskGiven, t.Title)); ok {
				fx.add(w)
			}
		}
	case agentproto.RoomTaskFinish:
		lr.reminded[author] = false
		lr.passed = map[string]map[string]bool{}
		merge = lr.state.open.Files == agentproto.RoomFilesOwn
		// What it runs from now on is for its other work.
		m.holdNextLocked(lr, holder)
	case agentproto.RoomTaskDrop:
		lr.reminded[author] = false
		if _, isMember := lr.state.member(author); isMember {
			lr.pass(c.Task, author)
			m.holdNextLocked(lr, author)
		}
	case agentproto.RoomTaskAnswer:
		lr.rounds = 0
		answer := agentproto.TruncateRunes(firstLine(c.Answer), 120)
		if w, ok := m.wakeLocked(lr, holder, fmt.Sprintf("The person answered about task %s: %s", t.ID, answer), agentproto.RoomWakeNote{From: agentproto.RoomAuthorPerson, Text: answer}); ok {
			fx.add(w)
		}
	}
	task, branch := *t, lr.state.open.Branch
	m.mu.Unlock()

	if refresh.sessionID != "" {
		note = m.refresh(ctx, refresh)
	}
	if merge {
		res, err := m.mergeTask(ctx, roomID, c.Task, false)
		if cur, ok := m.Room(roomID); ok {
			for _, ct := range cur.Tasks {
				if ct.ID == c.Task {
					task = ct
				}
			}
		}
		note = strings.TrimSpace(mergeReply(res, err, task, branch))
	}
	m.apply(ctx, fx)
	m.organize(ctx, roomID, "")
	return note, false, nil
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

// End ends a room for good and stops the turns its members are in. Their
// sessions stay as ordinary sessions.
func (m *Module) End(ctx context.Context, roomID string) error {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return ErrNoRoom
	}
	fx, err := m.endLocked(lr)
	for i := range fx.bind {
		n := &fx.bind[i].news
		n.Stop = lr.inTurn[n.MemberID]
	}
	m.mu.Unlock()
	if err != nil {
		return err
	}
	m.apply(ctx, fx)
	return nil
}

// endLocked ends a room, with the records that lead to its end before it.
func (m *Module) endLocked(lr *liveRoom, before ...agentproto.RoomRecord) (effects, error) {
	var fx effects
	if err := m.commitLocked(lr, append(before, agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Ended: true}})...); err != nil {
		return fx, err
	}
	home := lr.state.home()
	for _, mem := range lr.state.members {
		// Ending the room must not leave its chat working on by itself.
		if mem.Left && mem.SessionID != home {
			continue
		}
		b := newsTo(lr.state.id, mem)
		b.news.Left, b.news.PauseGoal = true, mem.SessionID == home
		fx.bind = append(fx.bind, b)
		if !mem.Left {
			delete(m.bySession, mem.SessionID)
		}
	}
	fx.back = backFrom(lr)
	m.ended[lr.state.id] = lr.state.View()
	delete(m.rooms, lr.state.id)
	return fx, nil
}

// Delete removes a room for good, going or not: its members leave it as
// they do when it ends, the sessions Kong started for it are archived, and its
// records go. It returns the room as it was.
func (m *Module) Delete(ctx context.Context, roomID string) (agentproto.Room, error) {
	if m.db == nil {
		return agentproto.Room{}, errors.New("room: not started")
	}
	m.mu.Lock()
	r, ok := m.roomLocked(roomID)
	if !ok {
		m.mu.Unlock()
		return agentproto.Room{}, ErrNoRoom
	}
	if err := m.db.DeleteRoom(roomID); err != nil {
		m.mu.Unlock()
		return agentproto.Room{}, err
	}
	var fx effects
	lr := m.rooms[roomID]
	for _, mem := range r.Members {
		if ref, in := m.bySession[mem.SessionID]; in && ref.room == roomID {
			delete(m.bySession, mem.SessionID)
		}
		b := newsTo(roomID, mem)
		b.news.Left, b.news.Archive = true, true
		b.news.Stop = lr != nil && lr.inTurn[mem.ID]
		fx.bind = append(fx.bind, b)
	}
	if lr != nil {
		fx.back = backFrom(lr)
	}
	delete(m.rooms, roomID)
	delete(m.ended, roomID)
	if r.BotHost != "" && m.tellBot != nil {
		m.tellBot(r.BotHost, agentproto.RoomBotNews{BotID: r.Bot, RoomID: roomID, Over: true})
	}
	m.mu.Unlock()
	m.apply(ctx, fx)
	return r, nil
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
		if r, ok := m.roomLocked(row.ID); ok {
			out = append(out, r)
			continue
		}
		out = append(out, agentproto.Room{
			ID: row.ID, ProjectID: row.ProjectID, Title: row.Title, State: row.State,
			LastSeq: row.LastSeq, OpenedAtMs: row.CreatedAtMs, ChangedMs: row.UpdatedAtMs,
		})
	}
	m.mu.Unlock()
	for i := range out {
		out[i] = m.shown(out[i])
	}
	slices.SortStableFunc(out, func(a, b agentproto.Room) int { return cmp.Compare(b.ChangedMs, a.ChangedMs) })
	return out, nil
}

// Remove takes a member out of a room, giving its tasks and its review back
// first, and stops the turn it is in, so it changes nothing more for the room.
// Its session stays as an ordinary session. A chat with nobody left beside it
// is no room any more: taking the last helper out ends the room.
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
	bye := newsTo(roomID, *mem)
	bye.news.Left, bye.news.Stop = true, lr.inTurn[member]
	fx := effects{bind: []newsCall{bye}}
	freed := agentproto.RoomWhyRemovedOf.Text(mem.Name)
	recs := m.freeRecords(lr, member, freed)
	left := agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordMemberLeft, MemberLeft: &agentproto.RoomMemberLeft{Member: member, Why: why}}
	reviews := lr.state.phase == phaseReviewing && lr.state.reviewer == member
	var err error
	if lr.state.home() != "" && lr.state.staying() == 2 {
		if !reviews { // a review nobody takes over ends with the room
			recs = append(recs, left)
		}
		var end effects
		end, err = m.endLocked(lr, recs...)
		fx.add(end)
	} else {
		if reviews {
			fx.add(m.startReviewLocked(lr, member, freed))
		}
		err = m.commitLocked(lr, append(recs, left)...)
	}
	if err != nil {
		m.mu.Unlock()
		return err
	}
	delete(m.bySession, bye.news.SessionID)
	m.mu.Unlock()
	m.apply(ctx, fx)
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
		room = m.shown(st.View())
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
// Each frame is a round trip, and the newest records come with the last one,
// so nearly every room has to fit into the first.
const MaxDeltaBytes = 512 * 1024

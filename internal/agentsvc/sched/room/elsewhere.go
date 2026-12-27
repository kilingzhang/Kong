//go:build !ios && !android

package room

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// A room stays on its project's computer, and the chat of a member lives on
// the computer that runs its agent (docs/specs/chat-home.md 8). What a room
// does to a member's chat goes through tell, and what it hears of one through
// turnEnded, noteSteps and turnLost, whichever computer the chat is on. This
// file is the part in between when the two are not the same one.

// Link is the way to the user's other computers.
type Link interface {
	// Self is this computer.
	Self() string
	// Chat finds a chat of another computer, as this one last heard of it.
	Chat(sessionID string) (chat agentproto.Session, computer string, ok bool)
	// Folder is the checkout here that a chat of another computer works in.
	Folder(sessionID string) string
	// ProjectHost is the other computer that holds a project, or "".
	ProjectHost(projectID string) string
	// BotRooms are the rooms that a bot here opened on other computers.
	BotRooms(botID string) []agentproto.RoomOfBot
	// KeepBotRoom notes one that the bot has just opened.
	KeepBotRoom(botID string, room agentproto.RoomOfBot)
	// Name is how the user knows a computer.
	Name(computer string) string
	// News and Report arrive also when the computer is off now, in order.
	News(computer string, news agentproto.RoomNews)
	Report(computer string, report agentproto.RoomReport)
	// Turn asks a room for its part of a turn of a chat here, after it has
	// heard every report before. It returns nil when the chat is no member.
	Turn(ctx context.Context, computer string, chat agentproto.Session) (*agentproto.RoomTurn, error)
	// State asks a room what a chat here has to know when its turn ends.
	State(ctx context.Context, computer string, chat agentproto.Session) (agentproto.RoomChatState, error)
	// Tool has a room run one of its tools for a chat here.
	Tool(ctx context.Context, computer string, chat agentproto.Session, tool string, args json.RawMessage) (json.RawMessage, error)
}

const (
	// roomTurnWait is how long a member's turn waits for the computer of its
	// room, which its folder comes from too.
	roomTurnWait = 30 * time.Second
	// roomStateWait bounds how long the end of a turn waits for its room.
	roomStateWait = 5 * time.Second
)

var errNotStarted = errors.New("room: not started")

// roomElsewhere is the other computer that holds the room a chat here is in,
// or "". A room is always where its project is.
func roomElsewhere(s *agentproto.Session) string {
	if s == nil || s.Schedulers.Room == nil {
		return ""
	}
	return s.ProjectHost
}

// chatAt is the other computer that has a member's chat, or "" when it is
// here. computer is where the member's agent runs.
func (m *Module) chatAt(computer, sessionID string) string {
	if computer == "" || m.link == nil || m.host == nil {
		return ""
	}
	if _, _, here := m.host.FindSessionAny(sessionID); here {
		return "" // driven from here
	}
	return computer
}

// shown is a room with where its members' chats are, for the app.
func (m *Module) shown(r agentproto.Room) agentproto.Room {
	r.Members = slices.Clone(r.Members)
	for i, mem := range r.Members {
		r.Members[i].ChatHost = m.chatAt(mem.Computer, mem.SessionID)
	}
	return r
}

// newsCall is news on its way to a member's chat.
type newsCall struct {
	computer string
	news     agentproto.RoomNews
}

// newsTo starts news to a member.
func newsTo(roomID string, mem agentproto.RoomMember) newsCall {
	return newsCall{computer: mem.Computer, news: agentproto.RoomNews{SessionID: mem.SessionID, RoomID: roomID, MemberID: mem.ID}}
}

// tell has a member's chat hear from its room. An error is one of a chat here.
func (m *Module) tell(ctx context.Context, c newsCall) error {
	if at := m.chatAt(c.computer, c.news.SessionID); at != "" {
		m.link.News(at, c.news)
		return nil
	}
	return m.take(ctx, c.news)
}

// take does what a room has for a member's chat here.
func (m *Module) take(ctx context.Context, n agentproto.RoomNews) error {
	cur, _, ok := m.host.FindSession(n.SessionID)
	if !ok {
		return agentsvc.ErrSessionNotFound
	}
	in := cur.Schedulers.Room != nil && cur.Schedulers.Room.RoomID == n.RoomID
	switch {
	case !n.Left:
		m.bind(cur, &agentproto.RoomBinding{RoomID: n.RoomID, MemberID: n.MemberID}, n.Title)
	case in:
		m.bind(cur, nil, n.Title)
	}
	if n.PauseGoal && m.goals != nil {
		m.goals.Pause(ctx, n.SessionID)
	}
	if n.Archive && cur.Lineage.Kind == agentproto.LineageKindRoomMember {
		return m.host.CloseChildSession(ctx, n.SessionID, false)
	}
	if n.Stop && in {
		return m.host.InterruptSession(ctx, n.SessionID)
	}
	if n.Goal != "" {
		if m.goals == nil {
			return errors.New("room: goals are not available here")
		}
		_, start, err := m.goals.Prepare(n.Goal)
		if err != nil {
			return err
		}
		if err := start(ctx, n.SessionID); err != nil {
			return err
		}
	}
	if n.Wake != "" {
		return m.host.WakeSession(ctx, n.SessionID, n.Wake, nil, nil)
	}
	return nil
}

// bind makes a chat a member of a room, or with nil a chat like any other.
func (m *Module) bind(cur agentproto.Session, binding *agentproto.RoomBinding, title string) {
	if sameBinding(cur.Schedulers.Room, binding) && (title == "" || cur.Title == title) {
		// Already bound, as after a restart: touching the session would
		// move it up the sidebar as if it had done something.
		return
	}
	if _, err := m.host.UpdateSession(cur.ID, func(s *agentproto.Session) {
		s.Schedulers.Room = binding.Clone()
		if title != "" {
			s.Title = title
		}
	}); err != nil {
		return
	}
	// Joining or leaving a room changes the session's tools.
	if gw := m.host.Gateway(); gw != nil {
		gw.NotifyToolsChanged(cur.ID)
	}
	if h, ok := m.host.(interface{ ChatJoinedHive(string) }); ok && binding != nil {
		h.ChatJoinedHive(cur.ID)
	}
}

// The part of a chat here whose room is elsewhere.

// awayTurn is what a member here keeps about its turn for its room elsewhere.
type awayTurn struct {
	heard bool
	// shiftMs is how far the clock of the room's computer is ahead.
	shiftMs int64
	steps   []agentproto.RoomStep // as last reported
}

// TakeNews does what a room on the computer from has for a chat here.
func (m *Module) TakeNews(ctx context.Context, from string, n agentproto.RoomNews) error {
	sess, _, ok := m.host.FindSession(n.SessionID)
	if !ok {
		if !n.Left {
			m.link.Report(from, agentproto.RoomReport{SessionID: n.SessionID, RoomID: n.RoomID, Gone: true})
		}
		return nil
	}
	if !strings.EqualFold(sess.ProjectHost, from) {
		return nil
	}
	// It goes on after the call that brought the news.
	ctx = context.WithoutCancel(ctx)
	wake := n
	n.Wake = ""
	_ = m.take(ctx, n)
	if wake.Wake == "" {
		return nil
	}
	go func() {
		// A turn that starts asks the room's computer for its folder and its
		// brief, which waits for the answer to this very call.
		if err := m.take(ctx, wake); err != nil && !agentsvc.OwnerKnowsNotStarted(err) {
			m.link.Report(from, agentproto.RoomReport{SessionID: n.SessionID, RoomID: n.RoomID, Lost: true})
		}
	}()
	return nil
}

// joinTurn gives a turn of a chat here what its room on another computer has
// for it. Without the room the member would not know what to do, so the turn
// waits a while and then does not start.
func (m *Module) joinTurn(ctx context.Context, hive string, s *agentproto.Session, plan *agentsvc.TurnPlan) error {
	wait, cancel := context.WithTimeout(ctx, roomTurnWait)
	defer cancel()
	var turn *agentproto.RoomTurn
	for {
		var err error
		if turn, err = m.link.Turn(wait, hive, agentproto.CloneSession(*s)); err == nil {
			break
		}
		if !errors.Is(err, agentsvc.ErrPeerOffline) {
			return fmt.Errorf("the hive on %s did not answer: %w", m.link.Name(hive), err)
		}
		select {
		case <-wait.Done():
			return fmt.Errorf("the hive is on %s: %w", m.link.Name(hive), agentsvc.ErrPeerOffline)
		case <-time.After(time.Second):
		}
	}
	if turn == nil {
		return nil
	}
	at := awayTurn{heard: turn.Heard}
	if turn.AtMs != 0 {
		at.shiftMs = turn.AtMs - m.now().UnixMilli()
	}
	m.mu.Lock()
	m.turns[s.ID] = &at
	m.mu.Unlock()
	m.addTurn(s.ID, *turn, plan)
	return nil
}

// addTurn puts a room's part into a turn that starts here.
func (m *Module) addTurn(sessionID string, turn agentproto.RoomTurn, plan *agentsvc.TurnPlan) {
	// The person spoke: what the member asks now belongs to a new request.
	if r, ok := m.host.(interface{ RenewAsks(string) }); ok && turn.Heard {
		r.RenewAsks(sessionID)
	}
	if plan != nil && turn.Brief != "" {
		plan.UserTurnContext = append(plan.UserTurnContext, turn.Brief)
	}
}

// reportTurn tells the room of a chat here, on another computer, how a turn
// of the chat ended.
func (m *Module) reportTurn(hive string, s *agentproto.Session, end agentproto.RoomTurnEnd) {
	m.mu.Lock()
	turn := m.turns[s.ID]
	delete(m.turns, s.ID)
	m.mu.Unlock()
	if turn != nil {
		end.Heard = turn.heard
		shift := func(at *int64) {
			if *at != 0 {
				*at += turn.shiftMs
			}
		}
		for i := range end.Checks {
			shift(&end.Checks[i].AtMs)
		}
		for i := range end.Changes {
			shift(&end.Changes[i].AtMs)
		}
	}
	m.link.Report(hive, agentproto.RoomReport{SessionID: s.ID, RoomID: s.Schedulers.Room.RoomID, Turn: &end})
}

// reportLost tells the room of a chat here, on another computer, that a turn
// or the wake for one came to nothing.
func (m *Module) reportLost(hive string, s *agentproto.Session) {
	m.mu.Lock()
	delete(m.turns, s.ID)
	m.mu.Unlock()
	m.link.Report(hive, agentproto.RoomReport{SessionID: s.ID, RoomID: s.Schedulers.Room.RoomID, Lost: true})
}

func (m *Module) reportSteps(hive string, s *agentproto.Session, steps []agentproto.RoomStep) {
	m.mu.Lock()
	turn := m.turns[s.ID]
	if turn == nil || slices.Equal(turn.steps, steps) {
		m.mu.Unlock()
		return
	}
	turn.steps = slices.Clone(steps)
	m.mu.Unlock()
	m.link.Report(hive, agentproto.RoomReport{SessionID: s.ID, RoomID: s.Schedulers.Room.RoomID, Steps: steps})
}

// ReportRestart tells the rooms of the chats here that are on other computers
// that whatever turn or wake a chat had is gone: this computer restarted.
func (m *Module) ReportRestart(chats []agentproto.Session) {
	if m.link == nil {
		return
	}
	for i := range chats {
		if hive := roomElsewhere(&chats[i]); hive != "" {
			m.reportLost(hive, &chats[i])
		}
	}
}

// stateElsewhere asks the room of a chat here, on another computer, what the
// chat has to know. When it does not answer, nothing waits for it.
func (m *Module) stateElsewhere(hive string, s agentproto.Session) agentproto.RoomChatState {
	if m.link == nil {
		return agentproto.RoomChatState{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), roomStateWait)
	defer cancel()
	st, err := m.link.State(ctx, hive, s)
	if err != nil {
		return agentproto.RoomChatState{}
	}
	return st
}

// The part of a room here with members whose chats are elsewhere.

// seatLocked finds the member that a chat is. from is the computer that says
// something about the chat, or "" for this one; nobody speaks for a member of
// another computer.
func (m *Module) seatLocked(sessionID, from string) (*liveRoom, string, bool) {
	ref, ok := m.bySession[sessionID]
	if !ok {
		return nil, "", false
	}
	lr := m.rooms[ref.room]
	if lr == nil {
		return nil, "", false
	}
	if mem, ok := lr.state.member(ref.member); !ok || from != "" && !strings.EqualFold(mem.Computer, from) {
		return nil, "", false
	}
	return lr, ref.member, true
}

// MemberTurn is the room's part of a turn that starts on the computer from,
// or nil when the chat is no member of a room here.
func (m *Module) MemberTurn(from, sessionID string) (*agentproto.RoomTurn, error) {
	where := m.link.Folder(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.started {
		return nil, errNotStarted
	}
	lr, member, ok := m.seatLocked(sessionID, from)
	if !ok {
		return nil, nil
	}
	turn := m.memberTurnLocked(lr, member, where)
	return &turn, nil
}

// TakeReport hears what a member on the computer from did.
func (m *Module) TakeReport(ctx context.Context, from string, r agentproto.RoomReport) error {
	m.mu.Lock()
	started := m.started
	m.mu.Unlock()
	if !started {
		return errNotStarted // it comes again
	}
	ctx = context.WithoutCancel(ctx)
	switch {
	case r.Gone:
		m.ChatGone(ctx, from, r.SessionID)
	case r.Lost:
		m.turnLost(ctx, r.SessionID, from)
	case r.Turn != nil:
		m.turnEnded(ctx, r.SessionID, from, *r.Turn)
	default:
		m.noteSteps(r.SessionID, from, r.Steps)
	}
	return nil
}

// ChatGone hears that a chat of the computer from is archived or deleted. A
// member whose chat is gone leaves its room.
func (m *Module) ChatGone(ctx context.Context, from, sessionID string) {
	m.mu.Lock()
	lr, member, ok := m.seatLocked(sessionID, from)
	if !ok {
		m.mu.Unlock()
		return
	}
	lr.gone[member] = true
	roomID := lr.state.id
	m.mu.Unlock()
	m.organize(ctx, roomID, "")
}

// turnLost goes on with a member whose turn, or the wake for one, came to
// nothing because one of the two computers was cut off. It is woken again
// once; when that is lost too, the member cannot go on.
func (m *Module) turnLost(ctx context.Context, sessionID, from string) {
	m.mu.Lock()
	lr, member, ok := m.seatLocked(sessionID, from)
	if !ok {
		m.mu.Unlock()
		return
	}
	roomID := lr.state.id
	waited := lr.inTurn[member] || lr.queued[member]
	again := lr.cutOff[member]
	m.dropTurnLocked(lr, member)
	var fx effects
	switch {
	case !waited || lr.state.paused || lr.state.phase == phaseFinished:
	case again:
		fx = m.restLocked(lr, member, agentproto.RoomTurnEnd{Status: "failed"})
	default:
		lr.cutOff[member] = true
		fx, _ = m.wakeLocked(lr, member, cutOffReminder, agentproto.KongWake(agentproto.RoomWakeCutOff, ""))
	}
	m.mu.Unlock()
	m.apply(ctx, fx)
	m.organize(ctx, roomID, member)
}

// cutOffReminder wakes a member whose last turn was lost.
const cutOffReminder = "You were cut off: your last turn, or the start of this one, was lost when a computer restarted or lost its connection. " +
	"Go on from where you were"

// dropTurnLocked forgets the turn and the wake of a member. What the person
// said still waits for its answer.
func (m *Module) dropTurnLocked(lr *liveRoom, member string) {
	lr.toHear[member] = lr.toHear[member] || lr.heard[member]
	lr.queued[member], lr.inTurn[member], lr.heard[member], lr.joining[member] = false, false, false, false
	delete(lr.unsure, member)
}

// ChatState is what a chat of the computer from, whose turn has ended, has to
// know of its room here.
func (m *Module) ChatState(from, sessionID string) agentproto.RoomChatState {
	m.mu.Lock()
	defer m.mu.Unlock()
	lr, member, ok := m.seatLocked(sessionID, from)
	if !ok {
		return agentproto.RoomChatState{}
	}
	return chatState(lr, member)
}

func chatState(lr *liveRoom, member string) agentproto.RoomChatState {
	working := lr.state.phase == phaseWorking || lr.state.phase == phaseReviewing
	return agentproto.RoomChatState{
		Working:   working,
		HoldsGoal: working && member == lr.state.lead() && len(lr.state.tasks) > 0,
	}
}

// mayWork reports whether a member may be in a turn that this computer has not
// heard of since it started: it goes by the chat's computer, and while that is
// away it does not know.
func (m *Module) mayWork(mem agentproto.RoomMember) bool {
	if m.computers != nil && !m.computers.Reachable(mem.Computer) {
		return true
	}
	chat, _, ok := m.link.Chat(mem.SessionID)
	return ok && chat.HasActiveWork()
}

// memberChat is the chat of a member, wherever it is.
func (m *Module) memberChat(computer, sessionID string) (agentproto.Session, bool) {
	if m.chatAt(computer, sessionID) != "" {
		chat, _, ok := m.link.Chat(sessionID)
		return chat, ok
	}
	chat, _, ok := m.host.FindSession(sessionID)
	return chat, ok
}

// chatOnProjectHere finds a chat, here or on another computer, that works on a
// project of this one.
func (m *Module) chatOnProjectHere(sessionID string) (Opener, bool) {
	if sess, _, ok := m.host.FindSession(sessionID); ok {
		return Opener{Session: sess}, sess.ProjectHost == ""
	}
	if m.link == nil {
		return Opener{}, false
	}
	chat, computer, ok := m.link.Chat(sessionID)
	if !ok || !strings.EqualFold(chat.ProjectHost, m.link.Self()) {
		return Opener{}, false
	}
	return Opener{Session: chat, Computer: computer, ComputerName: m.link.Name(computer)}, true
}

// toolElsewhere is the other computer that runs a room tool for a chat here:
// the one that holds the chat's room, or the project a new room opens in.
func (m *Module) toolElsewhere(s agentproto.Session, tool string, args json.RawMessage) string {
	if m.link == nil {
		return ""
	}
	if s.IsBotChat() {
		return m.botToolElsewhere(s.BotID, tool, args)
	}
	if tool == ToolOpen {
		return s.ProjectHost
	}
	return roomElsewhere(&s)
}

// callElsewhere has the computer of a room run a tool for a chat here.
func (m *Module) callElsewhere(ctx context.Context, hive string, s agentproto.Session, tool string, args json.RawMessage) (json.RawMessage, error) {
	out, err := m.link.Tool(ctx, hive, s, tool, args)
	if err != nil || tool != ToolOpen {
		return out, err
	}
	var opened map[string]any
	if json.Unmarshal(out, &opened) != nil {
		return out, nil
	}
	roomID, _ := opened["room_id"].(string)
	if roomID == "" {
		return out, nil
	}
	if s.IsBotChat() {
		m.link.KeepBotRoom(s.BotID, agentproto.RoomOfBot{ID: roomID, Computer: hive, AtWork: true})
		// The room's card in the bot's chat goes by it.
		opened["room_host"] = hive
		return json.Marshal(opened)
	}
	// The news that the chat is a member may come after its turn has ended,
	// and the room waits to hear of that end.
	if cur, _, ok := m.host.FindSession(s.ID); ok {
		m.bind(cur, &agentproto.RoomBinding{RoomID: roomID, MemberID: agentproto.RoomHomeMember}, "")
	}
	return out, nil
}

// filesNamed are the files that records name to a member.
func filesNamed(s *State, member string, recs []agentproto.RoomRecord) []string {
	var files []string
	for _, rec := range recs {
		if rec.Kind != agentproto.RoomRecordSay || rec.Author == member || newsLine(s, member, rec) == "" {
			continue
		}
		for _, f := range rec.Say.Files {
			if !slices.Contains(files, f.Path) {
				files = append(files, f.Path)
			}
		}
	}
	return files
}

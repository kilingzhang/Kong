package agentchat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// RoomsHost is what the rooms store needs from the app: the connected
// computers and a way to call them.
type RoomsHost interface {
	NormalizeServerID(serverID string) string
	QualifyServerEntityID(serverID, rawID string) string
	SplitServerEntityID(id string) (serverID, rawID string)
	// ServerIDForDevice is what the app calls the computer with a host id.
	ServerIDForDevice(hostID string) string
	HasControlBackendFor(serverID string) bool
	ServerIDs() []string
	RunAgentRPC(fn func())
	CallServerNode(ctx context.Context, serverID, method string, params, out any) error
	PostUIUpdate(fn func())
	InvalidateAllWindows()
}

// ErrRoomHostOffline says the computer a room lives on is not connected.
var ErrRoomHostOffline = errors.New("the computer this room is on is not connected")

// RoomEntry is a room as this app knows it: its state from the computer it
// lives on, with ids the app can use, and the records read so far.
type RoomEntry struct {
	agentproto.Room
	// Key is the room's id in the app: qualified with its computer when
	// that is not this Mac. Room.ID stays the computer's own id.
	Key      string
	ServerID string
	// Records are loaded once something shows the room, up to ReadSeq.
	Records []agentproto.RoomRecord
	ReadSeq int64
	// Starting marks a room the person opened here just now: it shows while
	// its computer starts the members, as that computer is about to say it.
	Starting bool
	// sent is the room as its computer sent it.
	sent agentproto.Room
	// drafted says Records are the app's own, until the computer's are read.
	drafted bool
	loading bool
	watched bool
	again   unanswered
}

// Member returns a member by id.
func (e *RoomEntry) Member(id string) (agentproto.RoomMember, bool) {
	for _, m := range e.Members {
		if m.ID == id {
			return m, true
		}
	}
	return agentproto.RoomMember{}, false
}

// Task returns a task by id.
func (e *RoomEntry) Task(id string) (agentproto.RoomTask, bool) {
	for _, t := range e.Tasks {
		if t.ID == id {
			return t, true
		}
	}
	return agentproto.RoomTask{}, false
}

// Live reports whether the room still runs: neither finished nor ended.
func (e *RoomEntry) Live() bool {
	return e.State != agentproto.RoomStateFinished && e.State != agentproto.RoomStateEnded
}

// DoneCount is how many tasks are done.
func (e *RoomEntry) DoneCount() int {
	n := 0
	for _, t := range e.Tasks {
		if t.State == agentproto.RoomTaskDone {
			n++
		}
	}
	return n
}

type roomServer struct {
	rooms     map[string]*RoomEntry // by the computer's own room id
	loaded    bool
	loading   bool
	connected bool
	again     unanswered
}

// RoomsController keeps every room on every connected computer.
type RoomsController struct {
	host    RoomsHost
	servers map[string]*roomServer
	rev     uint64
	// OnChanged hears every change to what the store holds.
	OnChanged func()
}

// NewRoomsController creates the rooms store.
func NewRoomsController(host RoomsHost) *RoomsController {
	return &RoomsController{host: host, servers: map[string]*roomServer{}}
}

// Rev changes whenever a room changes.
func (c *RoomsController) Rev() uint64 {
	if c == nil {
		return 0
	}
	c.syncConnections()
	return c.rev
}

// ForgetServers drops the rooms of every computer, once a phone goes through
// another computer (BotsController.ForgetServers).
func (c *RoomsController) ForgetServers() {
	clear(c.servers)
	c.changed()
}

func (c *RoomsController) server(sid string) *roomServer {
	st := c.servers[sid]
	if st == nil {
		st = &roomServer{rooms: map[string]*RoomEntry{}}
		c.servers[sid] = st
	}
	return st
}

func (c *RoomsController) changed() {
	c.rev++
	if c.OnChanged != nil {
		c.OnChanged()
	}
}

// syncConnections loads the rooms of newly connected computers.
func (c *RoomsController) syncConnections() {
	live, came := map[string]bool{}, false
	for _, sid := range c.host.ServerIDs() {
		sid = c.host.NormalizeServerID(sid)
		if !c.host.HasControlBackendFor(sid) {
			continue
		}
		live[sid] = true
		st := c.server(sid)
		if !st.connected {
			st.connected, st.loaded, came = true, false, true
		}
		if !st.loaded && !st.loading {
			c.load(sid)
		}
	}
	for sid, st := range c.servers {
		if !live[sid] && st.connected {
			st.connected = false
		}
		for _, e := range st.rooms {
			if came && !e.Starting {
				// The app may know the computer of a member's chat only now.
				e.Room = c.named(sid, e.sent)
			}
		}
	}
}

func (c *RoomsController) load(sid string) {
	st := c.server(sid)
	st.loading = true
	var out struct {
		Rooms []agentproto.Room `json:"rooms"`
	}
	c.call(sid, "agent.room.list", 15*time.Second, map[string]any{}, &out, func(err error) {
		st.loading = false
		if err != nil {
			// Loaded, so the next try does not come with the next frame.
			if st.loaded = !errors.Is(err, ErrRoomHostOffline); st.loaded {
				st.again.failed(c.host.PostUIUpdate, "rooms", func() {
					if !st.loading {
						c.load(sid)
					}
				})
			}
			return
		}
		st.loaded = true
		st.again.answered()
		seen := map[string]bool{}
		for _, r := range out.Rooms {
			seen[r.ID] = true
			c.apply(sid, r)
		}
		for id, e := range st.rooms {
			if !seen[id] && !e.Starting {
				delete(st.rooms, id)
			}
		}
		c.changed()
	})
}

// apply stores a room's state as its computer sent it.
func (c *RoomsController) apply(sid string, r agentproto.Room) *RoomEntry {
	st := c.server(sid)
	e := st.rooms[r.ID]
	if e == nil {
		e = &RoomEntry{Key: c.host.QualifyServerEntityID(sid, r.ID), ServerID: sid}
		st.rooms[r.ID] = e
	}
	e.Room, e.sent, e.Starting = c.named(sid, r), r, false
	e.again.answered()
	if e.watched {
		c.fetchRecords(e)
	}
	return e
}

// named is a room of the computer sid with the ids the app uses. A member's
// chat is on the computer that runs its agent.
func (c *RoomsController) named(sid string, r agentproto.Room) agentproto.Room {
	if r.ProjectID != "" {
		r.ProjectID = c.host.QualifyServerEntityID(sid, r.ProjectID)
	}
	home := r.Home
	if home != "" {
		r.Home = c.host.QualifyServerEntityID(sid, home)
	}
	r.Members = slices.Clone(r.Members)
	for i, m := range r.Members {
		if m.SessionID == "" {
			continue
		}
		at := sid
		if m.ChatHost != "" {
			at = c.host.ServerIDForDevice(m.ChatHost)
		}
		r.Members[i].SessionID = c.host.QualifyServerEntityID(at, m.SessionID)
		if m.SessionID == home {
			r.Home = r.Members[i].SessionID
		}
	}
	return r
}

// HandleServerEvent applies agent_room_changed from a computer. It reports
// whether something on screen may have changed.
func (c *RoomsController) HandleServerEvent(serverID string, raw json.RawMessage) bool {
	var r agentproto.Room
	if json.Unmarshal(raw, &r) != nil || strings.TrimSpace(r.ID) == "" {
		return false
	}
	sid := c.host.NormalizeServerID(serverID)
	if r.State == agentproto.RoomStateDeleted {
		if st := c.servers[sid]; st != nil {
			delete(st.rooms, r.ID)
		}
	} else {
		c.apply(sid, r)
	}
	c.changed()
	return true
}

// Rooms lists every known room, the most recently changed first. One that is
// still starting is not a room yet.
func (c *RoomsController) Rooms() []*RoomEntry {
	return slices.DeleteFunc(c.Shown(), func(e *RoomEntry) bool { return e.Starting })
}

// Shown lists the rooms as Rooms does, with those still starting: a list shows
// them from the moment the person sent their first message.
func (c *RoomsController) Shown() []*RoomEntry {
	if c == nil {
		return nil
	}
	c.syncConnections()
	var out []*RoomEntry
	for _, st := range c.servers {
		for _, e := range st.rooms {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b *RoomEntry) int {
		if d := cmp.Compare(b.ChangedMs, a.ChangedMs); d != 0 {
			return d
		}
		return cmp.Compare(a.Key, b.Key)
	})
	return out
}

// Room finds a room by its key. Like Rooms, it loads the rooms of a newly
// connected computer: a Bot's card may be the only thing that shows a room.
func (c *RoomsController) Room(key string) (*RoomEntry, bool) {
	if c == nil || strings.TrimSpace(key) == "" {
		return nil, false
	}
	c.syncConnections()
	sid, raw := c.host.SplitServerEntityID(key)
	st := c.servers[c.host.NormalizeServerID(sid)]
	if st == nil {
		return nil, false
	}
	e := st.rooms[raw]
	return e, e != nil
}

// ForSession finds the room a session is a member of, and its member.
// Members that left count, so a former member's session still names it.
func (c *RoomsController) ForSession(sessionID string) (*RoomEntry, agentproto.RoomMember, bool) {
	if c == nil || sessionID == "" {
		return nil, agentproto.RoomMember{}, false
	}
	var best *RoomEntry
	var bestMem agentproto.RoomMember
	for _, st := range c.servers {
		for _, e := range st.rooms {
			for _, m := range e.Members {
				if m.SessionID != sessionID {
					continue
				}
				if best == nil || (e.Live() && !best.Live()) || (e.Live() == best.Live() && e.ChangedMs > best.ChangedMs) {
					best, bestMem = e, m
				}
			}
		}
	}
	return best, bestMem, best != nil
}

// WorksIn finds the hive a chat is in now: one that has not ended and that the
// chat has not left. Such a chat starts no other hive.
func (c *RoomsController) WorksIn(sessionID string) (*RoomEntry, bool) {
	if c == nil || sessionID == "" {
		return nil, false
	}
	for _, st := range c.servers {
		for _, e := range st.rooms {
			if e.State == agentproto.RoomStateEnded {
				continue
			}
			for _, m := range e.Members {
				if m.SessionID == sessionID && !m.Left {
					return e, true
				}
			}
		}
	}
	return nil, false
}

// ForHome finds the group a chat became: the room whose home is the
// session and that has not ended. An ended room hands the chat back to its
// own transcript (docs/specs/hive.md 3).
func (c *RoomsController) ForHome(sessionID string) (*RoomEntry, bool) {
	if c == nil || sessionID == "" {
		return nil, false
	}
	var best *RoomEntry
	for _, st := range c.servers {
		for _, e := range st.rooms {
			if e.Home != sessionID || e.State == agentproto.RoomStateEnded {
				continue
			}
			if best == nil || e.OpenedAtMs > best.OpenedAtMs {
				best = e
			}
		}
	}
	return best, best != nil
}

// Watch has the room's records loaded and kept current while something
// shows it.
func (c *RoomsController) Watch(key string) {
	e, ok := c.Room(key)
	if !ok {
		return
	}
	e.watched = true
	c.fetchRecords(e)
}

// fetchRecords reads the records the app has not read yet, a frame at a time.
func (c *RoomsController) fetchRecords(e *RoomEntry) {
	if e.loading || e.Starting || e.again.waiting || e.ReadSeq >= e.LastSeq && !e.drafted {
		return
	}
	e.loading = true
	after := e.ReadSeq
	if e.drafted {
		after = 0
	}
	var out agentproto.RoomDelta
	c.call(e.ServerID, "agent.room.delta", 30*time.Second, map[string]any{"room_id": e.ID, "after_seq": after}, &out, func(err error) {
		e.loading = false
		if err != nil {
			if !errors.Is(err, ErrRoomHostOffline) {
				// What shows the room asks with the next frame.
				e.again.failed(c.host.PostUIUpdate, "room", c.host.InvalidateAllWindows)
			}
			return
		}
		if e.drafted && len(out.Records) > 0 {
			e.Records, e.ReadSeq, e.drafted = nil, 0, false
		}
		for _, rec := range out.Records {
			if rec.Seq > e.ReadSeq {
				e.Records = append(e.Records, rec)
				e.ReadSeq = rec.Seq
			}
		}
		if out.Room != nil {
			c.apply(e.ServerID, *out.Room)
		}
		c.changed()
		if len(out.Records) > 0 {
			c.fetchRecords(e)
		}
	})
}

// Expect shows the room in asks for before its computer has opened it: the
// person's message and the members on their way. Open is called next; the
// computer's own word then takes its place, or it goes when that fails.
func (c *RoomsController) Expect(in RoomOpenRequest, nowMs int64) *RoomEntry {
	sid, _ := c.openPayload(in)
	mode := in.Mode
	if mode == "" {
		mode = agentproto.RoomModeSplit
	}
	members := in.With
	if in.SessionID != "" {
		members = append([]RoomWith{in.Opener}, members...)
	}
	r := agentproto.Room{
		ID: in.ID, ProjectID: in.ProjectID, Title: in.Title, Goal: in.Goal, Mode: mode, State: agentproto.RoomStateWorking,
		Home: in.SessionID, OpenedAtMs: nowMs, ChangedMs: nowMs,
	}
	if r.Title == "" {
		r.Title = agentproto.RoomTitle(in.Goal)
	}
	records := []agentproto.RoomRecord{{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordOpen, Open: &agentproto.RoomOpen{Title: r.Title, Goal: in.Goal, Mode: mode}}}
	for i, w := range members {
		m := agentproto.RoomMember{ID: "m" + strconv.Itoa(i+1), Name: w.Name, Agent: w.Agent, Model: w.Model}
		if i == 0 {
			m.SessionID, r.Lead, r.Opener = in.SessionID, m.ID, m.ID
		}
		r.Members = append(r.Members, m)
		records = append(records, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMember, Member: &m})
	}
	for i := range records {
		records[i].Seq, records[i].AtMs = int64(i+1), nowMs
	}
	r.LastSeq = int64(len(records))
	e := &RoomEntry{
		Room: r, Key: c.host.QualifyServerEntityID(sid, in.ID), ServerID: sid,
		Records: records, ReadSeq: r.LastSeq, Starting: true, drafted: true,
	}
	c.server(sid).rooms[in.ID] = e
	c.changed()
	return e
}

// Open opens a room for the person on the computer of the project.
func (c *RoomsController) Open(in RoomOpenRequest, onDone func(*RoomEntry, error)) {
	sid, payload := c.openPayload(in)
	var out struct {
		Room agentproto.Room `json:"room"`
	}
	c.call(sid, "agent.room.open", 60*time.Second, payload, &out, func(err error) {
		rooms := c.server(sid).rooms
		if err != nil {
			e := rooms[in.ID]
			switch {
			case e != nil && !e.Starting:
				// The answer got lost, but the computer has told of the room.
				err = nil
			case e != nil:
				delete(rooms, in.ID)
				c.changed()
				e = nil
			}
			if onDone != nil {
				onDone(e, err)
			}
			return
		}
		if e := rooms[in.ID]; e != nil && e.Starting && out.Room.ID != in.ID {
			// A computer with an older Kong gives the room an id of its own.
			delete(rooms, in.ID)
		}
		e := c.apply(sid, out.Room)
		c.changed()
		if onDone != nil {
			onDone(e, nil)
		}
	})
}

// RoomOpenRequest is a room the person starts. ProjectID and SessionID are
// app ids.
type RoomOpenRequest struct {
	// ID is the room's id, picked here so that its members show with their
	// names before it is open (agentproto.NewRoomID).
	ID        string
	ProjectID string
	SessionID string
	Title     string
	Goal      string
	Mode      string
	Files     string
	With      []RoomWith
	// KeepGoing also sets the job as a Goal on the lead.
	KeepGoing bool
	// RuntimeMode is the permission mode of the members of a fresh room; one
	// that opens from a chat has the chat's.
	RuntimeMode string
	// Issue is the task a fresh room works on.
	Issue *agentproto.IssueRef
	// Opener is the chat's own agent, the first member of a room that opens
	// from a chat. Its computer knows it; it is only for Expect.
	Opener RoomWith
}

// RoomWith is one member asked for: an agent on a computer, by its name or
// host id, or on the project's.
type RoomWith struct {
	Agent           string `json:"agent,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	ServiceTier     string `json:"service_tier,omitempty"`
	Name            string `json:"name,omitempty"`
	Computer        string `json:"computer,omitempty"`
}

func (c *RoomsController) openPayload(in RoomOpenRequest) (string, map[string]any) {
	sid := ""
	payload := map[string]any{"title": in.Title, "goal": in.Goal, "with": in.With}
	if in.ID != "" {
		payload["id"] = in.ID
	}
	if in.KeepGoing {
		payload["keep_going"] = true
	}
	if in.RuntimeMode != "" {
		payload["runtime_mode"] = in.RuntimeMode
	}
	if in.Issue != nil {
		payload["issue"] = in.Issue
	}
	if in.SessionID != "" {
		sid, payload["session_id"] = c.host.SplitServerEntityID(in.SessionID)
	}
	if in.ProjectID != "" {
		sid, payload["project_id"] = c.host.SplitServerEntityID(in.ProjectID)
	}
	if in.Mode != "" {
		payload["mode"] = in.Mode
	}
	if in.Files != "" {
		payload["files"] = in.Files
	}
	return c.host.NormalizeServerID(sid), payload
}

// Say posts the person's message, to the room or to one member.
func (c *RoomsController) Say(key, to, text string, onDone func(error)) {
	c.roomCall(key, "agent.room.say", map[string]any{"text": text, "to": to}, onDone)
}

// AddTask puts a task the person wrote on the list.
func (c *RoomsController) AddTask(key, title, details string, onDone func(error)) {
	c.roomCall(key, "agent.room.task", map[string]any{"action": "add", "tasks": []agentproto.RoomTaskAdd{{Title: title, Details: details}}}, onDone)
}

// Assign gives a free task to a member.
func (c *RoomsController) Assign(key, task, member string, onDone func(error)) {
	c.roomCall(key, "agent.room.task", map[string]any{"action": "assign", "task": task, "member": member}, onDone)
}

// Answer answers a member's question on a task.
func (c *RoomsController) Answer(key, task, answer string, onDone func(error)) {
	c.roomCall(key, "agent.room.task", map[string]any{"action": "answer", "task": task, "answer": answer}, onDone)
}

// Invite adds members.
func (c *RoomsController) Invite(key string, with []RoomWith, onDone func(error)) {
	c.roomCall(key, "agent.room.members", map[string]any{"action": "invite", "with": with}, onDone)
}

// Remove takes a member out of the room.
func (c *RoomsController) Remove(key, member string, onDone func(error)) {
	c.roomCall(key, "agent.room.members", map[string]any{"action": "remove", "member": member}, onDone)
}

// Pause stops the room until the person lets it go on.
func (c *RoomsController) Pause(key string, onDone func(error)) {
	c.roomCall(key, "agent.room.pause", map[string]any{}, onDone)
}

// Resume lets a paused room go on.
func (c *RoomsController) Resume(key string, onDone func(error)) {
	c.roomCall(key, "agent.room.resume", map[string]any{}, onDone)
}

// End ends the room for good.
func (c *RoomsController) End(key string, onDone func(error)) {
	c.roomCall(key, "agent.room.end", map[string]any{}, onDone)
}

// Delete deletes the room. Its computer archives the chats Kong started for
// its members; the chat that opened it stays.
func (c *RoomsController) Delete(key string, onDone func(error)) {
	e, ok := c.Room(key)
	if !ok {
		onDone(ErrRoomHostOffline)
		return
	}
	sid, id := e.ServerID, e.ID
	var out struct {
		OK bool `json:"ok"`
	}
	c.call(sid, "agent.room.delete", 60*time.Second, map[string]any{"room_id": id}, &out, func(err error) {
		if err == nil {
			if st := c.servers[sid]; st != nil {
				delete(st.rooms, id)
			}
			c.changed()
		}
		onDone(err)
	})
}

// Diff reads what the room changed on its branch.
func (c *RoomsController) Diff(key string, onDone func(agentproto.RoomDiff, error)) {
	e, ok := c.Room(key)
	if !ok {
		onDone(agentproto.RoomDiff{}, ErrRoomHostOffline)
		return
	}
	var out agentproto.RoomDiff
	c.call(e.ServerID, "agent.room.diff", 30*time.Second, map[string]any{"room_id": e.ID}, &out, func(err error) {
		onDone(out, err)
	})
}

// RoomBringResult is how bringing the room's work into the person's branch went.
type RoomBringResult struct {
	Commit    string   `json:"commit"`
	Files     []string `json:"files"`
	Conflicts []string `json:"conflicts"`
}

// Bring merges the room branch into the branch the room started from.
func (c *RoomsController) Bring(key string, onDone func(RoomBringResult, error)) {
	e, ok := c.Room(key)
	if !ok {
		onDone(RoomBringResult{}, ErrRoomHostOffline)
		return
	}
	var out RoomBringResult
	c.call(e.ServerID, "agent.room.bring", 2*time.Minute, map[string]any{"room_id": e.ID}, &out, func(err error) {
		onDone(out, err)
	})
}

// roomCall runs a call on a room and applies the room it returns at once,
// so the screen does not wait for the broadcast.
func (c *RoomsController) roomCall(key, method string, payload map[string]any, onDone func(error)) {
	e, ok := c.Room(key)
	if !ok {
		if onDone != nil {
			onDone(ErrRoomHostOffline)
		}
		return
	}
	payload["room_id"] = e.ID
	var out struct {
		Room *agentproto.Room `json:"room"`
	}
	c.call(e.ServerID, method, 60*time.Second, payload, &out, func(err error) {
		if err == nil && out.Room != nil && out.Room.ID != "" {
			c.apply(e.ServerID, *out.Room)
			c.changed()
		}
		if onDone != nil {
			onDone(err)
		}
	})
}

func (c *RoomsController) call(serverID, method string, timeout time.Duration, in, out any, deliver func(error)) {
	sid := c.host.NormalizeServerID(serverID)
	if !c.host.HasControlBackendFor(sid) {
		if deliver != nil {
			deliver(ErrRoomHostOffline)
		}
		return
	}
	c.host.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		err := c.host.CallServerNode(ctx, sid, method, in, out)
		c.host.PostUIUpdate(func() {
			if deliver != nil {
				deliver(err)
			}
			c.host.InvalidateAllWindows()
		})
	})
}

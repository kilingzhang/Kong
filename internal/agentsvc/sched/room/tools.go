//go:build !ios && !android

package room

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// Tool names, as ctrlmcp declares them (docs/specs/hive.md 6).
const (
	ToolOpen   = "room_open"
	ToolInvite = "room_invite"
	ToolSay    = "room_say"
	ToolTask   = "room_task"
	ToolRead   = "room_read"
)

// Message rate limit per member (docs/specs/hive.md 4.3).
const (
	sayLimit  = 20
	sayWindow = 10 * time.Second
)

// workKinds are the model slots Kong fills a member from.
var workKinds = []string{
	agentproto.ProfileSlotResearcher,
	agentproto.ProfileSlotExecutor,
	agentproto.ProfileSlotPlanner,
	agentproto.ProfileSlotVerifier,
}

// readPage is how many messages room_read returns at a time.
const readPage = 30

// ErrDenied is returned when a session may not do what it asked.
var ErrDenied = errors.New("room: not allowed")

// With is one member asked for: an agent with a model, or a kind of work for
// Kong to fill from the user's settings.
type With struct {
	Agent    string `json:"agent,omitempty"`
	Model    string `json:"model,omitempty"`
	Work     string `json:"work,omitempty"`
	Name     string `json:"name,omitempty"`
	Computer string `json:"computer,omitempty"`
}

// MemberStarter starts the session of a member Kong adds, in the caller's
// project, never with a looser permission mode than the caller's.
type MemberStarter func(ctx context.Context, caller agentproto.Session, w With, title string) (agentproto.Session, error)

// HandleTool runs a room tool for the session that called it.
func (m *Module) HandleTool(ctx context.Context, callerSessionID, tool string, args json.RawMessage) (json.RawMessage, error) {
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	switch tool {
	case ToolOpen:
		return m.toolOpen(ctx, callerSessionID, args)
	case ToolInvite:
		return m.toolInvite(ctx, callerSessionID, args)
	case ToolSay:
		return m.toolSay(ctx, callerSessionID, args)
	case ToolTask:
		return m.toolTask(ctx, callerSessionID, args)
	case ToolRead:
		return m.toolRead(callerSessionID, args)
	}
	return nil, fmt.Errorf("room: unknown tool %q", tool)
}

func decode(args json.RawMessage, into any) error {
	dec := json.NewDecoder(strings.NewReader(string(args)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return fmt.Errorf("room: %w", err)
	}
	return nil
}

func (m *Module) toolOpen(ctx context.Context, callerID string, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Title    string   `json:"title"`
		Goal     string   `json:"goal"`
		With     []With   `json:"with"`
		Mode     string   `json:"mode"`
		Starters []string `json:"starters"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if m.host == nil || m.startMember == nil {
		return nil, errors.New("room: rooms are not available here")
	}
	caller, _, ok := m.host.FindSession(callerID)
	if !ok {
		return nil, errors.New("room: only a session opens a room")
	}
	if caller.Schedulers.Room != nil {
		return nil, fmt.Errorf("%w: this session is in a room already", ErrDenied)
	}
	if caller.IsHiddenChild() || caller.ActsAsBot() || caller.BotID != "" {
		return nil, fmt.Errorf("%w: only a chat of the person's opens a room", ErrDenied)
	}
	if len(in.With) == 0 {
		return nil, errors.New("room: name at least one member to work with")
	}
	sel := caller.EffectiveUserSelection()
	specs := []MemberSpec{{SessionID: caller.ID, Agent: agentproto.EngineForProfile(sel), Model: sel.Model}}
	started, err := m.startMembers(ctx, caller, in.With, in.Title)
	if err != nil {
		return nil, err
	}
	specs = append(specs, started...)
	room, err := m.Open(ctx, OpenOptions{
		ProjectID: caller.ProjectID,
		Title:     in.Title,
		Goal:      in.Goal,
		Mode:      in.Mode,
		Members:   specs,
		Starters:  in.Starters,
		By:        agentproto.RoomAuthorKong,
		Caller:    caller.ID,
	})
	if err != nil {
		return nil, err
	}
	return m.reply(room.ID, "m1", fmt.Sprintf("Opened room %q (%s). You are the opener.", room.Title, room.ID), true)
}

// startMembers starts a session for each member asked for, naming none yet.
func (m *Module) startMembers(ctx context.Context, caller agentproto.Session, with []With, title string) ([]MemberSpec, error) {
	var out []MemberSpec
	for _, w := range with {
		if strings.TrimSpace(w.Computer) != "" {
			return nil, errors.New("room: members on other computers are not supported yet")
		}
		if w.Work = strings.TrimSpace(w.Work); w.Work != "" && !slices.Contains(workKinds, w.Work) {
			return nil, fmt.Errorf("room: work is one of %s", strings.Join(workKinds, ", "))
		}
		sess, err := m.startMember(ctx, caller, w, title)
		if err != nil {
			return nil, fmt.Errorf("room: start a member: %w", err)
		}
		sel := sess.EffectiveUserSelection()
		out = append(out, MemberSpec{SessionID: sess.ID, Name: w.Name, Agent: agentproto.EngineForProfile(sel), Model: sel.Model, Work: w.Work, Retitle: true})
	}
	return out, nil
}

func (m *Module) toolInvite(ctx context.Context, callerID string, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		With []With `json:"with"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	roomID, member, err := m.callerMember(callerID)
	if err != nil {
		return nil, err
	}
	caller, _, _ := m.host.FindSession(callerID)
	room, _ := m.Room(roomID)
	specs, err := m.startMembers(ctx, caller, in.With, room.Title)
	if err != nil {
		return nil, err
	}
	added, err := m.Invite(ctx, roomID, member, specs)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, a := range added {
		names = append(names, a.Name)
	}
	return m.reply(roomID, member, "Added "+strings.Join(names, ", ")+".", false)
}

func (m *Module) toolSay(ctx context.Context, callerID string, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Text  string   `json:"text"`
		To    string   `json:"to"`
		Task  string   `json:"task"`
		Files []string `json:"files"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	roomID, member, err := m.callerMember(callerID)
	if err != nil {
		return nil, err
	}
	if err := m.allowSay(roomID, member); err != nil {
		return nil, err
	}
	say := agentproto.RoomSay{Text: in.Text, Task: in.Task}
	if to := strings.TrimSpace(in.To); to != "" {
		if strings.EqualFold(to, agentproto.RoomAuthorPerson) || strings.EqualFold(to, "person") {
			say.To = agentproto.RoomAuthorPerson
		} else if say.To = m.memberID(roomID, to); say.To == "" {
			return nil, fmt.Errorf("room: nobody called %s is in the room", to)
		}
	}
	for _, p := range in.Files {
		say.Files = append(say.Files, agentproto.RoomFile{Name: filepath.Base(p), Path: p})
	}
	if err := m.Say(ctx, roomID, member, say); err != nil {
		return nil, err
	}
	return m.reply(roomID, member, "Said.", false)
}

// allowSay holds a member to its message rate.
func (m *Module) allowSay(roomID, member string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	lr := m.rooms[roomID]
	if lr == nil {
		return ErrNoRoom
	}
	now := m.now()
	recent := lr.said[member][:0]
	for _, at := range lr.said[member] {
		if now.Sub(at) < sayWindow {
			recent = append(recent, at)
		}
	}
	if len(recent) >= sayLimit {
		lr.said[member] = recent
		return fmt.Errorf("room: at most %d messages in %s; wait a moment", sayLimit, sayWindow)
	}
	lr.said[member] = append(recent, now)
	return nil
}

func (m *Module) toolTask(ctx context.Context, callerID string, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Action string `json:"action"`
		Tasks  []struct {
			Title          string   `json:"title"`
			Details        string   `json:"details"`
			Steps          []string `json:"steps"`
			Needs          []string `json:"needs"`
			For            string   `json:"for"`
			Changes        []string `json:"changes"`
			ChangesNothing bool     `json:"changes_nothing"`
		} `json:"tasks"`
		Task     string                `json:"task"`
		Step     string                `json:"step"`
		Steps    []agentproto.RoomStep `json:"steps"`
		Result   string                `json:"result"`
		Reason   string                `json:"reason"`
		Question string                `json:"question"`
		Options  []string              `json:"options"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	roomID, member, err := m.callerMember(callerID)
	if err != nil {
		return nil, err
	}
	if in.Action == "add" {
		if len(in.Tasks) == 0 {
			return nil, errors.New("room: add needs tasks")
		}
		var adds []agentproto.RoomTaskAdd
		for _, t := range in.Tasks {
			add := agentproto.RoomTaskAdd{Title: t.Title, Details: t.Details, Steps: t.Steps, Needs: t.Needs, Changes: t.Changes, ChangesNothing: t.ChangesNothing}
			if t.For != "" {
				if add.For = m.memberID(roomID, t.For); add.For == "" {
					return nil, fmt.Errorf("room: nobody called %s is in the room", t.For)
				}
			}
			adds = append(adds, add)
		}
		ids, err := m.AddTasks(ctx, roomID, member, adds)
		if err != nil {
			return nil, err
		}
		return m.reply(roomID, member, "Added "+strings.Join(ids, ", ")+".", false)
	}
	task := strings.TrimSpace(in.Task)
	if task == "" {
		task = m.defaultTask(roomID, member, in.Action)
		if task == "" {
			return m.reply(roomID, member, "You named no task, and there is none to pick for you. Your situation is below; if there is nothing for you, end your turn.", false)
		}
	}
	c := agentproto.RoomTaskChange{Task: task}
	switch in.Action {
	case "take":
		c.Action = agentproto.RoomTaskTake
	case "step":
		c.Action, c.Step, c.Steps = agentproto.RoomTaskStep, in.Step, in.Steps
	case "done":
		c.Action, c.Result = agentproto.RoomTaskFinish, in.Result
	case "drop":
		c.Action, c.Reason = agentproto.RoomTaskDrop, in.Reason
	case "ask":
		c.Action, c.Question, c.Options = agentproto.RoomTaskAsk, in.Question, in.Options
	default:
		return nil, fmt.Errorf("room: unknown action %q", in.Action)
	}
	if err := m.ChangeTask(ctx, roomID, member, c); err != nil {
		return nil, err
	}
	what := map[string]string{"take": "Took", "step": "Noted the step on", "done": "Finished", "drop": "Gave back", "ask": "Asked the person about"}[in.Action]
	note := ""
	if in.Action == "ask" {
		note = " You are told when they answer; meanwhile you may take other work or end your turn."
	}
	return m.reply(roomID, member, fmt.Sprintf("%s %s.%s", what, task, note), false)
}

// defaultTask is the task a member means when it names none: the one it
// holds, or for take the one offered to it.
func (m *Module) defaultTask(roomID, member, action string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	lr := m.rooms[roomID]
	if lr == nil {
		return ""
	}
	if action == "take" {
		for task, to := range lr.offer {
			if to == member {
				return task
			}
		}
		return ""
	}
	for _, t := range lr.state.tasks {
		if t.Holder == member && (t.State == agentproto.RoomTaskDoing || (action == "drop" && t.State == agentproto.RoomTaskAsking)) {
			return t.ID
		}
	}
	return ""
}

func (m *Module) toolRead(callerID string, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Task   string `json:"task"`
		Seq    int64  `json:"seq"`
		Before int64  `json:"before"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	roomID, member, err := m.callerMember(callerID)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return nil, ErrNoRoom
	}
	s := lr.state.Clone()
	m.mu.Unlock()

	if in.Task != "" {
		t, ok := s.task(in.Task)
		if !ok {
			return nil, fmt.Errorf("room: no task %s", in.Task)
		}
		return json.Marshal(map[string]any{"task": taskForMember(s, member, *t)})
	}
	if in.Seq > 0 {
		rows, err := m.db.LoadRoomRecords(roomID, in.Seq-1, 1)
		if err != nil || len(rows) == 0 {
			return nil, fmt.Errorf("room: no message #%d", in.Seq)
		}
		rec, err := DecodeRecord(rows[0])
		if err != nil {
			return nil, err
		}
		if rec.Kind == agentproto.RoomRecordSay && rec.Say.To != "" && rec.Say.To != member && rec.Author != member {
			return nil, fmt.Errorf("%w: #%d was between others", ErrDenied, in.Seq)
		}
		text := fullLine(s, member, rec)
		return json.Marshal(map[string]any{"seq": rec.Seq, "text": text})
	}
	end := s.lastSeq
	if in.Before > 0 && in.Before-1 < end {
		end = in.Before - 1
	}
	start := max(end-readPage*3, 0) // scan a little more: some records tell this member nothing
	rows, err := m.db.LoadRoomRecords(roomID, start, int(end-start))
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, row := range rows {
		rec, err := DecodeRecord(row)
		if err != nil {
			continue
		}
		if line := newsLine(s, member, rec); line != "" {
			lines = append(lines, fmt.Sprintf("#%d %s", rec.Seq, line))
		}
	}
	if len(lines) > readPage {
		lines = lines[len(lines)-readPage:]
	}
	out := map[string]any{"messages": lines}
	if start > 0 {
		out["older"] = fmt.Sprintf("room_read before %d", start+1)
	}
	return json.Marshal(out)
}

// fullLine is one record with nothing cut.
func fullLine(s *State, member string, rec agentproto.RoomRecord) string {
	if rec.Kind == agentproto.RoomRecordSay {
		return fmt.Sprintf("#%d %s: %s", rec.Seq, displayName(s, rec.Author), rec.Say.Text)
	}
	if rec.Kind == agentproto.RoomRecordTask && rec.Task.Action == agentproto.RoomTaskFinish {
		return fmt.Sprintf("#%d %s finished %s: %s", rec.Seq, displayName(s, rec.Author), rec.Task.Task, rec.Task.Result)
	}
	return fmt.Sprintf("#%d %s", rec.Seq, newsLine(s, member, rec))
}

// taskForMember shows a task to a member: its details only when the member
// holds it or may take it (docs/specs/hive.md 4.2).
func taskForMember(s *State, member string, t agentproto.RoomTask) agentproto.RoomTask {
	t = cloneTask(t)
	mayTake := t.State == agentproto.RoomTaskOpen && (t.For == "" || t.For == member)
	if t.Holder != member && !mayTake {
		t.Details = ""
	}
	return t
}

// callerMember is the room and member a calling session is.
func (m *Module) callerMember(sessionID string) (string, string, error) {
	roomID, member, ok := m.RoomOf(sessionID)
	if !ok {
		return "", "", fmt.Errorf("%w: this session is in no room", ErrDenied)
	}
	return roomID, member, nil
}

// memberID finds a present member by name or id.
func (m *Module) memberID(roomID, ref string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	lr := m.rooms[roomID]
	if lr == nil {
		return ""
	}
	ref = strings.TrimPrefix(strings.TrimSpace(ref), "@")
	if ids := m.resolveLocked(lr, []string{ref}); len(ids) > 0 {
		return ids[0]
	}
	return ""
}

// reply is a tool's answer: what happened, then the member's situation as
// its next turn would see it, which counts as read.
func (m *Module) reply(roomID, member, what string, withRules bool) (json.RawMessage, error) {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return json.Marshal(map[string]any{"result": what})
	}
	after := lr.reads[member]
	m.mu.Unlock()
	var unread []agentproto.RoomRecord
	if rows, err := m.db.LoadRoomRecords(roomID, after, 0); err == nil {
		for _, row := range rows {
			if rec, err := DecodeRecord(row); err == nil {
				unread = append(unread, rec)
			}
		}
	}
	m.mu.Lock()
	var text string
	var readTo int64
	if withRules {
		text, readTo = brief(lr, member, unread)
	} else {
		text, readTo = situation(lr, member, unread)
	}
	var save map[string]int64
	if readTo > lr.reads[member] {
		lr.reads[member] = readTo
		save = map[string]int64{member: readTo}
	}
	m.mu.Unlock()
	if save != nil {
		_ = m.db.SaveRoomReads(roomID, save)
	}
	return json.Marshal(map[string]any{"result": what, "room": text})
}

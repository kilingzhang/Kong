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

// openInput is what room_open takes.
type openInput struct {
	Title    string   `json:"title"`
	Goal     string   `json:"goal"`
	With     []With   `json:"with"`
	Mode     string   `json:"mode"`
	Files    string   `json:"files"`
	Starters []string `json:"starters"`
	// ProjectID is for a bot, whose chat is in no project of the person's.
	ProjectID string `json:"project_id"`
}

func (m *Module) toolOpen(ctx context.Context, callerID string, args json.RawMessage) (json.RawMessage, error) {
	var in openInput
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
	if caller.ActsAsBot() {
		return m.botOpen(ctx, caller, in)
	}
	if p := strings.TrimSpace(in.ProjectID); p != "" && p != caller.ProjectID {
		return nil, fmt.Errorf("%w: a room opens in your own project", ErrDenied)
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
	if err := m.checkFiles(in.Files, in.Mode); err != nil {
		return nil, err
	}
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
		Files:     in.Files,
		Members:   specs,
		Starters:  in.Starters,
		By:        agentproto.RoomAuthorKong,
		Caller:    caller.ID,
		From:      caller.ID,
	})
	if err != nil {
		return nil, err
	}
	what := fmt.Sprintf("Opened room %q (%s). You are the opener.", room.Title, room.ID)
	if room.Files == agentproto.RoomFilesOwn {
		what = fmt.Sprintf("Opened room %q (%s) on its own branch %s. You are the opener.", room.Title, room.ID, room.Branch)
	}
	if m.joiningNow(room.ID, "m1") {
		// This turn cannot use the room's tools; the next one gets them,
		// with the room's brief.
		next := "to split the job"
		if room.Mode == agentproto.RoomModeEach {
			next = "to work out your answer"
		}
		where := ""
		if room.Files == agentproto.RoomFilesOwn {
			where = " It still runs in the project folder, not in your own copy, so change no files in it."
		}
		return json.Marshal(map[string]any{"result": fmt.Sprintf("%s This turn does not have the room's tools (room_task, room_say, room_read) yet.%s End your turn now, with nothing more for the room: Kong wakes you at once with them and the room's brief %s.", what, where, next)})
	}
	return m.reply(room.ID, "m1", what, true)
}

// joiningNow reports whether a member's running turn opened its room.
func (m *Module) joiningNow(roomID, member string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	lr := m.rooms[roomID]
	return lr != nil && lr.joining[member]
}

// startMembers starts a session for each member asked for, naming none yet.
func (m *Module) startMembers(ctx context.Context, caller agentproto.Session, with []With, title string) ([]MemberSpec, error) {
	var out []MemberSpec
	for _, w := range with {
		if w.Work = strings.TrimSpace(w.Work); w.Work != "" && !slices.Contains(workKinds, w.Work) {
			return nil, fmt.Errorf("room: work is one of %s", strings.Join(workKinds, ", "))
		}
		computer, computerName := "", ""
		if ref := strings.TrimSpace(w.Computer); ref != "" {
			if m.computers == nil {
				return nil, errors.New("room: members on other computers are not available here")
			}
			id, name, local, err := m.computers.Resolve(ref)
			if err != nil {
				return nil, fmt.Errorf("room: %w", err)
			}
			if !local {
				if !m.computers.Reachable(id) {
					return nil, fmt.Errorf("room: %s is out of reach now", name)
				}
				computer, computerName = id, name
			}
		}
		w.Computer = computer
		sess, err := m.startMember(ctx, caller, w, title)
		if err != nil {
			return nil, fmt.Errorf("room: start a member: %w", err)
		}
		sel := sess.EffectiveUserSelection()
		out = append(out, MemberSpec{SessionID: sess.ID, Name: w.Name, Agent: agentproto.EngineForProfile(sel), Model: sel.Model, Work: w.Work, Computer: computer, ComputerName: computerName, Retitle: true})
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

// sayInput is what room_say takes.
type sayInput struct {
	Text  string   `json:"text"`
	To    string   `json:"to"`
	Task  string   `json:"task"`
	Files []string `json:"files"`
	// Room is for a bot, which is in none of the rooms it opened.
	Room string `json:"room"`
}

func (m *Module) toolSay(ctx context.Context, callerID string, args json.RawMessage) (json.RawMessage, error) {
	var in sayInput
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if bot, ok := m.botCaller(callerID); ok {
		return m.botSay(ctx, bot, in)
	}
	if in.Room != "" {
		return nil, fmt.Errorf("%w: room names a room only for a bot; you speak in your own", ErrDenied)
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
	say.Files = roomFiles(in.Files)
	if err := m.Say(ctx, roomID, member, say); err != nil {
		return nil, err
	}
	return m.reply(roomID, member, "Said.", false)
}

// roomFiles are the files a message shares, by their paths on this computer.
func roomFiles(paths []string) []agentproto.RoomFile {
	var out []agentproto.RoomFile
	for _, p := range paths {
		out = append(out, agentproto.RoomFile{Name: filepath.Base(p), Path: p})
	}
	return out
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
	if in.Action == "done" && m.concludes(roomID, member, task) {
		what, err := m.FinishReview(ctx, roomID, member, in.Result)
		if err != nil {
			return nil, err
		}
		return m.reply(roomID, member, what, false)
	}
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
	note, late, err := m.changeTask(ctx, roomID, member, c)
	if err != nil {
		return nil, err
	}
	if late {
		return m.reply(roomID, member, note, false)
	}
	what := map[string]string{"take": "Took", "step": "Noted the step on", "done": "Finished", "drop": "Gave back", "ask": "Asked the person about"}[in.Action]
	if in.Action == "ask" {
		note = strings.TrimSpace(note + " You are told when they answer; meanwhile you may take other work or end your turn.")
	}
	if note != "" {
		note = " " + note
	}
	return m.reply(roomID, member, fmt.Sprintf("%s %s.%s", what, task, note), false)
}

// concludes reports whether a reviewer's done with task is its conclusion:
// with no task, "review", or a task it does not hold, such as one of the
// done tasks it reviewed, which a model names now and then.
func (m *Module) concludes(roomID, member, task string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	lr := m.rooms[roomID]
	if lr == nil || lr.state.phase != phaseReviewing || lr.state.reviewer != member {
		return false
	}
	if task == "" || task == "review" {
		return true
	}
	t, ok := lr.state.task(task)
	return !ok || t.Holder != member || t.State != agentproto.RoomTaskDoing && t.State != agentproto.RoomTaskAsking
}

// checkFiles checks how a room asked for shares files before any member
// session is started for it.
func (m *Module) checkFiles(files, mode string) error {
	switch files {
	case "", agentproto.RoomFilesShared:
		return nil
	case agentproto.RoomFilesOwn:
		if mode == agentproto.RoomModeEach {
			return errors.New("room: in Each on their own nobody changes files, so there are no own copies")
		}
		if m.copies == nil {
			return errors.New("room: own copies are not available here")
		}
		return nil
	}
	return fmt.Errorf("room: files is own or shared, not %q", files)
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

// readInput is what room_read takes.
type readInput struct {
	Task   string `json:"task"`
	Seq    int64  `json:"seq"`
	Before int64  `json:"before"`
	// Room is for a bot, which is in none of the rooms it opened.
	Room string `json:"room"`
}

func (m *Module) toolRead(callerID string, args json.RawMessage) (json.RawMessage, error) {
	var in readInput
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	roomID, member := "", ""
	if bot, ok := m.botCaller(callerID); ok {
		id, err := m.botRoom(bot, in.Room)
		if err != nil {
			return nil, err
		}
		if in.Task == "" && in.Seq == 0 && in.Before == 0 {
			return m.botOverview(id)
		}
		roomID, member = id, agentproto.RoomAuthorPerson
	} else if in.Room != "" {
		return nil, fmt.Errorf("%w: room names a room only for a bot; you read your own", ErrDenied)
	} else {
		var err error
		if roomID, member, err = m.callerMember(callerID); err != nil {
			return nil, err
		}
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
		if t, ok := s.task(rec.Task.Task); !ok || !s.hidesResult(member, t) {
			return fmt.Sprintf("#%d %s finished %s: %s", rec.Seq, displayName(s, rec.Author), rec.Task.Task, rec.Task.Result)
		}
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
	if s.hidesResult(member, &t) {
		t.Result, t.Notes = "", nil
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
	sessionID := ""
	if mem, ok := lr.state.member(member); ok {
		sessionID = mem.SessionID
	}
	m.mu.Unlock()
	where := ""
	if m.host != nil {
		if sess, _, found := m.host.FindSession(sessionID); found {
			where = sess.WorktreePath
		}
	}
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
		text, readTo = brief(lr, member, where, unread)
	} else {
		text, readTo = situation(lr, member, where, unread)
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

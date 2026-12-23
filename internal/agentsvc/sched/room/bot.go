//go:build !ios && !android

package room

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// A bot opens rooms for the person (docs/specs/hive.md 7.6). Such a room is
// the bot's work: Kong starts every member as a session of the bot's, the bot
// speaks in it for the person, and Kong wakes the bot's chat when the room
// needs the person or comes to an end.

// maxBotNewsRunes cuts one piece of news to the bot; room_read has the rest.
const maxBotNewsRunes = 600

// aBot is a bot and the computer it lives on, empty for this one.
type aBot struct{ id, host string }

// botCaller returns the bot a calling session acts as: its chat or a check-in.
func botCaller(caller Opener) (aBot, bool) {
	return aBot{id: caller.BotID, host: caller.Computer}, caller.ActsAsBot() && caller.BotID != ""
}

func (b aBot) opened(s *State) bool { return s.open.Bot == b.id && s.open.BotHost == b.host }

// botToolElsewhere is the other computer that runs a room tool for a bot here:
// the one that holds the project a new room opens in, or the room it names.
func (m *Module) botToolElsewhere(bot, tool string, args json.RawMessage) string {
	var in struct {
		ProjectID string `json:"project_id"`
		Room      string `json:"room"`
	}
	if json.Unmarshal(args, &in) != nil {
		return ""
	}
	if tool == ToolOpen {
		return m.link.ProjectHost(strings.TrimSpace(in.ProjectID))
	}
	ref, at, live := strings.TrimSpace(in.Room), "", 0
	for _, r := range m.link.BotRooms(bot) {
		if r.ID == ref {
			return r.Computer
		}
		if r.AtWork {
			at, live = r.Computer, live+1
		}
	}
	if ref != "" || live != 1 || len(m.BotRoomLines(bot)) > 0 {
		return ""
	}
	return at
}

// botOpen opens a room for a bot. Kong starts every member it names in the
// project it names; the first one opens the room and splits the job.
func (m *Module) botOpen(ctx context.Context, caller Opener, in openInput) (json.RawMessage, error) {
	project := strings.TrimSpace(in.ProjectID)
	if project == "" {
		return nil, errors.New("room: name the project the job is in with project_id; session_list shows the person's projects")
	}
	if strings.TrimSpace(in.Goal) == "" {
		return nil, errors.New("room: say what the job is")
	}
	if len(in.With) == 0 {
		return nil, errors.New("room: name at least one member to work with")
	}
	if err := m.checkFiles(in.Files, in.Mode); err != nil {
		return nil, err
	}
	starter := caller
	starter.ProjectID = project
	started, err := m.startMembers(ctx, starter, in.With, in.Title)
	if err != nil {
		return nil, err
	}
	room, err := m.Open(ctx, OpenOptions{
		ProjectID: project,
		Title:     in.Title,
		Goal:      in.Goal,
		Mode:      in.Mode,
		Files:     in.Files,
		Members:   started,
		Starters:  in.Starters,
		By:        agentproto.RoomAuthorPerson,
		Bot:       caller.BotID,
		BotHost:   caller.Computer,
	})
	if err != nil {
		return nil, err
	}
	var names []string
	for _, mem := range room.Members {
		names = append(names, mem.Name)
	}
	return json.Marshal(map[string]any{
		"room_id": room.ID,
		"result": fmt.Sprintf("Opened room %q (%s) with %s; %s splits the job. It is your work: the person sees it only as a card in your chat. "+
			"Kong wakes you when it needs the person or comes to an end. room_say with room %q speaks in it for the person, and room_read with room %q shows where it stands.",
			room.Title, room.ID, strings.Join(names, ", "), names[0], room.ID, room.ID),
	})
}

// botRoom is the room a bot names: one it opened. With none named, its one
// room still at work.
func (m *Module) botRoom(bot aBot, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	away := 0
	if m.link != nil && bot.host == "" {
		for _, r := range m.link.BotRooms(bot.id) {
			if r.AtWork {
				away++
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if ref != "" {
		lr := m.rooms[ref]
		if lr == nil {
			return "", ErrNoRoom
		}
		if !bot.opened(lr.state) {
			return "", fmt.Errorf("%w: %s is not a room you opened", ErrDenied, ref)
		}
		return ref, nil
	}
	var live []string
	for id, lr := range m.rooms {
		if bot.opened(lr.state) && lr.state.atWork() {
			live = append(live, id)
		}
	}
	if len(live) != 1 || away > 0 {
		return "", errors.New("room: name the room with room, its id from room_open")
	}
	return live[0], nil
}

// botSay is a bot speaking in its room for the person. A word about a task
// whose holder asked the person answers that question.
func (m *Module) botSay(ctx context.Context, bot aBot, in sayInput) (json.RawMessage, error) {
	roomID, err := m.botRoom(bot, in.Room)
	if err != nil {
		return nil, err
	}
	if err := m.allowSay(roomID, agentproto.RoomAuthorPerson); err != nil {
		return nil, err
	}
	if task := strings.TrimSpace(in.Task); task != "" && strings.TrimSpace(in.To) == "" && m.asksPerson(roomID, task) {
		if err := m.PersonAnswer(ctx, roomID, task, in.Text); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"result": "Answered for the person; its holder goes on."})
	}
	say := agentproto.RoomSay{Text: in.Text, Task: in.Task, Files: roomFiles(in.Files)}
	if err := m.PersonSay(ctx, roomID, in.To, say); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"result": "Said for the person."})
}

// asksPerson reports a task whose holder waits for the person's answer.
func (m *Module) asksPerson(roomID, task string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	lr := m.rooms[roomID]
	if lr == nil {
		return false
	}
	t, ok := lr.state.task(task)
	return ok && t.State == agentproto.RoomTaskAsking
}

// botOverview is where a bot's room stands: its state, members, tasks, and
// latest messages, as the person would see them. withFiles lists the files it
// names, for a bot that has to get them from here.
func (m *Module) botOverview(roomID string, withFiles bool) (json.RawMessage, error) {
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return nil, ErrNoRoom
	}
	s := lr.state.Clone()
	m.mu.Unlock()
	v := s.View()
	var b strings.Builder
	fmt.Fprintf(&b, "Room %q (%s): %s\nGoal: %s\n", v.Title, v.ID, botStateWords(v), v.Goal)
	var members []string
	for _, mem := range v.Members {
		line := fmt.Sprintf("%s (%s", mem.Name, mem.Agent)
		if mem.ComputerName != "" {
			line += ", on " + mem.ComputerName
		}
		if mem.Left {
			line += ", left"
		}
		members = append(members, line+")")
	}
	fmt.Fprintf(&b, "Members: %s\n", strings.Join(members, ", "))
	if len(v.Tasks) > 0 {
		b.WriteString("Tasks:\n")
	}
	for _, t := range v.Tasks {
		fmt.Fprintf(&b, "- %s %q: %s\n", t.ID, t.Title, botTaskWords(s, t))
	}
	if v.Conclusion != "" {
		fmt.Fprintf(&b, "Conclusion: %s\n", v.Conclusion)
	}
	var said []agentproto.RoomRecord
	start := max(s.lastSeq-readPage*3, 0)
	if rows, err := m.db.LoadRoomRecords(roomID, start, int(s.lastSeq-start)); err == nil {
		var lines []string
		for _, row := range rows {
			if rec, err := DecodeRecord(row); err == nil {
				if line := newsLine(s, agentproto.RoomAuthorPerson, rec); line != "" {
					lines, said = append(lines, fmt.Sprintf("#%d %s", rec.Seq, line)), append(said, rec)
				}
			}
		}
		if more := len(lines) - readPage; more > 0 {
			lines, said = lines[more:], said[more:]
		}
		if len(lines) > 0 {
			b.WriteString("Latest, where \"the person\" is also what you said for them:\n" + strings.Join(lines, "\n"))
		}
	}
	out := map[string]any{"room": strings.TrimSpace(b.String())}
	if withFiles {
		out["files"] = filesNamed(s, agentproto.RoomAuthorPerson, said)
	}
	return json.Marshal(out)
}

func botStateWords(v agentproto.Room) string {
	switch v.State {
	case agentproto.RoomStatePaused:
		return "paused: " + v.PausedWhy
	case agentproto.RoomStateReviewing:
		return "the whole is being reviewed"
	case agentproto.RoomStateFinished:
		return "finished"
	case agentproto.RoomStateEnded:
		return "ended by the person"
	}
	return "at work"
}

func botTaskWords(s *State, t agentproto.RoomTask) string {
	who := displayName(s, t.Holder)
	switch t.State {
	case agentproto.RoomTaskDoing:
		if t.Step != "" {
			return fmt.Sprintf("%s is on it (%s)", who, t.Step)
		}
		return who + " is on it"
	case agentproto.RoomTaskAsking:
		q := fmt.Sprintf("%s asks the person: %s", who, t.Question)
		if len(t.Options) > 0 {
			q += " (options: " + strings.Join(t.Options, " / ") + ")"
		}
		return q
	case agentproto.RoomTaskDone:
		return fmt.Sprintf("done by %s: %s", who, firstLine(t.Result))
	}
	if t.Waiting {
		return "nobody can take it; it waits for the person"
	}
	return "free"
}

// botNews is what a batch of records tells the bot that opened the room:
// what is for the person, and the room's end. It is empty when nothing is.
func botNews(s *State, recs []agentproto.RoomRecord) (text string, end bool) {
	task := func(id string) string {
		if t, ok := s.task(id); ok {
			return fmt.Sprintf("%s %q", t.ID, t.Title)
		}
		return id
	}
	var lines []string
	for _, rec := range recs {
		who := displayName(s, rec.Author)
		switch rec.Kind {
		case agentproto.RoomRecordSay:
			if rec.Say.To == agentproto.RoomAuthorPerson && rec.Author != agentproto.RoomAuthorPerson {
				line := fmt.Sprintf("%s to the person: %s", who, agentproto.TruncateRunes(rec.Say.Text, maxBotNewsRunes))
				for _, f := range rec.Say.Files {
					line += fmt.Sprintf(" [file %s: %s]", f.Name, f.Path)
				}
				lines = append(lines, line)
			}
		case agentproto.RoomRecordTask:
			switch c := rec.Task; c.Action {
			case agentproto.RoomTaskAsk:
				line := fmt.Sprintf("%s asks the person about %s: %s", who, task(c.Task), c.Question)
				if len(c.Options) > 0 {
					line += " (options: " + strings.Join(c.Options, " / ") + ")"
				}
				lines = append(lines, line)
			case agentproto.RoomTaskWait:
				lines = append(lines, fmt.Sprintf("Nobody can take %s; it waits for the person", task(c.Task)))
			}
		case agentproto.RoomRecordPause:
			if rec.Pause.On && rec.Pause.By != agentproto.RoomAuthorPerson {
				lines = append(lines, "The room paused: "+rec.Pause.Why+". The person goes on with it in the room's card.")
			}
		case agentproto.RoomRecordTrouble:
			if !rec.Trouble.Clear {
				lines = append(lines, fmt.Sprintf("%s cannot go on: %s", displayName(s, rec.Trouble.Member), rec.Trouble.Why))
			}
		case agentproto.RoomRecordFinished:
			end = true
			if rec.Finished.Ended {
				lines = append(lines, "The person ended the room.")
			} else {
				lines = append(lines, "The room finished. Conclusion: "+rec.Finished.Conclusion)
			}
		}
	}
	if len(lines) == 0 {
		return "", false
	}
	title := s.open.Title
	var b strings.Builder
	fmt.Fprintf(&b, "News from room %q (%s), which you opened:\n- %s\n", title, s.id, strings.Join(lines, "\n- "))
	if end {
		b.WriteString("Tell the person what came of it, in your own words.")
	} else {
		fmt.Fprintf(&b, "Tell the person in your own words. Pass on what they say with room_say and room %q, with task to answer a question.", s.id)
	}
	return b.String(), end
}

// BotRoomLines lists a bot's rooms still at work for its block, so it can
// say how they go without looking.
func (m *Module) BotRoomLines(bot string) []string {
	own := aBot{id: bot}
	m.mu.Lock()
	defer m.mu.Unlock()
	var rooms []agentproto.Room
	for _, lr := range m.rooms {
		if bot != "" && own.opened(lr.state) && lr.state.atWork() {
			rooms = append(rooms, lr.state.View())
		}
	}
	slices.SortFunc(rooms, func(a, b agentproto.Room) int { return cmp.Compare(a.OpenedAtMs, b.OpenedAtMs) })
	var out []string
	for _, v := range rooms {
		out = append(out, botLine(v))
	}
	return out
}

// botLine says where a room stands, for the bot that opened it.
func botLine(v agentproto.Room) string {
	done, asking := 0, 0
	for _, t := range v.Tasks {
		switch t.State {
		case agentproto.RoomTaskDone:
			done++
		case agentproto.RoomTaskAsking:
			asking++
		}
	}
	state := fmt.Sprintf("%s, %d of %d tasks done", botStateWords(v), done, len(v.Tasks))
	if asking > 0 {
		state += fmt.Sprintf(", %d question(s) for the person", asking)
	}
	return fmt.Sprintf("- room %q (%s): %s", v.Title, v.ID, state)
}

func (s *State) atWork() bool { return s.phase != phaseEnded && s.phase != phaseFinished }

// tellBotLocked tells the bot that opened a room what recs have for the
// person. One on another computer also hears where the room stands.
func (m *Module) tellBotLocked(lr *liveRoom, recs []agentproto.RoomRecord) {
	s := lr.state
	if s.open.Bot == "" || m.tellBot == nil {
		return
	}
	news := agentproto.RoomBotNews{BotID: s.open.Bot, RoomID: s.id}
	news.Text, news.End = botNews(s, recs)
	if s.open.BotHost != "" {
		if s.atWork() {
			news.Line = botLine(s.View())
		}
		news.Over = s.phase == phaseEnded
		for _, rec := range recs {
			if rec.Kind == agentproto.RoomRecordSay && news.Text != "" {
				for _, f := range rec.Say.Files {
					news.Files = append(news.Files, f.Path)
				}
			}
		}
	}
	if news.Text == "" && news.Line == lr.botLine && !news.Over {
		return
	}
	lr.botLine = news.Line
	m.tellBot(s.open.BotHost, news)
}

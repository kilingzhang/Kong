//go:build !ios && !android

package room

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"kong/internal/agentproto"
)

// PersonOpen is a room the person opens from the app (docs/specs/hive.md 7.1).
type PersonOpen struct {
	// ID is the id the app gave the room, which shows it while its members
	// are on their way; empty has Kong make one.
	ID        string `json:"id,omitempty"`
	ProjectID string `json:"project_id"`
	// SessionID is the chat the room opens from; it becomes the opener.
	// Empty means Kong starts every member, the first one the opener.
	SessionID   string `json:"session_id,omitempty"`
	Title       string `json:"title"`
	Goal        string `json:"goal"`
	Mode        string `json:"mode,omitempty"`
	Files       string `json:"files,omitempty"`
	With        []With `json:"with"`
	RuntimeMode string `json:"runtime_mode,omitempty"`
	// KeepGoing also sets a Goal on the lead with this job, so it goes on
	// until the job holds (docs/specs/hive.md 4.11).
	KeepGoing bool `json:"keep_going,omitempty"`
	// Issue is the task the room works on when Kong starts its chat. A chat
	// that is there already has its own.
	Issue *agentproto.IssueBinding `json:"issue,omitempty"`
}

// OpenByPerson opens a room for the person, starting the members it names.
func (m *Module) OpenByPerson(ctx context.Context, in PersonOpen) (agentproto.Room, error) {
	if m.host == nil || m.startMember == nil {
		return agentproto.Room{}, errors.New("room: rooms are not available here")
	}
	if strings.TrimSpace(in.Goal) == "" {
		return agentproto.Room{}, errors.New("room: say what the job is")
	}
	if in.ID != "" {
		if !agentproto.ValidRoomID(in.ID) {
			return agentproto.Room{}, fmt.Errorf("room: %q is no id for a room", in.ID)
		}
		if _, known := m.Room(in.ID); known {
			return agentproto.Room{}, fmt.Errorf("room: %s is open already", in.ID)
		}
	}
	// Read the goal before anything starts, so a refusal leaves no sessions.
	keepGoing := ""
	if in.KeepGoing {
		if m.goals == nil {
			return agentproto.Room{}, errors.New("room: goals are not available here")
		}
		objective, _, err := m.goals.Prepare(in.Goal)
		if err != nil {
			return agentproto.Room{}, err
		}
		keepGoing, in.Goal = in.Goal, objective
	}
	var specs []MemberSpec
	caller := Opener{Session: agentproto.Session{ProjectID: in.ProjectID, RuntimeMode: in.RuntimeMode, Issue: in.Issue}}
	if sid := strings.TrimSpace(in.SessionID); sid != "" {
		sess, ok := m.chatOnProjectHere(sid)
		if !ok {
			return agentproto.Room{}, fmt.Errorf("room: no session %s", sid)
		}
		if sess.Schedulers.Room != nil {
			return agentproto.Room{}, fmt.Errorf("%w: this chat is in a room already", ErrDenied)
		}
		if sess.IsHiddenChild() || sess.IsBotChat() || sess.BotID != "" {
			return agentproto.Room{}, fmt.Errorf("%w: a room opens from one of the person's chats", ErrDenied)
		}
		caller = sess
		if strings.TrimSpace(in.Title) == "" {
			// The room lives in this chat, so it goes by the chat's title.
			in.Title = strings.TrimSpace(sess.Title)
		}
		sel := sess.EffectiveUserSelection()
		specs = append(specs, MemberSpec{SessionID: sess.ID, Agent: agentproto.EngineForProfile(sel), Model: sel.Model, Computer: sess.Computer, ComputerName: sess.ComputerName})
	}
	if strings.TrimSpace(in.Title) == "" {
		in.Title = agentproto.RoomTitle(in.Goal)
	}
	if len(in.With) == 0 && len(specs) == 0 {
		return agentproto.Room{}, errors.New("room: name at least one member")
	}
	if err := m.checkFiles(in.Files, in.Mode); err != nil {
		return agentproto.Room{}, err
	}
	started, err := m.startMembers(ctx, caller, in.With, in.Title)
	if err != nil {
		return agentproto.Room{}, err
	}
	specs = append(specs, started...)
	return m.Open(ctx, OpenOptions{
		ID:        in.ID,
		ProjectID: caller.ProjectID,
		Title:     in.Title,
		Goal:      in.Goal,
		Mode:      in.Mode,
		Files:     in.Files,
		Members:   specs,
		By:        agentproto.RoomAuthorPerson,
		From:      strings.TrimSpace(in.SessionID),
		KeepGoing: keepGoing,
	})
}

// PersonSay is the person saying something in a room: to one member by name
// or id, to every member with "everyone", or else to the lead.
func (m *Module) PersonSay(ctx context.Context, roomID, to string, say agentproto.RoomSay) error {
	to = strings.TrimSpace(to)
	switch {
	case to == "":
	case isEveryone(to):
		say.All = true
	default:
		if say.To = m.memberID(roomID, to); say.To == "" {
			return fmt.Errorf("room: nobody called %s is in the room", to)
		}
	}
	if strings.TrimSpace(say.Text) == "" && len(say.Files) == 0 {
		return errors.New("room: say something")
	}
	return m.Say(ctx, roomID, agentproto.RoomAuthorPerson, say)
}

// isEveryone reports whether to names every member rather than one.
func isEveryone(to string) bool {
	switch strings.ToLower(to) {
	case "everyone", "everybody", "all":
		return true
	}
	return false
}

// PersonAssign gives a task to a member, by name or id.
func (m *Module) PersonAssign(ctx context.Context, roomID, task, member string) error {
	id := m.memberID(roomID, member)
	if id == "" {
		return fmt.Errorf("room: nobody called %s is in the room", member)
	}
	return m.ChangeTask(ctx, roomID, agentproto.RoomAuthorPerson, agentproto.RoomTaskChange{Task: task, Action: agentproto.RoomTaskGive, Member: id})
}

// PersonAnswer answers a member's question about a task.
func (m *Module) PersonAnswer(ctx context.Context, roomID, task, answer string) error {
	if strings.TrimSpace(answer) == "" {
		return errors.New("room: the answer is empty")
	}
	return m.ChangeTask(ctx, roomID, agentproto.RoomAuthorPerson, agentproto.RoomTaskChange{Task: task, Action: agentproto.RoomTaskAnswer, Answer: answer})
}

// PersonInvite starts the members the person adds, in the room's project
// and with its opener's permission mode.
func (m *Module) PersonInvite(ctx context.Context, roomID string, with []With) ([]agentproto.RoomMember, error) {
	if m.host == nil || m.startMember == nil {
		return nil, errors.New("room: rooms are not available here")
	}
	room, ok := m.Room(roomID)
	if !ok {
		return nil, ErrNoRoom
	}
	if len(with) == 0 {
		return nil, errors.New("room: name at least one member")
	}
	caller := Opener{Session: agentproto.Session{ProjectID: room.ProjectID}, Home: agentproto.SessionRef{SessionID: room.Home}}
	for _, mem := range room.Members {
		if mem.SessionID == room.Home {
			caller.Home.Device = mem.Computer
		}
		if mem.ID == room.Opener {
			if sess, ok := m.chatOnProjectHere(mem.SessionID); ok {
				home := caller.Home
				caller, caller.Home = sess, home
			}
		}
	}
	specs, err := m.startMembers(ctx, caller, with, room.Title)
	if err != nil {
		return nil, err
	}
	return m.Invite(ctx, roomID, agentproto.RoomAuthorPerson, specs)
}

// PersonRemove takes a member, by name or id, out of the room.
func (m *Module) PersonRemove(ctx context.Context, roomID, member, why string) error {
	id := m.memberID(roomID, member)
	if id == "" {
		return fmt.Errorf("room: nobody called %s is in the room", member)
	}
	if room, ok := m.Room(roomID); ok && room.Home != "" && id == room.Lead {
		return fmt.Errorf("%w: the lead is the chat the room lives in; end the teamwork instead", ErrDenied)
	}
	if strings.TrimSpace(why) == "" {
		why = agentproto.RoomWhyRemoved.Text()
	}
	return m.Remove(ctx, roomID, id, why)
}

//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// A hive stays with its project, and the chats of its members live where their
// agents run (docs/specs/chat-home.md 8). This is the way between the two: the
// hives here reach other computers through RoomLink, and hear from them, as the
// chats here do from hives on others, through Rooms.

// Rooms is the module that runs the hives of this computer.
type Rooms interface {
	// TakeNews does what a hive on the computer from has for a chat here.
	TakeNews(ctx context.Context, from string, news agentproto.RoomNews) error
	// TakeReport hears what a member on the computer from did.
	TakeReport(ctx context.Context, from string, report agentproto.RoomReport) error
	// MemberTurn is a hive's part of a turn that starts on the computer from.
	MemberTurn(from, sessionID string) (*agentproto.RoomTurn, error)
	// ChatState is what a chat there has to know of its hive here.
	ChatState(from, sessionID string) agentproto.RoomChatState
	// ChatGone hears that a chat there is archived or deleted.
	ChatGone(ctx context.Context, from, sessionID string)
	// ReportRestart tells the hives of chats here that this computer started.
	ReportRestart(chats []agentproto.Session)
	// Room finds a hive of this computer.
	Room(id string) (agentproto.Room, bool)
	// RoomOf finds the hive of this computer that a chat is in.
	RoomOf(sessionID string) (roomID, memberID string, ok bool)
}

// SetRooms installs the module that runs the hives of this computer.
func (s *Service) SetRooms(rooms Rooms) {
	s.elsewhere.directory.mu.Lock()
	s.elsewhere.directory.rooms = rooms
	s.elsewhere.directory.mu.Unlock()
}

func (s *Service) roomsHere() Rooms {
	s.elsewhere.directory.mu.RLock()
	defer s.elsewhere.directory.mu.RUnlock()
	return s.elsewhere.directory.rooms
}

// TellRoomsOfRestart tells the hives on other computers that the turns their
// members had here are gone.
func (s *Service) TellRoomsOfRestart() {
	rooms := s.roomsHere()
	if rooms == nil {
		return
	}
	var chats []agentproto.Session
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.ProjectHost != "" && sess.Schedulers.Room != nil {
			chats = append(chats, sess)
		}
	}
	rooms.ReportRestart(chats)
}

func (s *Service) applyRoomNews(ctx context.Context, from string, news agentproto.RoomNews) error {
	if rooms := s.roomsHere(); rooms != nil {
		return rooms.TakeNews(ctx, from, news)
	}
	return errors.New("hives are not running yet")
}

func (s *Service) applyRoomReport(ctx context.Context, from string, report agentproto.RoomReport) error {
	if rooms := s.roomsHere(); rooms != nil {
		return rooms.TakeReport(ctx, from, report)
	}
	return errors.New("hives are not running yet")
}

// memberTurn is the part of a hive here in a turn of a chat on device.
func (s *Service) memberTurn(device, sessionID string) (*agentproto.RoomTurn, error) {
	rooms := s.roomsHere()
	if rooms == nil {
		return nil, ErrPeerOffline
	}
	turn, err := rooms.MemberTurn(device, sessionID)
	if turn != nil {
		turn.Files = s.outsideLoan(sessionID, turn.Files)
	}
	return turn, err
}

// RoomChatState is what a chat of another computer has to know of its hive.
func (s *Service) RoomChatState(in agentproto.RoomChat) agentproto.RoomChatState {
	if rooms := s.roomsHere(); rooms != nil {
		return rooms.ChatState(in.Device, in.SessionID)
	}
	return agentproto.RoomChatState{}
}

// StartRoomMember starts the chat of a member whose hive is on another
// computer. The chat lives here, with its agent.
func (s *Service) StartRoomMember(ctx context.Context, in agentproto.RoomMemberStart) (agentproto.Session, error) {
	here := s.thisComputer()
	elsewhere := func(device string) string {
		if device == here {
			return ""
		}
		return device
	}
	sess, _, err := s.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
		ProjectID:     in.ProjectID,
		ProjectHost:   elsewhere(in.Host),
		Title:         in.Title,
		RuntimeMode:   in.RuntimeMode,
		UserSelection: &in.Selection,
		BotID:         in.BotID,
		BotHost:       elsewhere(in.BotHost),
		Issue:         in.Issue,
		Lineage: &agentproto.SessionLineage{
			Kind:               agentproto.LineageKindRoomMember,
			SpawnedBySessionID: in.SpawnedBy.SessionID,
			SpawnedByDevice:    elsewhere(in.SpawnedBy.Device),
		},
	})
	return sess, err
}

// StartRoomMemberOn has another computer start the chat of a member of a hive
// here.
func (s *Service) StartRoomMemberOn(ctx context.Context, device string, in agentproto.RoomMemberStart) (agentproto.Session, error) {
	s.elsewhere.directory.mu.RLock()
	start := s.elsewhere.directory.RoomStart
	s.elsewhere.directory.mu.RUnlock()
	in.Host = s.thisComputer()
	in.SpawnedBy.Device = firstNonEmptyString(in.SpawnedBy.Device, in.Host)
	if in.BotID != "" {
		in.BotHost = firstNonEmptyString(in.BotHost, in.Host)
	}
	err := ErrPeerOffline
	var sess agentproto.Session
	if start != nil {
		sess, err = start(ctx, device, in)
	}
	var apiErr *kongproto.APIError
	switch {
	case errors.Is(err, ErrPeerOffline):
		err = fmt.Errorf("%s is offline", s.computerName(device))
	case errors.As(err, &apiErr) && (apiErr.Code == kongproto.ErrCodeMethodNotFound || apiErr.Code == kongproto.ErrCodeUnsupportedByPeer):
		err = fmt.Errorf("the Kong on %s has to be updated first", s.computerName(device))
	}
	return sess, err
}

// RoomLink is how the hives module reaches the user's other computers.
type RoomLink struct{ s *Service }

// RoomLink returns the way to the user's other computers for hives.
func (s *Service) RoomLink() RoomLink { return RoomLink{s} }

// Self is this computer.
func (l RoomLink) Self() string { return l.s.thisComputer() }

// Chat finds a chat of another computer, as this one last heard of it.
func (l RoomLink) Chat(sessionID string) (agentproto.Session, string, bool) {
	at, sess, ok := l.s.chatElsewhere(context.Background(), sessionID)
	return sess, at.HostID, ok
}

// Folder is the checkout here, other than the project's own folder, that a
// chat of another computer works in.
func (l RoomLink) Folder(sessionID string) string {
	loan, _ := l.s.store.Loan(sessionID)
	return loan.WorktreePath
}

// ProjectHost is the other computer that holds a project, or "".
func (l RoomLink) ProjectHost(projectID string) string { return l.s.projectHome(nil, projectID) }

// BotRooms are the hives that a bot here opened on other computers.
func (l RoomLink) BotRooms(botID string) []agentproto.RoomOfBot {
	var out []agentproto.RoomOfBot
	for id, h := range l.s.hivesElsewhere(botID) {
		out = append(out, agentproto.RoomOfBot{ID: id, Computer: h.Host, AtWork: h.Line != ""})
	}
	return out
}

// KeepBotRoom notes a hive that a bot here has just opened on another computer.
// That computer says how it stands, and may have done so already.
func (l RoomLink) KeepBotRoom(botID string, r agentproto.RoomOfBot) {
	if _, known := l.s.hivesElsewhere(botID)[r.ID]; !known {
		l.s.keepHive(r.ID, botHive{BotID: botID, Host: r.Computer, Line: fmt.Sprintf("- room %s: just opened", r.ID)}, false)
	}
}

// Name is how the user knows a computer.
func (l RoomLink) Name(computer string) string { return l.s.computerName(computer) }

// News tells a chat on computer what its hive here has for it.
func (l RoomLink) News(computer string, news agentproto.RoomNews) {
	l.s.noteOwner(computer, agentproto.PeerNoteRoomNews, news)
}

// Report tells a hive on computer about its member here.
func (l RoomLink) Report(computer string, report agentproto.RoomReport) {
	l.s.noteOwner(computer, agentproto.PeerNoteRoomReport, report)
}

// Turn asks a hive on computer for its part of a turn of a chat here.
func (l RoomLink) Turn(ctx context.Context, computer string, chat agentproto.Session) (*agentproto.RoomTurn, error) {
	// How the last turn ended is on its way as a note. The hive has to hear of
	// it before the next one begins.
	l.s.notesSent(ctx, computer)
	out, err := l.s.askOwner(ctx, computer, agentproto.OwnerTurnInput{Session: agentproto.CallerRecord(chat), Room: chat.Schedulers.Room.RoomID})
	if err != nil || out.Room == nil {
		return nil, err
	}
	for from, to := range l.s.fetchRoomFiles(ctx, computer, out.Room.Files) {
		out.Room.Brief = strings.ReplaceAll(out.Room.Brief, from, to)
	}
	return out.Room, nil
}

// State asks a hive on computer what a chat here has to know of it.
func (l RoomLink) State(ctx context.Context, computer string, chat agentproto.Session) (agentproto.RoomChatState, error) {
	l.s.elsewhere.directory.mu.RLock()
	ask := l.s.elsewhere.directory.RoomState
	l.s.elsewhere.directory.mu.RUnlock()
	if ask == nil {
		return agentproto.RoomChatState{}, ErrPeerOffline
	}
	return ask(ctx, computer, agentproto.RoomChat{Device: l.s.thisComputer(), SessionID: chat.ID})
}

// Tool has a hive on computer run one of its tools for a chat here.
func (l RoomLink) Tool(ctx context.Context, computer string, chat agentproto.Session, tool string, args json.RawMessage) (json.RawMessage, error) {
	_, proj, ok := l.s.store.FindSession(chat.ID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	out, err := l.s.callOwner(ctx, computer, chat, proj, tool, args)
	if err != nil {
		return nil, err
	}
	return l.s.withRoomFiles(ctx, computer, out), nil
}

// notesSentWait bounds how long something waits for the notes before it. Notes
// take a moment when the other computer is connected.
const notesSentWait = 10 * time.Second

// notesSent waits until device has applied the notes that are on their way.
func (s *Service) notesSent(ctx context.Context, device string) {
	ctx, cancel := context.WithTimeout(ctx, notesSentWait)
	defer cancel()
	for s.db != nil {
		if rows, err := s.db.ListPeerNotes(device, 1); err != nil || len(rows) == 0 || !s.computerOnline(device) {
			return
		}
		s.PeerConnected(device)
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (s *Service) computerOnline(device string) bool {
	for _, c := range s.otherComputers() {
		if c.HostID == device {
			return c.Online
		}
	}
	return false
}

// outsideLoan leaves out the files that a chat of another computer has in the
// folder it is lent.
func (s *Service) outsideLoan(sessionID string, files []string) []string {
	sess, proj, ok := s.folderUser(sessionID)
	root := ""
	if ok {
		root = s.resolveSessionCwd(sess, proj)
	}
	var out []string
	for _, f := range files {
		if !filepath.IsAbs(f) {
			continue // in its own folder, whichever that is
		}
		if rel, err := filepath.Rel(root, f); root != "" && err == nil && filepath.IsLocal(rel) {
			continue
		}
		out = append(out, f)
	}
	return out
}

// RoomToolAnswer is the answer of a hive's tool for a chat on another computer.
// It keeps of the files it names those that the chat does not have.
func (s *Service) RoomToolAnswer(sessionID string, out json.RawMessage) json.RawMessage {
	fields, files := takeFiles(out)
	if fields == nil {
		return out
	}
	if files = s.outsideLoan(sessionID, files); len(files) > 0 {
		fields["files"], _ = json.Marshal(files)
	}
	return asJSON(fields, out)
}

// withRoomFiles copies the files that the answer of a hive's tool names here,
// and has it name the copies.
func (s *Service) withRoomFiles(ctx context.Context, device string, out json.RawMessage) json.RawMessage {
	fields, files := takeFiles(out)
	if len(files) == 0 {
		return out
	}
	copies := s.fetchRoomFiles(ctx, device, files)
	for key, raw := range fields {
		var v any
		if json.Unmarshal(raw, &v) == nil {
			fields[key], _ = json.Marshal(renamed(v, copies))
		}
	}
	return asJSON(fields, out)
}

// takeFiles takes the list of files out of a tool's answer.
func takeFiles(out json.RawMessage) (map[string]json.RawMessage, []string) {
	var fields map[string]json.RawMessage
	var files []string
	if json.Unmarshal(out, &fields) != nil || fields["files"] == nil || json.Unmarshal(fields["files"], &files) != nil {
		return nil, nil
	}
	delete(fields, "files")
	return fields, files
}

func asJSON(fields map[string]json.RawMessage, otherwise json.RawMessage) json.RawMessage {
	if raw, err := json.Marshal(fields); err == nil {
		return raw
	}
	return otherwise
}

// renamed is v with other names for files in its text.
func renamed(v any, names map[string]string) any {
	switch v := v.(type) {
	case string:
		for from, to := range names {
			v = strings.ReplaceAll(v, from, to)
		}
		return v
	case []any:
		for i := range v {
			v[i] = renamed(v[i], names)
		}
	case map[string]any:
		for key := range v {
			v[key] = renamed(v[key], names)
		}
	}
	return v
}

// fetchRoomFiles copies files of a hive's computer here. It returns how a text
// that names them should name them.
func (s *Service) fetchRoomFiles(ctx context.Context, device string, files []string) map[string]string {
	names := map[string]string{}
	for _, file := range files {
		at, err := s.fetchFile(ctx, device, file)
		if err != nil {
			at = fmt.Sprintf("%s (on %s, and could not be copied here: %v)", file, s.computerName(device), err)
		}
		names[file] = at
	}
	return names
}

// turnNotStarted is the error of a turn that did not start, which the hive of
// its chat has heard of.
type turnNotStarted struct{ error }

func (e turnNotStarted) Unwrap() error { return e.error }

// HiveKnowsNotStarted reports whether the hive of a chat has heard that a turn
// did not start with err.
func HiveKnowsNotStarted(err error) bool {
	var known turnNotStarted
	return errors.As(err, &known)
}

// noteMemberTurnNotStarted tells the hive of a chat here, on the computer of
// the chat's project, that a turn of it did not start: that computer waits for
// the turn. A hive here sees it.
func (s *Service) noteMemberTurnNotStarted(ctx context.Context, sessionID string, err error) error {
	if err == nil || HiveKnowsNotStarted(err) {
		return err
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || sess.ProjectHost == "" || sess.Schedulers.Room == nil || s.activeTurn(sessionID) != "" {
		return err
	}
	hc := s.HookChain()
	if hc == nil {
		return err
	}
	var apiErr *kongproto.APIError
	away := errors.Is(err, ErrPeerOffline) || errors.Is(err, context.DeadlineExceeded) ||
		errors.As(err, &apiErr) && apiErr.Code == kongproto.ErrCodeClientUnavailable || !s.computerOnline(sess.ProjectHost)
	outcome := TurnOutcome{ErrorText: err.Error(), ActiveProfile: sess.EffectiveUserSelection()}
	if away {
		outcome.stoppedBy = turnStopProjectAway
	}
	_ = hc.RunOnTurnStartFailed(context.WithoutCancel(ctx), &sess, outcome)
	return turnNotStarted{err}
}

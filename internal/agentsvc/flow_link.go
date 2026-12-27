//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
)

// A Workflow run stays with its project, and the chats of its nodes live where
// their agents run (docs/specs/workflows.md 8.1). This is the way between the
// two, as RoomLink is for hives: the runs here reach other computers through
// FlowLink, and hear from them, as the chats here do from runs on others,
// through FlowEngine.

// FlowLink is how the Workflow engine reaches the user's other computers.
type FlowLink struct{ s *Service }

// FlowLink returns the way to the user's other computers for runs.
func (s *Service) FlowLink() FlowLink { return FlowLink{s} }

// Find is the ID of the computer that a name or an ID means, "" for this one.
func (l FlowLink) Find(name string) (string, error) {
	name = agentproto.NamedComputer(name)
	if name == "" || name == l.s.thisComputer() || strings.EqualFold(name, l.s.thisComputerName()) {
		return "", nil
	}
	computers := l.s.otherComputers()
	at := slices.IndexFunc(computers, func(c SessionComputer) bool { return c.HostID == name })
	if at < 0 {
		at = slices.IndexFunc(computers, func(c SessionComputer) bool { return strings.EqualFold(c.Name, name) })
	}
	if at < 0 {
		return "", fmt.Errorf("%q is not one of the user's computers", name)
	}
	return computers[at].HostID, nil
}

// Name is how the user knows a computer.
func (l FlowLink) Name(computer string) string { return l.s.computerName(computer) }

// Reachable reports whether a computer is connected now.
func (l FlowLink) Reachable(computer string) bool { return l.s.computerOnline(computer) }

// Works tells whether a chat of another computer is in a turn, or a wake for
// it is still on its way there. known is false while this computer cannot tell.
func (l FlowLink) Works(computer, sessionID string) (works, known bool) {
	if l.s.wakeWaits(computer, sessionID) {
		return true, true
	}
	if !l.s.computerOnline(computer) {
		return false, false
	}
	_, sess, ok := l.s.chatElsewhere(context.Background(), sessionID)
	return sess.HasActiveWork(), ok
}

// flowNotesRead is how many of the notes that wait for a computer are looked
// through for a wake.
const flowNotesRead = 1000

// wakeWaits reports whether a wake for a chat waits to be sent.
func (s *Service) wakeWaits(computer, sessionID string) bool {
	if s.db == nil {
		return false
	}
	rows, err := s.db.ListPeerNotes(computer, flowNotesRead)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(rows, func(r kongdb.PeerNoteRow) bool {
		var n agentproto.FlowNews
		return r.Kind == agentproto.PeerNoteFlowNews && json.Unmarshal([]byte(r.BodyJSON), &n) == nil && n.SessionID == sessionID && n.Wake != ""
	})
}

// News tells a chat on computer what its run here has for it.
func (l FlowLink) News(computer string, news agentproto.FlowNews) {
	l.s.noteOwner(computer, agentproto.PeerNoteFlowNews, news)
}

// Report tells a run on computer what the chat of a node here did.
func (l FlowLink) Report(computer string, report agentproto.FlowReport) {
	l.s.noteOwner(computer, agentproto.PeerNoteFlowReport, report)
}

// Turn asks a run on computer for its part of a turn of a chat here.
func (l FlowLink) Turn(ctx context.Context, computer string, chat agentproto.Session) (*agentproto.FlowTurn, error) {
	// How the last turn ended is on its way as a note. The run has to hear of
	// it before the next one begins.
	l.s.notesSent(ctx, computer)
	out, err := l.s.askOwner(ctx, computer, agentproto.OwnerTurnInput{Session: agentproto.CallerRecord(chat), Flow: chat.Schedulers.Flow.Flow})
	return out.Flow, err
}

var errNoFlowEngine = errors.New("Workflows are not running yet")

func (s *Service) applyFlowNews(ctx context.Context, from string, news agentproto.FlowNews) error {
	if e := s.FlowEngine(); e != nil {
		return e.TakeNews(ctx, from, news)
	}
	return errNoFlowEngine
}

func (s *Service) applyFlowReport(ctx context.Context, from string, report agentproto.FlowReport) error {
	if e := s.FlowEngine(); e != nil {
		return e.TakeReport(ctx, from, report)
	}
	return errNoFlowEngine
}

// nodeTurn is the part of a run here in a turn of a chat on another computer.
func (s *Service) nodeTurn(ctx context.Context, in agentproto.OwnerTurnInput) (*agentproto.FlowTurn, error) {
	if e := s.FlowEngine(); e != nil {
		return e.NodeTurn(ctx, in.Device, in.Session)
	}
	return nil, ErrPeerOffline
}

// TellFlowsOfRestart tells the runs on other computers that the turns their
// chats had here are gone. A chat that was put away waits for nothing.
func (s *Service) TellFlowsOfRestart() {
	e := s.FlowEngine()
	if e == nil {
		return
	}
	var chats []agentproto.Session
	for _, sess := range s.store.snapshotActive().Sessions {
		if seat := sess.Schedulers.Flow; seat != nil && seat.Home != "" && sess.SettledAt == nil {
			chats = append(chats, sess)
		}
	}
	e.ReportRestart(chats)
}

// ownerElsewhere reports whether a hive or a run on another computer waits for
// the turns of a chat here.
func ownerElsewhere(sess agentproto.Session) bool {
	return sess.ProjectHost != "" && (sess.Schedulers.Room != nil || sess.Schedulers.Flow != nil && sess.Schedulers.Flow.Home != "")
}

// StartFlowChat makes the chat of a node, whose run may be on another computer.
// The chat lives here, with its agent. It starts no turn.
func (s *Service) StartFlowChat(ctx context.Context, in agentproto.FlowChatStart) (agentproto.Session, error) {
	home := s.otherDevice(in.Host)
	if b, ok := s.Bot(in.BotID); ok && in.SpawnedBy.SessionID == "" {
		// The run is on another computer than its Bot, and knows it by its ID.
		in.SpawnedBy = agentproto.SessionRef{SessionID: b.ChatSessionID}
	}
	sel, err := s.flowAgent(ctx, in.ProjectID, in.SpawnedBy.SessionID, in.Who, in.Like)
	if err != nil {
		return agentproto.Session{}, err
	}
	sess, _, err := s.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
		ProjectID: in.ProjectID, ProjectHost: home, Title: in.Title, RuntimeMode: in.Mode, UserSelection: &sel,
		WorktreePath: in.Worktree, WorktreeLeaseID: in.Lease,
		BotID: in.BotID, BotHost: s.otherDevice(in.BotHost), Issue: in.Issue,
		Lineage: &agentproto.SessionLineage{
			Kind: agentproto.LineageKindFlowNode, SpawnedBySessionID: in.SpawnedBy.SessionID, SpawnedByDevice: s.otherDevice(in.SpawnedBy.Device),
		},
	})
	if err != nil {
		return agentproto.Session{}, err
	}
	branch := strings.TrimSpace(in.Branch)
	if home == "" && (branch == "" || in.Worktree == "") {
		return sess, nil
	}
	updated, snap, err := s.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		if in.Worktree != "" {
			st.Branch = cmp.Or(branch, st.Branch)
		}
		if home != "" {
			// Its first turn has to know whom to ask.
			st.Schedulers.Flow = &agentproto.FlowSeat{Home: home, Flow: in.Flow, Node: in.Node}
		}
	})
	if err != nil {
		return agentproto.Session{}, err
	}
	s.notifyIndexChanged(snap)
	return updated, nil
}

// startFlowChatOn has another computer make the chat of a node of a run here,
// and lends it the run's folder at once: a hive that the chat leads starts
// from there, and the folder is kept for it.
func (s *Service) startFlowChatOn(ctx context.Context, device string, in agentproto.FlowChatStart) (agentproto.Session, error) {
	s.elsewhere.directory.mu.RLock()
	start := s.elsewhere.directory.FlowStart
	s.elsewhere.directory.mu.RUnlock()
	in.Host = s.thisComputer()
	if in.SpawnedBy.SessionID != "" {
		in.SpawnedBy.Device = firstNonEmptyString(in.SpawnedBy.Device, in.Host)
	}
	if in.BotID != "" {
		in.BotHost = firstNonEmptyString(in.BotHost, in.Host)
	}
	err := ErrPeerOffline
	var sess agentproto.Session
	if start != nil {
		sess, err = start(ctx, device, in)
	}
	if err != nil {
		return sess, s.startRefused(device, err)
	}
	if _, err := s.LendWorkspace(ctx, agentproto.AttachWorkspaceInput{
		SessionID: sess.ID, ChatHost: device, ProjectID: in.ProjectID, Title: in.Title, RuntimeMode: in.Mode,
		WorktreePath: in.Worktree, WorktreeLeaseID: in.Lease, Branch: in.Branch,
	}); err != nil {
		return sess, err
	}
	return sess, nil
}

// startRefused says in the user's words why another computer made no chat.
func (s *Service) startRefused(device string, err error) error {
	var apiErr *kongproto.APIError
	switch {
	case errors.Is(err, ErrPeerOffline):
		return fmt.Errorf("%s is offline", s.computerName(device))
	case errors.As(err, &apiErr) && (apiErr.Code == kongproto.ErrCodeMethodNotFound || apiErr.Code == kongproto.ErrCodeUnsupportedByPeer):
		return fmt.Errorf("the Kong on %s has to be updated first", s.computerName(device))
	}
	return err
}

// runsElsewhere is the other computer that keeps the run the calling chat does
// a node of, "" when the run or the chat is here.
func (c flowCall) runsElsewhere() string {
	if c.caller == nil || c.caller.Schedulers.Flow == nil || callFromElsewhere(c.ctx) != nil {
		return ""
	}
	return c.otherDevice(c.caller.Schedulers.Flow.Home)
}

// onRunsComputer has the computer of the chat's run make the call. The words
// of the user are looked up here, where the chat is.
func (c flowCall) onRunsComputer(home string, rawArgs json.RawMessage) (json.RawMessage, error) {
	in, err := c.toolCall(rawArgs)
	if err != nil {
		return nil, err
	}
	return c.ownerRuns(c.ctx, home, in)
}

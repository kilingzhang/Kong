//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// The session directory reaches the chats of all of the user's computers
// (docs/specs/chat-home.md 7). Kong's server keeps a live copy of the session
// list of every computer it links to, so listing and finding a chat asks
// nobody. Everything else runs on the computer that holds the chat, one hop
// away, with the caller named, so the same rules apply there as here.

const (
	// sessionSearchTimeout bounds how long session_search waits for another
	// computer to search its transcripts.
	sessionSearchTimeout = 20 * time.Second
	// sessionToolTimeout bounds any other session tool on another computer.
	sessionToolTimeout = 60 * time.Second
)

// SessionComputer is another of the user's computers with its chats, as this
// one last heard of them.
type SessionComputer struct {
	HostID   string
	Name     string
	Online   bool
	Sessions []agentproto.Session
	Projects []agentproto.Project
}

func (c SessionComputer) name() string {
	return firstNonEmptyString(strings.TrimSpace(c.Name), c.HostID)
}

func offlineComputers(computers []SessionComputer) []string {
	var names []string
	for _, c := range computers {
		if !c.Online {
			names = append(names, c.name())
		}
	}
	return names
}

// SessionDirectory is the way to the user's other computers.
type SessionDirectory struct {
	// Self is the ID of this computer.
	Self string
	// Computers lists them, those that are not connected included.
	Computers func() []SessionComputer
	// Call has one of them run a session tool.
	Call func(ctx context.Context, device string, in agentproto.SessionToolInput) (json.RawMessage, error)
	// OwnerTool has the computer of a chat's owner run a tool of the owner.
	OwnerTool func(ctx context.Context, device string, in agentproto.SessionToolInput) (json.RawMessage, error)
	// OwnerTurn asks the computer of a chat's owner for its part of a turn.
	OwnerTurn func(ctx context.Context, device string, in agentproto.OwnerTurnInput) (agentproto.OwnerTurnOutput, error)
	// RoomStart has one of them start the chat of a hive's member, and
	// RoomState asks the computer of a hive about a chat here.
	RoomStart func(ctx context.Context, device string, in agentproto.RoomMemberStart) (agentproto.Session, error)
	RoomState func(ctx context.Context, device string, in agentproto.RoomChat) (agentproto.RoomChatState, error)
	// FlowStart has one of them make the chat of a node of a run here.
	FlowStart func(ctx context.Context, device string, in agentproto.FlowChatStart) (agentproto.Session, error)
	// AgentAPI makes one of the user's calls on one of them, such as
	// agent.issue.get for its tasks and agent.flow.list for its runs.
	AgentAPI func(ctx context.Context, device, method string, in, out any) error
	// ScheduledRun has one of them start a run of a scheduled task here.
	ScheduledRun func(ctx context.Context, device string, in agentproto.ScheduledRun) (agentproto.ScheduledRunStarted, error)
	// Device is the ID of the computer that some other name of it means.
	Device func(name string) string
	// Agents tells the agents and models of each computer, this one included.
	Agents ComputerAgents
	// ReadFile reads part of a file on one of them and tells its size.
	ReadFile func(ctx context.Context, device, path string, offset int64) (data []byte, size int64, err error)
}

// ComputerAgents finds a computer by its ID or name, "" for this one, and
// tells which agents and models it has.
type ComputerAgents interface {
	Resolve(ref string) (id, name string, local bool, err error)
	Agents(ctx context.Context, id string) ([]string, error)
	Models(ctx context.Context, id, agent string) ([]agentproto.ModelOption, error)
}

type sessionDirectory struct {
	mu sync.RWMutex
	SessionDirectory
	rooms Rooms
}

// SetSessionDirectory installs the way to the user's other computers.
func (s *Service) SetSessionDirectory(d SessionDirectory) {
	s.elsewhere.directory.mu.Lock()
	s.elsewhere.directory.SessionDirectory = d
	s.elsewhere.directory.mu.Unlock()
	s.followCode()
}

// thisComputer is the ID other computers know this one by.
func (s *Service) thisComputer() string {
	s.elsewhere.directory.mu.RLock()
	defer s.elsewhere.directory.mu.RUnlock()
	return s.elsewhere.directory.Self
}

func (s *Service) otherComputers() []SessionComputer {
	s.elsewhere.directory.mu.RLock()
	list := s.elsewhere.directory.Computers
	s.elsewhere.directory.mu.RUnlock()
	if list == nil {
		return nil
	}
	return list()
}

// ArchivedOf returns the chats in this computer's archive that belong to an
// owner, those archived last first and limit at most, and how many there are.
// device is the computer of an owner that is a chat, empty for this one.
func (s *Service) ArchivedOf(owner agentproto.SessionOwner, device string, limit int) ([]agentproto.Session, int) {
	if device != "" {
		device = s.otherDevice(device)
	}
	snap := s.store.Snapshot()
	found := agentproto.ArchivedOf(owner, device, snap.Sessions, snap.ArchivedSessions)
	out := make([]agentproto.Session, 0, len(found))
	for _, sess := range found[:min(len(found), cmp.Or(max(limit, 0), len(found)))] {
		out = append(out, agentproto.ProjectSessionForWire(*sess))
	}
	return out, len(found)
}

// SessionsElsewhere returns the chats of the user's other computers, as this one
// last heard of them.
func (s *Service) SessionsElsewhere() []agentproto.Session {
	var out []agentproto.Session
	for _, c := range s.otherComputers() {
		out = append(out, c.Sessions...)
	}
	return out
}

type callerElsewhereKey struct{}

// WithCallerElsewhere marks a session tool call that comes from another
// computer. It never goes on to a third one.
func WithCallerElsewhere(ctx context.Context, caller agentproto.SessionCaller) context.Context {
	return context.WithValue(ctx, callerElsewhereKey{}, &caller)
}

// callFromElsewhere returns who calls from another computer, or nil.
func callFromElsewhere(ctx context.Context) *agentproto.SessionCaller {
	if ctx == nil {
		return nil
	}
	caller, _ := ctx.Value(callerElsewhereKey{}).(*agentproto.SessionCaller)
	return caller
}

// CallerElsewhere is who calls a tool from another computer, or nil.
func CallerElsewhere(ctx context.Context) *agentproto.SessionCaller {
	return callFromElsewhere(ctx)
}

// chatElsewhere finds the computer that holds a chat which this one does not.
func (s *Service) chatElsewhere(ctx context.Context, sessionID string) (SessionComputer, agentproto.Session, bool) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || callFromElsewhere(ctx) != nil {
		return SessionComputer{}, agentproto.Session{}, false
	}
	if _, _, here := s.store.FindSessionAny(sessionID); here {
		return SessionComputer{}, agentproto.Session{}, false
	}
	for _, c := range s.otherComputers() {
		if at := slices.IndexFunc(c.Sessions, func(sess agentproto.Session) bool { return sess.ID == sessionID }); at >= 0 {
			return c, c.Sessions[at], true
		}
	}
	return SessionComputer{}, agentproto.Session{}, false
}

// errChatOffline is what a caller hears about a chat it cannot reach now.
func errChatOffline(c SessionComputer) error {
	return kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, fmt.Sprintf("That chat is on %s, which is offline.", c.name()))
}

// onChatComputer has the computer that holds a chat run a session tool on it.
func (s *Service) onChatComputer(ctx context.Context, c SessionComputer, caller *agentproto.Session, tool string, args json.RawMessage) (json.RawMessage, error) {
	return s.askComputerTo(ctx, c, agentproto.SessionToolInput{Tool: tool, Args: args, Caller: s.asCaller(caller)})
}

// askComputerTo has another computer run a session tool, and returns its
// answer with the computer's name.
func (s *Service) askComputerTo(ctx context.Context, c SessionComputer, in agentproto.SessionToolInput) (json.RawMessage, error) {
	if !c.Online {
		return nil, errChatOffline(c)
	}
	ctx, cancel := context.WithTimeout(ctx, sessionToolTimeout)
	defer cancel()
	out, err := s.callSessionTool(ctx, c.HostID, in)
	if errors.Is(err, ErrPeerOffline) {
		return nil, errChatOffline(c)
	}
	if err != nil {
		err = fmt.Errorf("%s: %w", c.name(), err)
		if kongproto.OutcomeUnknown(err) && in.Tool != agentproto.CtrlMCPToolSessionRead && in.Tool != agentproto.CtrlMCPToolSessionSearch {
			err = fmt.Errorf("%w. It may have been done there all the same, so check before you ask for it again", err)
		}
		return nil, err
	}
	return withComputer(out, c.name()), nil
}

// asCaller is how another computer learns of a chat here that uses a session
// tool there, or of the user when caller is nil.
func (s *Service) asCaller(caller *agentproto.Session) agentproto.SessionCaller {
	out := agentproto.SessionCaller{Device: s.thisComputer()}
	if caller != nil {
		out.Session, out.Home = agentproto.CallerRecord(*caller), caller.ID
		out.Session.Issue = s.issueHolder(*caller).Issue.Clone()
		out.ForUser = s.TurnUserDirected(caller.ID)
	}
	return out
}

func (s *Service) callSessionTool(ctx context.Context, device string, in agentproto.SessionToolInput) (json.RawMessage, error) {
	s.elsewhere.directory.mu.RLock()
	call := s.elsewhere.directory.Call
	s.elsewhere.directory.mu.RUnlock()
	if call == nil {
		return nil, ErrPeerOffline
	}
	return call(ctx, device, in)
}

// withComputer adds the name of the computer a tool ran on to its answer.
func withComputer(answer json.RawMessage, name string) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(answer, &fields) != nil || fields == nil {
		return answer
	}
	fields["computer"], _ = json.Marshal(name)
	out, err := json.Marshal(fields)
	if err != nil {
		return answer
	}
	return out
}

// computerSession is a chat, its project's name, and the computer it is on,
// empty for this one.
type computerSession struct {
	agentproto.Session
	computer string
	project  string
}

// sessionsElsewhere lists the chats keep accepts on the user's other
// computers, leaving out any already in have.
func sessionsElsewhere(computers []SessionComputer, have []computerSession, keep func(c SessionComputer, sess agentproto.Session) bool) []computerSession {
	seen := make(map[string]bool, len(have))
	for _, cs := range have {
		seen[cs.ID] = true
	}
	var out []computerSession
	for _, c := range computers {
		name := c.name()
		projects := projectNames(c.Projects)
		for _, sess := range c.Sessions {
			if seen[sess.ID] || !keep(c, sess) {
				continue
			}
			seen[sess.ID] = true
			out = append(out, computerSession{Session: sess, computer: name, project: projects[sess.ProjectID]})
		}
	}
	return out
}

func projectNames(projects []agentproto.Project) map[string]string {
	names := make(map[string]string, len(projects))
	for _, p := range projects {
		names[p.ID] = p.Name
	}
	return names
}

// computerSearch is what one of the user's other computers found for a
// session_search, or why it found nothing.
type computerSearch struct {
	name string
	hits []sessionSearchHit
	err  error
}

// searchElsewhere starts searching the chats of the user's other computers, or
// returns nil for a search that comes from one of them.
func (s *Service) searchElsewhere(ctx context.Context, args json.RawMessage) <-chan []computerSearch {
	if callFromElsewhere(ctx) != nil {
		return nil
	}
	computers := s.otherComputers()
	out := make([]computerSearch, len(computers))
	var wg sync.WaitGroup
	for i, c := range computers {
		out[i].name = c.name()
		wg.Go(func() { out[i].hits, out[i].err = s.searchComputer(ctx, c, args) })
	}
	done := make(chan []computerSearch, 1)
	go func() {
		wg.Wait()
		done <- out
	}()
	return done
}

func (s *Service) searchComputer(ctx context.Context, c SessionComputer, args json.RawMessage) ([]sessionSearchHit, error) {
	if !c.Online {
		return nil, ErrPeerOffline
	}
	ctx, cancel := context.WithTimeout(ctx, sessionSearchTimeout)
	defer cancel()
	raw, err := s.callSessionTool(ctx, c.HostID, agentproto.SessionToolInput{Tool: agentproto.CtrlMCPToolSessionSearch, Args: args, Caller: s.asCaller(nil)})
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, errors.New("did not answer in time")
	}
	if err != nil {
		return nil, err
	}
	var res struct {
		Hits []sessionSearchHit `json:"hits"`
	}
	err = json.Unmarshal(raw, &res)
	return res.Hits, err
}

// unsearchedComputer is a computer a session_search could not search.
type unsearchedComputer struct {
	Computer string `json:"computer"`
	Reason   string `json:"reason"`
}

// mergeSearchHits adds the other computers' hits to this computer's, newest
// first, at most limit, and lists the computers it could not search.
func mergeSearchHits(hits []sessionSearchHit, others []computerSearch, limit int) ([]sessionSearchHit, []unsearchedComputer) {
	seen := make(map[string]bool, len(hits))
	for _, h := range hits {
		seen[h.SessionID] = true
	}
	var unsearched []unsearchedComputer
	for _, other := range others {
		if other.err != nil {
			unsearched = append(unsearched, unsearchedComputer{Computer: other.name, Reason: other.err.Error()})
			continue
		}
		for _, h := range other.hits {
			if seen[h.SessionID] {
				continue
			}
			seen[h.SessionID] = true
			h.Computer = other.name
			hits = append(hits, h)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].UpdatedAtMs > hits[j].UpdatedAtMs })
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, unsearched
}

// sendElsewhere messages or stops a chat on another computer. An answer the
// caller waits for comes back as a note.
func (s *Service) sendElsewhere(ctx context.Context, at SessionComputer, target agentproto.Session, caller *agentproto.Session, action string, wake bool, args json.RawMessage) (json.RawMessage, error) {
	if action == "stop" && caller != nil && at.Online {
		s.withdrawAsks(caller.ID, target.ID) // it knows
	}
	in := agentproto.SessionToolInput{Tool: agentproto.CtrlMCPToolSessionSend, Args: args, Caller: s.asCaller(caller)}
	if action != "message" || !wake || caller == nil || !mayAsk(*caller) {
		return s.askComputerTo(ctx, at, in)
	}
	ask, err := s.beginAsk(*caller, false)
	if err != nil {
		return nil, err
	}
	s.askTo(ask.ID, target.ID, target.Title)
	in.Caller.Ask = s.askElsewhere(ask.ID, at.HostID)
	out, err := s.askComputerTo(ctx, at, in)
	if err != nil {
		s.cancelAsk(ask.ID)
		return nil, err
	}
	s.askSent(ask.ID)
	return out, nil
}

// computerChats are chats that one of the user's other computers holds.
type computerChats struct {
	SessionComputer
	ids []string
}

// splitByComputer sorts chats by the computer that holds them. A computer that
// is offline is an error, so nothing is done halfway.
func (s *Service) splitByComputer(ctx context.Context, sessionIDs []string) (here []string, elsewhere []computerChats, err error) {
	for _, id := range sessionIDs {
		at, _, ok := s.chatElsewhere(ctx, id)
		if !ok {
			here = append(here, id)
			continue
		}
		if !at.Online {
			return nil, nil, errChatOffline(at)
		}
		i := slices.IndexFunc(elsewhere, func(c computerChats) bool { return c.HostID == at.HostID })
		if i < 0 {
			i = len(elsewhere)
			elsewhere = append(elsewhere, computerChats{SessionComputer: at})
		}
		elsewhere[i].ids = append(elsewhere[i].ids, id)
	}
	return here, elsewhere, nil
}

// deleteElsewhere deletes chats on another computer that the user agreed to
// delete here.
func (s *Service) deleteElsewhere(ctx context.Context, chats computerChats, caller *agentproto.Session, removeWorktree bool) ([]string, error) {
	args, err := json.Marshal(map[string]any{"session_ids": chats.ids, "force_worktree_cleanup": removeWorktree})
	if err != nil {
		return nil, err
	}
	raw, err := s.askComputerTo(ctx, chats.SessionComputer, agentproto.SessionToolInput{Tool: agentproto.CtrlMCPToolSessionDelete, Args: args, Caller: s.asCaller(caller), Approved: true})
	if err != nil {
		return nil, err
	}
	var out struct {
		Deleted []string `json:"deleted"`
	}
	err = json.Unmarshal(raw, &out)
	return out.Deleted, err
}

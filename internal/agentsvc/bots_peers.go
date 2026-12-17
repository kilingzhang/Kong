//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"kong/internal/agentproto"
)

// Bots watch the user's sessions on every computer. Each Kong server keeps a
// live copy of the session list of every other computer it links to (kongd's
// peer hub), so the bot's home server compares those sessions too, at no cost
// to the other computers. A computer that is not connected keeps the list it
// last sent, so its sessions do not look new when it comes back.

// PeerSessions is another of the user's computers and its sessions.
type PeerSessions struct {
	HostID   string
	Name     string
	Sessions []agentproto.Session
	Projects []agentproto.Project
}

// computerSession is a session, its project's name, and the computer it is on, empty for this one.
type computerSession struct {
	agentproto.Session
	computer string
	project  string
}

// SetPeerSessions gives bots the user's other computers to watch.
func (s *Service) SetPeerSessions(fn func() []PeerSessions) {
	m := s.bots
	m.mu.Lock()
	m.peerSessions = fn
	m.mu.Unlock()
}

// watchedSessions lists the sessions bots watch: this computer's, then those
// on the user's other computers.
func (s *Service) watchedSessions() []computerSession {
	var out []computerSession
	snap := s.Index()
	names := botProjectNames(snap.Projects)
	for _, sess := range snap.Sessions {
		if botWatchesSession(sess) {
			out = append(out, computerSession{Session: sess, project: names[sess.ProjectID]})
		}
	}
	return append(out, s.peerComputerSessions(out, botWatchesSession)...)
}

func botProjectNames(projects []agentproto.Project) map[string]string {
	names := make(map[string]string, len(projects))
	for _, p := range projects {
		names[p.ID] = p.Name
	}
	return names
}

// thisComputerName is how the user knows the computer this server runs on.
func (s *Service) thisComputerName() string {
	m := s.bots
	m.mu.Lock()
	devices := m.devices
	m.mu.Unlock()
	if devices != nil {
		for _, d := range devices() {
			if d.Self {
				return d.Name
			}
		}
	}
	return ""
}

// peerComputerSessions lists the sessions keep accepts on the user's other
// computers, leaving out any already in have.
func (s *Service) peerComputerSessions(have []computerSession, keep func(agentproto.Session) bool) []computerSession {
	m := s.bots
	m.mu.Lock()
	peers := m.peerSessions
	m.mu.Unlock()
	if peers == nil {
		return nil
	}
	seen := make(map[string]bool, len(have))
	for _, cs := range have {
		seen[cs.ID] = true
	}
	var out []computerSession
	for _, peer := range peers() {
		name := firstNonEmptyString(strings.TrimSpace(peer.Name), peer.HostID)
		projects := botProjectNames(peer.Projects)
		for _, sess := range peer.Sessions {
			if seen[sess.ID] || !keep(sess) {
				continue
			}
			seen[sess.ID] = true
			out = append(out, computerSession{Session: sess, computer: name, project: projects[sess.ProjectID]})
		}
	}
	return out
}

// PeerSearch is what one of the user's other computers found for a
// session_search (its raw result), or why it found nothing (Err).
type PeerSearch struct {
	Name   string
	Result json.RawMessage
	Err    error
}

// SetPeerSessionSearch gives a bot's session_search a way to search the
// user's other computers. Each computer searches its own transcripts.
func (s *Service) SetPeerSessionSearch(fn func(ctx context.Context, args json.RawMessage) []PeerSearch) {
	m := s.bots
	m.mu.Lock()
	m.peerSearch = fn
	m.mu.Unlock()
}

// startPeerSessionSearch starts searching the user's other computers for a
// bot's session_search, or returns nil for any other caller.
func (s *Service) startPeerSessionSearch(ctx context.Context, callerSessionID string, args json.RawMessage) <-chan []PeerSearch {
	m := s.bots
	m.mu.Lock()
	search := m.peerSearch
	m.mu.Unlock()
	if search == nil || !s.SessionSeesEveryComputer(callerSessionID) {
		return nil
	}
	out := make(chan []PeerSearch, 1)
	go func() { out <- search(ctx, args) }()
	return out
}

// unsearchedComputer is a computer a session_search could not search.
type unsearchedComputer struct {
	Computer string `json:"computer"`
	Reason   string `json:"reason"`
}

// mergePeerSearchHits adds the other computers' hits to this computer's,
// newest first, at most limit, and lists the computers it could not search.
func mergePeerSearchHits(hits []sessionSearchHit, peers []PeerSearch, limit int) ([]sessionSearchHit, []unsearchedComputer) {
	seen := make(map[string]bool, len(hits))
	for _, h := range hits {
		seen[h.SessionID] = true
	}
	var unsearched []unsearchedComputer
	for _, peer := range peers {
		var res struct {
			Hits []sessionSearchHit `json:"hits"`
		}
		if peer.Err == nil {
			peer.Err = json.Unmarshal(peer.Result, &res)
		}
		if peer.Err != nil {
			unsearched = append(unsearched, unsearchedComputer{Computer: peer.Name, Reason: peer.Err.Error()})
			continue
		}
		for _, h := range res.Hits {
			if seen[h.SessionID] {
				continue
			}
			seen[h.SessionID] = true
			h.Computer = peer.Name
			hits = append(hits, h)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].UpdatedAtMs > hits[j].UpdatedAtMs })
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, unsearched
}

// NotePeerSessionsChanged has bots look at the sessions soon, after another
// computer sent changes to its own.
func (s *Service) NotePeerSessionsChanged() {
	s.noteBotSessionChange()
}

// SessionSeesEveryComputer reports whether sessionID is a bot itself, whose
// session tools reach every project on every one of the user's computers.
func (s *Service) SessionSeesEveryComputer(sessionID string) bool {
	caller, _, ok := s.store.FindSessionAny(strings.TrimSpace(sessionID))
	return ok && caller.ActsAsBot()
}

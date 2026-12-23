//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
)

// Bots watch the user's sessions on every computer. This server holds a live
// copy of the session lists of the others (session_directory.go), so a bot's
// home server compares those sessions too, at no cost to the other computers.
// A computer that is not connected keeps the list it last sent, so its
// sessions do not look new when it comes back.

// watchedSessions lists the sessions bots watch: this computer's, then those
// on the user's other computers.
func (s *Service) watchedSessions() []computerSession {
	var out []computerSession
	snap := s.Index()
	names := projectNames(snap.Projects)
	for _, sess := range snap.Sessions {
		if botWatchesSession(sess) {
			out = append(out, computerSession{Session: sess, project: names[sess.ProjectID]})
		}
	}
	return append(out, sessionsElsewhere(s.otherComputers(), out, func(_ SessionComputer, sess agentproto.Session) bool { return botWatchesSession(sess) })...)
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

// NotePeerSessionsChanged has bots look at the sessions soon, after another
// computer sent changes to its own.
func (s *Service) NotePeerSessionsChanged() {
	s.noteBotSessionChange()
}

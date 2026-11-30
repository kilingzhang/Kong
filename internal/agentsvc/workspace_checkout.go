//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"strings"
)

func checkoutPathKey(cwd string) string {
	if root := gitTopLevelFast(cwd); root != "" {
		return root
	}
	return normalizeWorktreePathKey(cwd)
}

func (s *Service) actualSessionCwd(sess agentproto.Session, project agentproto.Project) string {
	if sess.HasActiveWork() {
		s.providers.providerMu.Lock()
		managed := s.providers.providerSessions[sess.ID]
		s.providers.providerMu.Unlock()
		if managed != nil && managed.ps != nil && managed.ps.Alive() {
			if cwd := strings.TrimSpace(managed.ps.Cwd()); cwd != "" {
				return cwd
			}
		}
	}
	return s.resolveSessionCwd(sess, project)
}

func (s *Service) sessionsInCheckout(checkoutRoot string, includeArchived bool) []agentproto.Session {
	want := checkoutPathKey(checkoutRoot)
	if want == "" {
		return nil
	}
	s.store.mu.RLock()
	projects := make(map[string]agentproto.Project, len(s.store.projects))
	for _, project := range s.store.projects {
		projects[project.ID] = project
	}
	sessions := make([]agentproto.Session, len(s.store.sessions))
	for index := range s.store.sessions {
		sessions[index] = agentproto.CloneSession(s.store.sessions[index])
	}
	s.store.mu.RUnlock()
	background := s.backgroundTaskStatesBySession()
	var occupants []agentproto.Session
	for _, session := range sessions {
		if !includeArchived && (session.ArchivedAt != nil || session.Status == "archived") {
			continue
		}
		s.applySessionBackgroundState(&session, background[session.ID])
		if checkoutPathKey(s.actualSessionCwd(session, projects[session.ProjectID])) == want {
			occupants = append(occupants, session)
		}
	}
	return occupants
}

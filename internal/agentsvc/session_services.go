//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"strings"
	"time"

	"kong/internal/agentproto"
)

var (
	ErrSessionServiceUnavailable = errors.New("session services are unavailable")
	ErrSessionServiceReadOnly    = errors.New("session services cannot be started in read-only runtime mode")
)

// StartSessionService starts a detached long-running process owned by sessionID.
// The process is deliberately placed outside the provider process tree so idle
// provider reclamation cannot terminate it.
func (s *Service) StartSessionService(ctx context.Context, sessionID string, req agentproto.SessionServiceStartRequest) (agentproto.SessionServiceStartResult, error) {
	if s == nil || s.sessionServices == nil {
		return agentproto.SessionServiceStartResult{}, ErrSessionServiceUnavailable
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return agentproto.SessionServiceStartResult{}, errors.New("session_id is required")
	}
	sess, proj, ok := s.folderUser(sessionID)
	if !ok || sess.ArchivedAt != nil {
		return agentproto.SessionServiceStartResult{}, ErrSessionNotFound
	}
	if agentproto.NormalizeRuntimeMode(sess.RuntimeMode) == agentproto.RuntimeModeReadOnly {
		return agentproto.SessionServiceStartResult{}, ErrSessionServiceReadOnly
	}
	cwd := firstNonEmptyString(sess.WorktreePath, proj.RootPath)
	if cwd == "" {
		return agentproto.SessionServiceStartResult{}, errors.New("session workspace is empty")
	}
	result, err := s.sessionServices.Start(ctx, sessionID, proj.ID, cwd, req)
	if err != nil {
		s.diagEvent("services", "start_failed", map[string]any{
			"session_id": sessionID,
			"name":       strings.TrimSpace(req.Name),
			"error":      err.Error(),
		})
		return result, err
	}
	s.diagEvent("services", "started", map[string]any{
		"session_id": sessionID,
		"service_id": result.Service.ID,
		"name":       result.Service.Name,
		"pid":        result.Service.PID,
		"port":       result.Service.Port,
	})
	return result, nil
}

// ListSessionServices returns detached services owned by sessionID.
func (s *Service) ListSessionServices(sessionID string) []agentproto.SessionService {
	if s == nil || s.sessionServices == nil {
		return nil
	}
	return s.sessionServices.List(strings.TrimSpace(sessionID))
}

// StopSessionService terminates one detached service by id or name.
func (s *Service) StopSessionService(ctx context.Context, sessionID, serviceID string) (agentproto.SessionService, error) {
	if s == nil || s.sessionServices == nil {
		return agentproto.SessionService{}, ErrSessionServiceUnavailable
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return agentproto.SessionService{}, ErrSessionNotFound
	}
	if _, _, ok := s.folderUser(sessionID); !ok {
		return agentproto.SessionService{}, ErrSessionNotFound
	}
	service, err := s.sessionServices.Stop(ctx, sessionID, strings.TrimSpace(serviceID))
	if err != nil {
		return service, err
	}
	s.diagEvent("services", "stopped", map[string]any{
		"session_id": sessionID,
		"service_id": service.ID,
		"name":       service.Name,
	})
	return service, nil
}

// SessionServiceLogs returns a bounded log tail for one detached service.
func (s *Service) SessionServiceLogs(sessionID, serviceID string, tail int) (string, bool, error) {
	if s == nil || s.sessionServices == nil {
		return "", false, ErrSessionServiceUnavailable
	}
	return s.sessionServices.Logs(strings.TrimSpace(sessionID), strings.TrimSpace(serviceID), tail)
}

// runningServices returns how many services of a session run here.
func (s *Service) runningServices(sessionID string) int {
	if s.sessionServices == nil {
		return 0
	}
	return s.sessionServices.Count(sessionID)
}

// StopSessionServicesForSession terminates every detached service owned by a
// session, for example when the session is deleted.
func (s *Service) StopSessionServicesForSession(ctx context.Context, sessionID string) {
	if s == nil || s.sessionServices == nil {
		return
	}
	s.sessionServices.StopAllForSession(ctx, strings.TrimSpace(sessionID))
}

// DeleteSessionServices stops and forgets every detached service owned by a
// permanently deleted session.
func (s *Service) DeleteSessionServices(ctx context.Context, sessionID string) {
	s.closeBotScreen(strings.TrimSpace(sessionID))
	if s == nil || s.sessionServices == nil {
		return
	}
	s.sessionServices.DeleteSession(ctx, strings.TrimSpace(sessionID))
}

// reconcileSessionServices projects persisted service records onto session
// metadata after a restart. PinnedByService is runtime-only and always resets;
// ActiveServiceCount is recomputed from the adopted processes.
func (s *Service) reconcileSessionServices() {
	if s == nil || s.sessionServices == nil {
		return
	}
	for _, sessionID := range s.sessionServices.SessionIDs() {
		if _, _, ok := s.store.FindSessionAny(sessionID); ok {
			continue
		}
		if s.loanServicesChanged(sessionID, s.sessionServices.Count(sessionID)) {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		s.sessionServices.DeleteSession(ctx, sessionID)
		cancel()
		s.diagEvent("services", "orphan_removed", map[string]any{
			"session_id": sessionID,
		})
	}
	snap := s.store.Snapshot()
	for _, sess := range snap.Sessions {
		if sess.ProjectHost != "" {
			// Its services run on the project's computer, which tells how many.
			continue
		}
		want := s.sessionServices.Count(sess.ID)
		if sess.ActiveServiceCount == want && !sess.PinnedByService {
			continue
		}
		_, _, _, _ = s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			changed := false
			if st.ActiveServiceCount != want {
				st.ActiveServiceCount = want
				changed = true
			}
			if st.PinnedByService {
				st.PinnedByService = false
				changed = true
			}
			return changed
		})
	}
}

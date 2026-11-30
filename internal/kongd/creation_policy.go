//go:build !ios && !android

package kongd

import (
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

func (s *Server) creationModeEnabled() bool {
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	return s.loadNodeConfigLocked().CreationModeEnabled
}

func (s *Server) requireCreationMode() *kongproto.APIError {
	if s.creationModeEnabled() {
		return nil
	}
	return kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, agentsvc.ErrCreationModeDisabled.Error())
}

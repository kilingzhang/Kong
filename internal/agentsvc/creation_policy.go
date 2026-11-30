//go:build !ios && !android

package agentsvc

import (
	"errors"
	"os"

	"kong/internal/agentproto"
)

var ErrCreationModeDisabled = errors.New("Enable Creation Mode in Settings to use this session.")

func (s *Service) creationEnabled() bool {
	return s != nil && s.creationModeEnabled != nil && s.creationModeEnabled()
}

func (s *Service) CheckCreationPolicy(sess agentproto.Session, proj agentproto.Project) error {
	if (sess.IsCreation() || proj.IsCreation()) && !s.creationEnabled() {
		return ErrCreationModeDisabled
	}
	return nil
}

func (s *Service) checkSessionCreationPolicy(sessionID string) error {
	sess, proj, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	return s.CheckCreationPolicy(sess, proj)
}

func (s *Service) CreationInstructions(sess agentproto.Session, proj agentproto.Project) string {
	if !(sess.IsCreation() || proj.IsCreation()) || !s.creationEnabled() {
		return ""
	}
	return BuildCreationDeveloperInstructions(s.stateDir, proj.RootPath, os.Getenv("KONG_CREATION_HELPERS_DIR"))
}

//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func (c Config) StatePath() string { return filepath.Join(c.ServerDir(), "state.json") }

func (s *Server) loadPersistentState() error {
	data, err := os.ReadFile(s.cfg.StatePath())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load shared state: %w", err)
	}
	var state StateSnapshot
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("decode shared state: %w", err)
	}
	if state.Revision == 0 || state.Data == nil || state.UpdatedAt.IsZero() {
		return fmt.Errorf("load shared state: invalid snapshot")
	}
	s.stateRev = state.Revision
	s.stateData = state.Data
	s.stateUpdatedAt = state.UpdatedAt
	return nil
}

// commitStateLocked publishes a state change only after atomic file replacement.
// A failed write preserves the previous in-memory revision and emits no event.
func (s *Server) commitStateLocked(data map[string]any) (StateSnapshot, *APIError) {
	next := StateSnapshot{Revision: s.stateRev + 1, Data: data, UpdatedAt: time.Now().UTC()}
	raw, err := json.Marshal(next)
	if err != nil {
		return StateSnapshot{}, NewAPIError(ErrCodeInternal, 500, "encode shared state: "+err.Error())
	}
	if err := writeFileAtomic(s.cfg.StatePath(), append(raw, '\n'), 0600); err != nil {
		return StateSnapshot{}, NewAPIError(ErrCodeInternal, 500, "persist shared state: "+err.Error())
	}
	s.stateData = next.Data
	s.stateRev = next.Revision
	s.stateUpdatedAt = next.UpdatedAt
	snap := s.stateSnapshotLocked()
	s.broadcastAllLocked("state_changed", snap)
	return snap, nil
}

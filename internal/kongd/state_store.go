//go:build !ios && !android

package kongd

import (
	"fmt"
	"time"
)

const sharedStateConfigKey = "shared_state"

func (s *Server) loadPersistentState() error {
	if s.db == nil {
		return nil
	}
	var state StateSnapshot
	_, exists, err := s.db.GetConfigJSON(sharedStateConfigKey, &state)
	if err != nil {
		return fmt.Errorf("load shared state: %w", err)
	}
	if !exists {
		return nil
	}
	if state.Revision == 0 || state.Data == nil || state.UpdatedAt.IsZero() {
		return fmt.Errorf("load shared state: invalid snapshot")
	}
	s.stateRev = state.Revision
	s.stateData = state.Data
	s.stateUpdatedAt = state.UpdatedAt
	return nil
}

// commitStateLocked publishes a state change only after SQLite transaction commit.
// A failed write preserves the previous in-memory revision and emits no event.
func (s *Server) commitStateLocked(data map[string]any) (StateSnapshot, *APIError) {
	now := time.Now().UTC()
	next := StateSnapshot{Revision: s.stateRev + 1, Data: data, UpdatedAt: now}
	if s.db != nil {
		if err := s.db.PutConfigJSON(sharedStateConfigKey, int64(next.Revision), s.hostID, now.UnixMilli(), next); err != nil {
			return StateSnapshot{}, NewAPIError(ErrCodeInternal, 500, "persist shared state: "+err.Error())
		}
	}
	s.stateData = next.Data
	s.stateRev = next.Revision
	s.stateUpdatedAt = next.UpdatedAt
	snap := s.stateSnapshotLocked()
	s.broadcastAllLocked("state_changed", snap)
	return snap, nil
}

package resourcediag

import (
	"errors"
	"os"
	"path/filepath"
)

// SetPolicy updates the shared hook switch so a running ACP process sees configuration
// changes without having to interrupt its sessions or start a Kong helper to check.
func (m *SessionMarkers) SetPolicy(anyEnabled bool, enabled func(string) bool) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessionEnabled = enabled
	if m.hostOff == !anyEnabled {
		return nil
	}
	m.hostOff = !anyEnabled
	if m.aliasDirReady {
		return m.updateHookSwitchLocked(filepath.Join(m.dir, "antigravity"))
	}
	return nil
}

func (m *SessionMarkers) Enabled(sessionID string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.closed && !m.hostOff && (m.sessionEnabled == nil || m.sessionEnabled(sessionID))
}

func (m *SessionMarkers) updateHookSwitchLocked(dir string) error {
	path := filepath.Join(dir, "enabled")
	if m.hostOff {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return os.WriteFile(path, nil, 0600)
}

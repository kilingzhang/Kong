package kongd

import "strings"

func (m *ExtensionManager) resetSelectionDedupForSession(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	m.bootstrapMu.Lock()
	delete(m.selectionDedup, sid)
	m.bootstrapMu.Unlock()
}

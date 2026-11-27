package kongd

import "strings"

func (m *ExtensionManager) resetSelectionDedupForSession(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	m.rtHooks.bootstrapMu.Lock()
	delete(m.rtHooks.selectionDedup, sid)
	m.rtHooks.bootstrapMu.Unlock()
}

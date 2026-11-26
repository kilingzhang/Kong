//go:build !ios && !android

package kongd

import (
	"context"
	"strings"

	"kong/internal/agentsvc"
)

// ExtensionRuntimeDriver encapsulates plugin-specific runtime integrations (environment
// isolation, startup reconciliation, pre-turn hooks/filtering, HTTP/socket observers, and
// event rewriting) so ExtensionManager stays generic across extension bundles.
type ExtensionRuntimeDriver interface {
	ID() string
	AgentEnv(rec ExtensionRecord) map[string]string
	OnReconcile(curDir string, rec *ExtensionRecord, mf *ExtensionManifest) (manifestMutated bool)
	OnBeforeTurn(ctx context.Context, rec ExtensionRecord, mf ExtensionManifest, bundleDir, projRoot string, in agentsvc.ExtensionBeforeTurnInput)
	ShouldRunBeforeTurnHook(projRoot, bundleDir, sessionID string) bool
	FilterBeforeTurnOutput(outText, projRoot, bundleDir, sessionID string) string
	RewriteOutputText(text, bundleDir string) string
	OnStepObserved(rec ExtensionRecord, projRoot string, in agentsvc.ExtensionStepInput)
	OnApprovalRequest(rec ExtensionRecord, projRoot string, in agentsvc.ExtensionApprovalInput)
	OnTurnSettled(rec ExtensionRecord, mf *ExtensionManifest, projRoot string, in agentsvc.ExtensionSettledInput)
}

// RegisterDriver registers an ExtensionRuntimeDriver on ExtensionManager.
func (m *ExtensionManager) RegisterDriver(drv ExtensionRuntimeDriver) {
	if m == nil || drv == nil {
		return
	}
	id := strings.TrimSpace(drv.ID())
	if id == "" {
		return
	}
	m.driversMu.Lock()
	if m.drivers == nil {
		m.drivers = make(map[string]ExtensionRuntimeDriver)
	}
	m.drivers[id] = drv
	m.driversMu.Unlock()
}

func (m *ExtensionManager) driver(id string) ExtensionRuntimeDriver {
	if m == nil {
		return nil
	}
	m.driversMu.RLock()
	drv := m.drivers[strings.TrimSpace(id)]
	m.driversMu.RUnlock()
	return drv
}

func (m *ExtensionManager) driversSnapshot() map[string]ExtensionRuntimeDriver {
	if m == nil {
		return nil
	}
	m.driversMu.RLock()
	defer m.driversMu.RUnlock()
	if len(m.drivers) == 0 {
		return nil
	}
	cp := make(map[string]ExtensionRuntimeDriver, len(m.drivers))
	for k, v := range m.drivers {
		cp[k] = v
	}
	return cp
}

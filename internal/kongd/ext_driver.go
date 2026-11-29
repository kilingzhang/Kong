//go:build !ios && !android

package kongd

import (
	"context"
	"strings"

	"kong/internal/agentsvc"
	"kong/internal/kongrpc"
)

// ExtensionRuntimeDriver encapsulates plugin-specific runtime integrations (environment
// isolation, startup reconciliation, pre-turn hooks/filtering, HTTP/socket observers, and
// event rewriting) so ExtensionManager stays generic across extension bundles.
type ExtensionRuntimeDriver interface {
	ID() string
	AgentEnv(rec kongrpc.ExtensionRecord) map[string]string
	OnReconcile(curDir string, rec *kongrpc.ExtensionRecord, mf *kongrpc.ExtensionManifest) (manifestMutated bool)
	OnBeforeTurn(ctx context.Context, rec kongrpc.ExtensionRecord, mf kongrpc.ExtensionManifest, bundleDir, projRoot string, in agentsvc.ExtensionBeforeTurnInput)
	ShouldRunBeforeTurnHook(projRoot, bundleDir, sessionID string) bool
	FilterBeforeTurnOutput(outText, projRoot, bundleDir, sessionID string) string
	RewriteOutputText(text, bundleDir string) string
	OnStepObserved(rec kongrpc.ExtensionRecord, projRoot string, in agentsvc.ExtensionStepInput)
	OnApprovalRequest(rec kongrpc.ExtensionRecord, projRoot string, in agentsvc.ExtensionApprovalInput)
	OnTurnSettled(rec kongrpc.ExtensionRecord, mf *kongrpc.ExtensionManifest, projRoot string, in agentsvc.ExtensionSettledInput)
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
	m.rtHooks.driversMu.Lock()
	if m.rtHooks.drivers == nil {
		m.rtHooks.drivers = make(map[string]ExtensionRuntimeDriver)
	}
	m.rtHooks.drivers[id] = drv
	m.rtHooks.driversMu.Unlock()
}

func (m *ExtensionManager) driver(id string) ExtensionRuntimeDriver {
	if m == nil {
		return nil
	}
	m.rtHooks.driversMu.RLock()
	drv := m.rtHooks.drivers[strings.TrimSpace(id)]
	m.rtHooks.driversMu.RUnlock()
	return drv
}

func (m *ExtensionManager) driversSnapshot() map[string]ExtensionRuntimeDriver {
	if m == nil {
		return nil
	}
	m.rtHooks.driversMu.RLock()
	defer m.rtHooks.driversMu.RUnlock()
	if len(m.rtHooks.drivers) == 0 {
		return nil
	}
	cp := make(map[string]ExtensionRuntimeDriver, len(m.rtHooks.drivers))
	for k, v := range m.rtHooks.drivers {
		cp[k] = v
	}
	return cp
}

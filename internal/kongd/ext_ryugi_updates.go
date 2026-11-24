//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"kong/internal/agentsvc"
)

const (
	ryugiUpdateInitialDelay = 5 * time.Minute
	ryugiUpdateInterval     = 12 * time.Hour
	ryugiUpdateRetryDelay   = 15 * time.Minute
	ryugiUpdateRetryLimit   = 3
	ryugiUpdateTimeout      = 4 * time.Minute
)

func isManagedRyugi(rec ExtensionRecord) bool {
	return rec.ID == "ryugi" && rec.Enabled && rec.State == ExtStateActive && rec.Source == "official_catalog"
}

func (s *Server) runRyugiUpdates(ctx context.Context) {
	timer := time.NewTimer(ryugiUpdateInitialDelay)
	defer timer.Stop()

	manual, retries := false, 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-s.ryugiUpdateRequests:
			manual, retries = true, 0
		}
		if ctx.Err() != nil {
			return
		}
		checkCtx, cancel := context.WithTimeout(ctx, ryugiUpdateTimeout)
		waiting := s.extMgr.checkRyugiUpdate(checkCtx, s.agent, manual)
		cancel()

		delay := ryugiUpdateInterval
		if waiting && retries < ryugiUpdateRetryLimit {
			retries++
			delay = ryugiUpdateRetryDelay
		} else {
			manual, retries = false, 0
		}
		timer.Reset(delay)
	}
}

func (m *ExtensionManager) setRyugiUpdateStatus(state, detail string) {
	m.mu.Lock()
	if !isManagedRyugi(m.index.Items["ryugi"]) {
		state, detail = "", ""
	}
	changed := m.ryugiUpdateState != state || m.ryugiUpdateError != detail
	m.ryugiUpdateState, m.ryugiUpdateError = state, detail
	m.mu.Unlock()
	if changed {
		m.notifyChanged(false)
	}
}

// checkRyugiUpdate returns true when a later idle check is needed. Only the daemon
// worker calls it, so scheduled and requested checks share one queue.
func (m *ExtensionManager) checkRyugiUpdate(ctx context.Context, agent *agentsvc.Service, manual bool) bool {
	m.mu.RLock()
	rec := m.index.Items["ryugi"]
	m.mu.RUnlock()
	if !isManagedRyugi(rec) {
		return false
	}
	m.setRyugiUpdateStatus("checking", "")

	release, runtime, update, err := m.ryugiUpdateCandidate(ctx, rec, manual)
	if err != nil {
		m.setRyugiUpdateStatus("failed", err.Error())
		return false
	}
	if !update {
		m.setRyugiUpdateStatus("current", "")
		return false
	}
	if !m.tryAcquireIdleRyugi(agent) {
		m.setRyugiUpdateStatus("waiting_for_idle", "")
		return true
	}
	m.ryugiUseMu.Unlock()

	m.setRyugiUpdateStatus("applying", "")
	_, err = m.Install(ctx, PluginInstallInput{
		ID:            "ryugi",
		automatic:     true,
		ryugiRelease:  &release,
		ryugiRuntime:  &runtime,
		ryugiPrevious: &rec,
	})
	switch {
	case errors.Is(err, errRyugiUpdateBusy):
		m.setRyugiUpdateStatus("waiting_for_idle", "")
		return true
	case errors.Is(err, errRyugiUpdateSuperseded):
		m.setRyugiUpdateStatus("", "")
	case err != nil:
		m.setRyugiUpdateStatus("failed", err.Error())
	default:
		m.setRyugiUpdateStatus("updated", "")
	}
	return false
}

func (m *ExtensionManager) tryAcquireIdleRyugi(agent *agentsvc.Service) bool {
	if !m.ryugiUseMu.TryLock() {
		return false
	}
	if !m.ryugiIdle(agent) {
		m.ryugiUseMu.Unlock()
		return false
	}
	return true
}

func (m *ExtensionManager) ryugiUpdateCandidate(ctx context.Context, rec ExtensionRecord, manual bool) (ryugiRelease, ryugiRuntimeRelease, bool, error) {
	release, err := m.resolveRyugiRelease(ctx, "")
	if err != nil {
		return ryugiRelease{}, ryugiRuntimeRelease{}, false, err
	}
	runtime, err := m.latestRyugiRuntime(ctx)
	if err != nil {
		return ryugiRelease{}, ryugiRuntimeRelease{}, false, err
	}
	update, err := shouldUpdateRyugi(rec, release.Version, runtime.Version, manual)
	return release, runtime, update, err
}

func shouldUpdateRyugi(rec ExtensionRecord, bundleVersion, runtimeVersion string, manual bool) (bool, error) {
	if !manual && bundleVersion == rec.RolledBackVersion && runtimeVersion == rec.RolledBackRuntimeVersion {
		return false, nil
	}
	installed := rec.UpstreamVersion
	if installed == "" {
		installed = rec.CurrentVersion
	}
	bundleOrder, err := CompareExtensionVersions(bundleVersion, installed)
	if err != nil {
		return false, fmt.Errorf("compare Ryugi bundle versions: %w", err)
	}
	runtimeOrder := 1 // Migrate previously installed versions with no pinned runtime.
	if rec.RuntimeVersion != "" {
		runtimeOrder, err = CompareExtensionVersions(runtimeVersion, rec.RuntimeVersion)
		if err != nil {
			return false, fmt.Errorf("compare Ryugi runtime versions: %w", err)
		}
	}
	return bundleOrder >= 0 && runtimeOrder >= 0 && (bundleOrder > 0 || runtimeOrder > 0), nil
}

// ryugiIdle is checked with the write lease held, excluding new view tickets,
// proxy requests, and watcher deliveries from entering during the swap.
func (m *ExtensionManager) ryugiIdle(agent *agentsvc.Service) bool {
	m.ticketMu.Lock()
	now := time.Now()
	for _, entry := range m.tickets {
		if entry.pluginID == "ryugi" && now.Before(entry.expiresAt) {
			m.ticketMu.Unlock()
			return false
		}
	}
	m.ticketMu.Unlock()
	return agent == nil || (agent.ActiveTurnCount() == 0 && !agent.HasPendingExtensionFeedback("ryugi"))
}

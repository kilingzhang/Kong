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

// RequestManualRyugiUpdate elevates the next or in-flight Ryugi update check to manual
// so user-triggered updates proceed without waiting for unrelated sessions.
func (m *ExtensionManager) RequestManualRyugiUpdate() {
	m.ryugi.manualUpdate.Store(true)
}

// RequestForceRyugiUpdate elevates the next or in-flight Ryugi update check to a forced
// restart-and-update, revoking active preview tickets and force-stopping managed Ryugi
// processes if graceful shutdown fails.
func (m *ExtensionManager) RequestForceRyugiUpdate() {
	m.ryugi.forceUpdate.Store(true)
	m.ryugi.manualUpdate.Store(true)
}

func (m *ExtensionManager) consumeManualRyugiUpdate() bool {
	return m.ryugi.manualUpdate.Swap(false)
}

func (m *ExtensionManager) consumeForceRyugiUpdate() bool {
	return m.ryugi.forceUpdate.Swap(false)
}

func (m *ExtensionManager) hasPendingRyugiRequest() bool {
	return m.ryugi.manualUpdate.Load() || m.ryugi.forceUpdate.Load()
}

// beginRyugiUpdateRequest records an explicit check/force update request and
// transitions status to "checking" synchronously unless an install is already applying.
func (m *ExtensionManager) beginRyugiUpdateRequest(force bool) (state, detail string, trigger bool) {
	m.mu.Lock()
	if !isManagedRyugi(m.index.Items["ryugi"]) {
		m.mu.Unlock()
		return "", "", false
	}
	if m.ryugi.updateState == "applying" {
		st, errStr := m.ryugi.updateState, m.ryugi.updateError
		m.mu.Unlock()
		return st, errStr, false
	}
	if force {
		m.ryugi.forceUpdate.Store(true)
	}
	m.ryugi.manualUpdate.Store(true)
	changed := m.ryugi.updateState != "checking" || m.ryugi.updateError != ""
	m.ryugi.updateState, m.ryugi.updateError = "checking", ""
	m.mu.Unlock()
	m.ryugi.waitingForIdle.Store(false)
	if changed {
		m.notifyChanged(false)
	}
	return "checking", "", true
}

// IsWaitingForRyugiUpdate reports whether background Ryugi auto-update is waiting for idle.
func (m *ExtensionManager) IsWaitingForRyugiUpdate() bool {
	return m.ryugi.waitingForIdle.Load()
}

func (s *Server) signalRyugiIdle() {
	if s == nil || s.lifecycle.ryugiIdleSignals == nil {
		return
	}
	select {
	case s.lifecycle.ryugiIdleSignals <- struct{}{}:
	default:
	}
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
		case <-s.lifecycle.ryugiIdleSignals:
			manual, retries = false, 0
		case <-s.lifecycle.ryugiUpdateRequests:
			manual, retries = true, 0
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		if ctx.Err() != nil {
			return
		}
		checkCtx, cancel := context.WithTimeout(ctx, ryugiUpdateTimeout)
		waiting := s.extMgr.checkRyugiUpdate(checkCtx, s.agent, manual)
		cancel()
		manual = false
		if ctx.Err() != nil {
			return
		}
		if !waiting {
			select {
			case <-s.lifecycle.ryugiIdleSignals:
			default:
			}
			if !s.extMgr.hasPendingRyugiRequest() {
				select {
				case <-s.lifecycle.ryugiUpdateRequests:
				default:
				}
			}
		}

		delay := ryugiUpdateInterval
		if waiting && retries < ryugiUpdateRetryLimit {
			retries++
			delay = s.extMgr.nextRyugiRetryDelay(s.agent, ryugiUpdateRetryDelay)
		} else {
			retries = 0
		}
		timer.Reset(delay)
	}
}

func (m *ExtensionManager) setRyugiUpdateStatus(state, detail string) {
	m.mu.Lock()
	if !isManagedRyugi(m.index.Items["ryugi"]) {
		state, detail = "", ""
	}
	changed := m.ryugi.updateState != state || m.ryugi.updateError != detail
	m.ryugi.updateState, m.ryugi.updateError = state, detail
	m.mu.Unlock()
	m.ryugi.waitingForIdle.Store(state == "waiting_for_idle")
	if changed {
		m.notifyChanged(false)
	}
}

// checkRyugiUpdate returns true when a later idle check is needed. Only the daemon
// worker calls it, so scheduled and requested checks share one queue.
func (m *ExtensionManager) checkRyugiUpdate(ctx context.Context, agent *agentsvc.Service, manual bool) bool {
	force := m.consumeForceRyugiUpdate()
	if m.consumeManualRyugiUpdate() || force {
		manual = true
	}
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
	if m.consumeForceRyugiUpdate() {
		force = true
		manual = true
	}
	if m.consumeManualRyugiUpdate() {
		manual = true
	}
	if !manual {
		if !m.tryAcquireIdleRyugi(agent) {
			m.setRyugiUpdateStatus("waiting_for_idle", "")
			// Re-check once after publishing waiting_for_idle so a concurrent turn
			// completion before this store cannot lose its wakeup signal.
			if !m.tryAcquireIdleRyugi(agent) {
				return true
			}
		}
		m.ryugi.useMu.Unlock()
	}

	m.setRyugiUpdateStatus("applying", "")
	_, err = m.Install(ctx, PluginInstallInput{
		ID: "ryugi",
		ryugi: pluginRyugiInstallCtx{
			automatic:     true,
			ryugiManual:   manual,
			ryugiForce:    force,
			ryugiRelease:  &release,
			ryugiRuntime:  &runtime,
			ryugiPrevious: &rec,
		},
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

func (m *ExtensionManager) tryAcquireRyugiWriteLease(ctx context.Context, wait time.Duration) bool {
	if m.ryugi.useMu.TryLock() {
		return true
	}
	if wait <= 0 {
		return false
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		case <-ticker.C:
			if m.ryugi.useMu.TryLock() {
				return true
			}
		}
	}
}

func (m *ExtensionManager) nextRyugiRetryDelay(agent *agentsvc.Service, fallback time.Duration) time.Duration {
	if agent != nil && (agent.ActiveTurnCount() > 0 || agent.HasPendingExtensionFeedback("ryugi")) {
		return fallback
	}
	now := time.Now()
	var earliest time.Time
	m.ticketMu.Lock()
	for _, entry := range m.tickets {
		if entry.pluginID == "ryugi" && now.Before(entry.expiresAt) {
			if earliest.IsZero() || entry.expiresAt.Before(earliest) {
				earliest = entry.expiresAt
			}
		}
	}
	m.ticketMu.Unlock()
	if earliest.IsZero() {
		if wait := 50 * time.Millisecond; wait < fallback {
			return wait
		}
		return fallback
	}
	wait := earliest.Sub(now) + 50*time.Millisecond
	if wait < 25*time.Millisecond {
		wait = 25 * time.Millisecond
	}
	if wait < fallback {
		return wait
	}
	return fallback
}

func (m *ExtensionManager) tryAcquireIdleRyugi(agent *agentsvc.Service) bool {
	if !m.ryugi.useMu.TryLock() {
		return false
	}
	if !m.ryugiIdle(agent) {
		m.ryugi.useMu.Unlock()
		return false
	}
	return true
}

func (m *ExtensionManager) ryugiUpdateCandidate(ctx context.Context, rec ExtensionRecord, _ bool) (ryugiRelease, ryugiRuntimeRelease, bool, error) {
	release, err := m.resolveRyugiRelease(ctx, "")
	if err != nil {
		return ryugiRelease{}, ryugiRuntimeRelease{}, false, err
	}
	runtime, err := m.latestRyugiRuntime(ctx)
	if err != nil {
		return ryugiRelease{}, ryugiRuntimeRelease{}, false, err
	}
	update, err := shouldUpdateRyugi(rec, release.Version, runtime.Version)
	return release, runtime, update, err
}

func shouldUpdateRyugi(rec ExtensionRecord, bundleVersion, runtimeVersion string) (bool, error) {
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

//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongrpc"
)

const (
	artideckUpdateInitialDelay = 5 * time.Minute
	artideckUpdateInterval     = 12 * time.Hour
	artideckUpdateRetryDelay   = 15 * time.Minute
	artideckUpdateRetryLimit   = 3
	artideckUpdateTimeout      = 4 * time.Minute
)

func isManagedArtideck(rec kongrpc.ExtensionRecord) bool {
	return rec.ID == "artideck" && rec.Enabled && rec.State == kongrpc.ExtStateActive && rec.Source == "official_catalog"
}

// RequestManualArtideckUpdate elevates the next or in-flight Artideck update check to manual
// so user-triggered updates proceed without waiting for unrelated sessions.
func (m *ExtensionManager) RequestManualArtideckUpdate() {
	m.artideck.manualUpdate.Store(true)
}

// RequestForceArtideckUpdate elevates the next or in-flight Artideck update check to a forced
// restart-and-update, revoking active preview tickets and force-stopping managed Artideck
// processes if graceful shutdown fails.
func (m *ExtensionManager) RequestForceArtideckUpdate() {
	m.artideck.forceUpdate.Store(true)
	m.artideck.manualUpdate.Store(true)
}

func (m *ExtensionManager) consumeManualArtideckUpdate() bool {
	return m.artideck.manualUpdate.Swap(false)
}

func (m *ExtensionManager) consumeForceArtideckUpdate() bool {
	return m.artideck.forceUpdate.Swap(false)
}

func (m *ExtensionManager) hasPendingArtideckRequest() bool {
	return m.artideck.manualUpdate.Load() || m.artideck.forceUpdate.Load()
}

// beginArtideckUpdateRequest records an explicit check/force update request and
// transitions status to "checking" synchronously unless an install is already applying.
func (m *ExtensionManager) beginArtideckUpdateRequest(force bool) (state, detail string, trigger bool) {
	m.mu.Lock()
	if !isManagedArtideck(m.index.Items["artideck"]) {
		m.mu.Unlock()
		return "", "", false
	}
	if m.artideck.updateState == "applying" {
		st, errStr := m.artideck.updateState, m.artideck.updateError
		m.mu.Unlock()
		return st, errStr, false
	}
	if force {
		m.artideck.forceUpdate.Store(true)
	}
	m.artideck.manualUpdate.Store(true)
	changed := m.artideck.updateState != "checking" || m.artideck.updateError != ""
	m.artideck.updateState, m.artideck.updateError = "checking", ""
	m.mu.Unlock()
	m.artideck.waitingForIdle.Store(false)
	if changed {
		m.notifyChanged(false)
	}
	return "checking", "", true
}

// IsWaitingForArtideckUpdate reports whether background Artideck auto-update is waiting for idle.
func (m *ExtensionManager) IsWaitingForArtideckUpdate() bool {
	return m.artideck.waitingForIdle.Load()
}

func (s *Server) signalArtideckIdle() {
	if s == nil || s.lifecycle.artideckIdleSignals == nil {
		return
	}
	select {
	case s.lifecycle.artideckIdleSignals <- struct{}{}:
	default:
	}
}

func (s *Server) runArtideckUpdates(ctx context.Context) {
	timer := time.NewTimer(artideckUpdateInitialDelay)
	defer timer.Stop()

	manual, retries := false, 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-s.lifecycle.artideckIdleSignals:
			manual, retries = false, 0
		case <-s.lifecycle.artideckUpdateRequests:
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
		checkCtx, cancel := context.WithTimeout(ctx, artideckUpdateTimeout)
		waiting := s.extMgr.checkArtideckUpdate(checkCtx, s.agent, manual)
		cancel()
		manual = false
		if ctx.Err() != nil {
			return
		}
		if !waiting {
			select {
			case <-s.lifecycle.artideckIdleSignals:
			default:
			}
			if !s.extMgr.hasPendingArtideckRequest() {
				select {
				case <-s.lifecycle.artideckUpdateRequests:
				default:
				}
			}
		}

		delay := artideckUpdateInterval
		if waiting && retries < artideckUpdateRetryLimit {
			retries++
			delay = s.extMgr.nextArtideckRetryDelay(s.agent, artideckUpdateRetryDelay)
		} else {
			retries = 0
		}
		timer.Reset(delay)
	}
}

func (m *ExtensionManager) setArtideckUpdateStatus(state, detail string) {
	m.mu.Lock()
	if !isManagedArtideck(m.index.Items["artideck"]) {
		state, detail = "", ""
	}
	nextPhase, nextTarget := m.artideck.updatePhase, m.artideck.updateTargetVersion
	if state != "applying" {
		nextPhase, nextTarget = "", ""
	}
	changed := m.artideck.updateState != state || m.artideck.updateError != detail ||
		m.artideck.updatePhase != nextPhase || m.artideck.updateTargetVersion != nextTarget
	m.artideck.updateState, m.artideck.updateError = state, detail
	m.artideck.updatePhase, m.artideck.updateTargetVersion = nextPhase, nextTarget
	m.mu.Unlock()
	m.artideck.waitingForIdle.Store(state == "waiting_for_idle")
	if changed {
		m.notifyChanged(false)
	}
}

func (m *ExtensionManager) setArtideckUpdateProgress(phase, targetVersion string) {
	m.mu.Lock()
	if !isManagedArtideck(m.index.Items["artideck"]) || m.artideck.updateState != "applying" {
		m.mu.Unlock()
		return
	}
	nextTarget := m.artideck.updateTargetVersion
	if targetVersion != "" {
		nextTarget = targetVersion
	}
	changed := m.artideck.updatePhase != phase || m.artideck.updateTargetVersion != nextTarget
	m.artideck.updatePhase, m.artideck.updateTargetVersion = phase, nextTarget
	m.mu.Unlock()
	if changed {
		m.notifyChanged(false)
	}
}

// checkArtideckUpdate returns true when a later idle check is needed. Only the daemon
// worker calls it, so scheduled and requested checks share one queue.
func (m *ExtensionManager) checkArtideckUpdate(ctx context.Context, agent *agentsvc.Service, manual bool) bool {
	force := m.consumeForceArtideckUpdate()
	if m.consumeManualArtideckUpdate() || force {
		manual = true
	}
	m.mu.RLock()
	rec := m.index.Items["artideck"]
	m.mu.RUnlock()
	if !isManagedArtideck(rec) {
		return false
	}
	m.setArtideckUpdateStatus("checking", "")

	release, runtime, update, err := m.artideckUpdateCandidate(ctx, rec, manual)
	if err != nil {
		m.setArtideckUpdateStatus("failed", err.Error())
		return false
	}
	if !update {
		m.setArtideckUpdateStatus("current", "")
		return false
	}
	if m.consumeForceArtideckUpdate() {
		force = true
		manual = true
	}
	if m.consumeManualArtideckUpdate() {
		manual = true
	}
	if !manual {
		if !m.tryAcquireIdleArtideck(agent) {
			m.setArtideckUpdateStatus("waiting_for_idle", "")
			// Re-check once after publishing waiting_for_idle so a concurrent turn
			// completion before this store cannot lose its wakeup signal.
			if !m.tryAcquireIdleArtideck(agent) {
				return true
			}
		}
		m.artideck.useMu.Unlock()
	}

	m.setArtideckUpdateStatus("applying", "")
	targetVersion := runtime.Version
	if targetVersion == "" {
		targetVersion = release.Version
	}
	m.setArtideckUpdateProgress("downloading_bundle", targetVersion)
	_, err = m.installWithArtideck(ctx, kongrpc.PluginInstallInput{
		ID: "artideck",
	}, pluginArtideckInstallCtx{
		automatic:        true,
		artideckManual:   manual,
		artideckForce:    force,
		artideckRelease:  &release,
		artideckRuntime:  &runtime,
		artideckPrevious: &rec,
	})
	switch {
	case errors.Is(err, errArtideckUpdateBusy):
		m.setArtideckUpdateStatus("waiting_for_idle", "")
		return true
	case errors.Is(err, errArtideckUpdateSuperseded):
		m.setArtideckUpdateStatus("", "")
	case err != nil:
		m.setArtideckUpdateStatus("failed", err.Error())
	default:
		m.setArtideckUpdateStatus("updated", "")
	}
	return false
}

func (m *ExtensionManager) tryAcquireArtideckWriteLease(ctx context.Context, wait time.Duration) bool {
	if m.artideck.useMu.TryLock() {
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
			if m.artideck.useMu.TryLock() {
				return true
			}
		}
	}
}

func (m *ExtensionManager) nextArtideckRetryDelay(agent *agentsvc.Service, fallback time.Duration) time.Duration {
	if agent != nil && (agent.ActiveTurnCount() > 0 || agent.HasPendingExtensionFeedback("artideck")) {
		return fallback
	}
	now := time.Now()
	var earliest time.Time
	m.ticketMu.Lock()
	for _, entry := range m.tickets {
		if entry.pluginID == "artideck" && now.Before(entry.expiresAt) {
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

func (m *ExtensionManager) tryAcquireIdleArtideck(agent *agentsvc.Service) bool {
	if !m.artideck.useMu.TryLock() {
		return false
	}
	if !m.artideckIdle(agent) {
		m.artideck.useMu.Unlock()
		return false
	}
	return true
}

func (m *ExtensionManager) artideckUpdateCandidate(ctx context.Context, rec kongrpc.ExtensionRecord, _ bool) (artideckRelease, artideckRuntimeRelease, bool, error) {
	release, err := m.resolveArtideckRelease(ctx, "")
	if err != nil {
		return artideckRelease{}, artideckRuntimeRelease{}, false, err
	}
	runtime, err := m.latestArtideckRuntime(ctx)
	if err != nil {
		return artideckRelease{}, artideckRuntimeRelease{}, false, err
	}
	update, err := shouldUpdateArtideck(rec, release.Version, runtime.Version)
	return release, runtime, update, err
}

func shouldUpdateArtideck(rec kongrpc.ExtensionRecord, bundleVersion, runtimeVersion string) (bool, error) {
	installed := rec.UpstreamVersion
	if installed == "" {
		installed = rec.CurrentVersion
	}
	bundleOrder, err := kongrpc.CompareExtensionVersions(bundleVersion, installed)
	if err != nil {
		return false, fmt.Errorf("compare Artideck bundle versions: %w", err)
	}
	runtimeOrder := 1 // Migrate previously installed versions with no pinned runtime.
	if rec.RuntimeVersion != "" {
		runtimeOrder, err = kongrpc.CompareExtensionVersions(runtimeVersion, rec.RuntimeVersion)
		if err != nil {
			return false, fmt.Errorf("compare Artideck runtime versions: %w", err)
		}
	}
	return bundleOrder >= 0 && runtimeOrder >= 0 && (bundleOrder > 0 || runtimeOrder > 0), nil
}

// artideckIdle is checked with the write lease held, excluding new view tickets,
// proxy requests, and watcher deliveries from entering during the swap.
func (m *ExtensionManager) artideckIdle(agent *agentsvc.Service) bool {
	m.ticketMu.Lock()
	now := time.Now()
	for _, entry := range m.tickets {
		if entry.pluginID == "artideck" && now.Before(entry.expiresAt) {
			m.ticketMu.Unlock()
			return false
		}
	}
	m.ticketMu.Unlock()
	return agent == nil || (agent.ActiveTurnCount() == 0 && !agent.HasPendingExtensionFeedback("artideck"))
}

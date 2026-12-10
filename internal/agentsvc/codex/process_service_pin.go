//go:build !ios && !android

package codex

import (
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// codexServiceState reports whether the shared app-server process tree still
// owns a user listener. Codex starts configured MCP servers directly, so those
// direct children count as protected services too.
func (d *Driver) codexServiceState() agentsvc.ServiceProbeState {
	if d == nil {
		return agentsvc.ServiceProbeNone
	}
	d.mu.RLock()
	rootPID := d.procState.rootPID
	proc := d.procState.proc
	closed := d.closed
	probe := d.serviceProbe
	d.mu.RUnlock()
	if proc == nil || closed || rootPID <= 1 {
		return agentsvc.ServiceProbeNone
	}
	return agentsvc.ProbeProviderServiceWithTimeout(rootPID, probe)
}

// setCodexServicePinned projects the shared app-server service pin onto every
// active Codex session so server restarts and auto-archive treat them as busy.
func (d *Driver) setCodexServicePinned(pinned bool) {
	if d == nil {
		return
	}
	d.mu.Lock()
	if pinned {
		d.scheduleCodexServicePinRecheckLocked()
	} else if d.servicePinRecheck != nil {
		d.servicePinRecheck.Stop()
		d.servicePinRecheck = nil
	}
	d.servicePinned = pinned
	d.mu.Unlock()
	if d.svc == nil {
		return
	}
	for _, sess := range d.svc.StoreSnapshot().Sessions {
		if sess.ArchivedAt != nil || agentproto.NormalizeEngine(sess.UserSelection.Driver) != agentproto.EngineCodex {
			continue
		}
		agentsvc.SetSessionServicePinned(d.svc, sess.ID, pinned)
	}
}

func (d *Driver) scheduleCodexServicePinRecheckLocked() {
	if d.closed || d.servicePinRecheck != nil {
		return
	}
	interval := d.servicePinRecheckInterval
	if interval <= 0 {
		interval = agentsvc.DefaultServicePinRecheckInterval
	}
	d.servicePinRecheck = time.AfterFunc(interval, d.recheckCodexServicePin)
}

// recheckCodexServicePin clears a stale service pin after the listener exits
// and retries a deferred binary recycle. It keeps rescheduling while the
// app-server tree still owns a listener.
func (d *Driver) recheckCodexServicePin() {
	d.mu.Lock()
	d.servicePinRecheck = nil
	if d.closed {
		d.mu.Unlock()
		return
	}
	proc := d.procState.proc
	needsRecycle := d.procState.needsRecycle || d.procState.forceRecycle
	d.mu.Unlock()

	if proc == nil {
		d.setCodexServicePinned(false)
		return
	}
	switch d.codexServiceState() {
	case agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown:
		d.setCodexServicePinned(true)
		return
	}

	d.setCodexServicePinned(false)
	if !needsRecycle {
		return
	}
	if d.svc != nil && d.svc.ActiveTurnCount() > 0 {
		return
	}
	_, _ = d.recycleProcess("", false)
}

// stopCodexServicePinRecheck releases the recheck timer during driver close.
func (d *Driver) stopCodexServicePinRecheck() {
	d.mu.Lock()
	if d.servicePinRecheck != nil {
		d.servicePinRecheck.Stop()
		d.servicePinRecheck = nil
	}
	d.mu.Unlock()
}

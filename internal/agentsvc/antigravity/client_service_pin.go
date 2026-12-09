//go:build !ios && !android

package antigravity

import (
	"context"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

const defaultAntigravityServicePinRecheckInterval = 30 * time.Second

// antigravityClientServiceState reports whether the shared agy process tree
// still contains a user-started listener. The client may serve several
// threads, so any listener must keep the whole process alive. An unknown probe
// is treated like a live service so the process is never closed blindly.
func (d *Driver) antigravityClientServiceState(client *agyACPClient) agentsvc.ServiceProbeState {
	if d == nil || client == nil {
		return agentsvc.ServiceProbeNone
	}
	d.agy.rt.mu.Lock()
	probe := d.agy.rt.serviceProbe
	d.agy.rt.mu.Unlock()
	if probe != nil {
		return probe(client.pipes.PID)
	}
	if client.pipes.PID <= 1 {
		return agentsvc.ServiceProbeNone
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return agentsvc.ProbeProviderService(ctx, client.pipes.PID)
}

// antigravityClientHasDetachedService reports whether the shared client may
// still own a user service.
func (d *Driver) antigravityClientHasDetachedService(client *agyACPClient) bool {
	return d.antigravityClientServiceState(client) != agentsvc.ServiceProbeNone
}

// setAntigravityClientPinned projects the shared client's service pin onto
// every loaded session it serves. A shared agy process cannot be recycled for
// one session without terminating services owned by the others.
func (d *Driver) setAntigravityClientPinned(client *agyACPClient, pinned bool) {
	if d == nil || d.svc == nil || client == nil {
		return
	}
	var threadIDs []string
	d.agy.rt.mu.Lock()
	for threadID, meta := range d.agy.rt.loadedSessions {
		if meta.client == client {
			threadIDs = append(threadIDs, threadID)
		}
	}
	d.agy.rt.mu.Unlock()
	d.setAntigravityThreadIDsPinned(threadIDs, pinned)
}

func (d *Driver) setAntigravityThreadIDsPinned(threadIDs []string, pinned bool) {
	if d == nil || d.svc == nil {
		return
	}
	seen := make(map[string]struct{}, len(threadIDs))
	for _, threadID := range threadIDs {
		if strings.TrimSpace(threadID) == "" {
			continue
		}
		sess, _, ok := d.svc.FindSessionByThreadID(threadID)
		if !ok || sess.ID == "" {
			continue
		}
		if _, dup := seen[sess.ID]; dup {
			continue
		}
		seen[sess.ID] = struct{}{}
		_, _, _ = d.svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			if st.PinnedByService == pinned {
				return false
			}
			st.PinnedByService = pinned
			return true
		})
	}
}

// scheduleAntigravityServicePinRecheck re-probes a pinned shared client until
// the user listener exits. Without this, a pin set by a deferred restart would
// keep every session busy forever.
func (d *Driver) scheduleAntigravityServicePinRecheck() {
	if d == nil {
		return
	}
	d.agy.rt.mu.Lock()
	defer d.agy.rt.mu.Unlock()
	if d.agy.rt.closing || d.agy.rt.servicePinRecheck != nil {
		return
	}
	d.agy.rt.servicePinRecheck = time.AfterFunc(defaultAntigravityServicePinRecheckInterval, d.recheckAntigravityServicePins)
}

func (d *Driver) recheckAntigravityServicePins() {
	d.agy.rt.mu.Lock()
	d.agy.rt.servicePinRecheck = nil
	if d.agy.rt.closing {
		d.agy.rt.mu.Unlock()
		return
	}
	var clients []*agyACPClient
	if d.agy.rt.client != nil {
		clients = append(clients, d.agy.rt.client)
	}
	if d.agy.rt.restrictedClient != nil {
		clients = append(clients, d.agy.rt.restrictedClient)
	}
	pending := d.agy.rt.restartPending
	d.agy.rt.mu.Unlock()

	if len(clients) == 0 {
		d.agy.rt.mu.Lock()
		d.agy.rt.restartPending = false
		d.agy.rt.mu.Unlock()
		d.clearAllAntigravityServicePins()
		return
	}

	anyService := false
	for _, client := range clients {
		if d.antigravityClientServiceState(client) != agentsvc.ServiceProbeNone {
			d.setAntigravityClientPinned(client, true)
			anyService = true
			continue
		}
		d.setAntigravityClientPinned(client, false)
	}

	if pending {
		if d.hasAntigravityBackgroundWork(time.Now()) {
			d.scheduleAntigravityServicePinRecheck()
			return
		}
		_, deferred := d.recycleIdleAntigravityClients()
		if deferred {
			anyService = true
		} else {
			d.agy.rt.mu.Lock()
			d.agy.rt.restartPending = false
			d.agy.rt.mu.Unlock()
		}
	}
	if anyService {
		d.scheduleAntigravityServicePinRecheck()
	}
}

func (d *Driver) clearAllAntigravityServicePins() {
	if d == nil || d.svc == nil {
		return
	}
	for _, sess := range d.svc.StoreSnapshot().Sessions {
		if sess.ArchivedAt != nil || agentproto.NormalizeEngine(sess.UserSelection.Driver) != agentproto.EngineAntigravity || !sess.PinnedByService {
			continue
		}
		_, _, _ = d.svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			if !st.PinnedByService {
				return false
			}
			st.PinnedByService = false
			return true
		})
	}
}

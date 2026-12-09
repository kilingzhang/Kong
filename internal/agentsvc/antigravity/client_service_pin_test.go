//go:build !ios && !android

package antigravity

import (
	"testing"

	"kong/internal/agentsvc"
)

func TestRecycleAntigravityClientKeepsServiceOwner(t *testing.T) {
	for _, state := range []agentsvc.ServiceProbeState{agentsvc.ServiceProbeFound, agentsvc.ServiceProbeUnknown} {
		t.Run(stateName(state), func(t *testing.T) {
			svc, _ := setupIsolatedAntigravityService(t, newMockACPPeer(t), nil)
			d := mustAgyDriver(t, svc)
			client := &agyACPClient{closed: true, reqCancel: func() {}}
			client.pipes.PID = 4242
			d.agy.rt.mu.Lock()
			d.agy.rt.client = client
			d.agy.rt.serviceProbe = func(int) agentsvc.ServiceProbeState { return state }
			d.agy.rt.mu.Unlock()

			restarted, deferred := d.recycleAntigravityClient()
			if restarted || !deferred {
				t.Fatalf("recycle = (%v, %v), want (false, true)", restarted, deferred)
			}
			d.agy.rt.mu.Lock()
			kept := d.agy.rt.client == client
			d.agy.rt.mu.Unlock()
			if !kept {
				t.Fatal("service-owning client was recycled")
			}
		})
	}
}

func TestRecycleAntigravityClientClosesWhenNoService(t *testing.T) {
	svc, _ := setupIsolatedAntigravityService(t, newMockACPPeer(t), nil)
	d := mustAgyDriver(t, svc)
	client := &agyACPClient{closed: true, reqCancel: func() {}}
	client.pipes.PID = 4243
	d.agy.rt.mu.Lock()
	d.agy.rt.client = client
	d.agy.rt.serviceProbe = func(int) agentsvc.ServiceProbeState { return agentsvc.ServiceProbeNone }
	d.agy.rt.mu.Unlock()

	restarted, deferred := d.recycleAntigravityClient()
	if !restarted || deferred {
		t.Fatalf("recycle = (%v, %v), want (true, false)", restarted, deferred)
	}
	d.agy.rt.mu.Lock()
	stillSet := d.agy.rt.client == client
	d.agy.rt.mu.Unlock()
	if stillSet {
		t.Fatal("client without a service stayed in the active slot")
	}
}

func TestAntigravityRestartRuntimeDefersForServiceOwner(t *testing.T) {
	svc, _ := setupIsolatedAntigravityService(t, newMockACPPeer(t), nil)
	d := mustAgyDriver(t, svc)
	client := &agyACPClient{closed: true, reqCancel: func() {}}
	client.pipes.PID = 4244
	d.agy.rt.mu.Lock()
	d.agy.rt.client = client
	d.agy.rt.serviceProbe = func(int) agentsvc.ServiceProbeState { return agentsvc.ServiceProbeFound }
	d.agy.rt.mu.Unlock()

	if restarted, deferred := d.RestartRuntime(false); restarted || !deferred {
		t.Fatalf("RestartRuntime = (%v, %v), want (false, true)", restarted, deferred)
	}
	d.agy.rt.mu.Lock()
	kept := d.agy.rt.client == client
	pending := d.agy.rt.restartPending
	d.agy.rt.mu.Unlock()
	if !kept {
		t.Fatal("service-owning client was recycled")
	}
	if !pending {
		t.Fatal("deferred restart did not stay pending")
	}
}

func TestAntigravityServicePinRecheckRecyclesAfterListenerExits(t *testing.T) {
	svc, _ := setupIsolatedAntigravityService(t, newMockACPPeer(t), nil)
	d := mustAgyDriver(t, svc)
	client := &agyACPClient{closed: true, reqCancel: func() {}}
	client.pipes.PID = 4245
	d.agy.rt.mu.Lock()
	d.agy.rt.client = client
	d.agy.rt.serviceProbe = func(int) agentsvc.ServiceProbeState { return agentsvc.ServiceProbeFound }
	d.agy.rt.mu.Unlock()

	if restarted, deferred := d.recycleAntigravityClient(); restarted || !deferred {
		t.Fatalf("recycle = (%v, %v), want (false, true)", restarted, deferred)
	}
	d.agy.rt.mu.Lock()
	d.agy.rt.serviceProbe = func(int) agentsvc.ServiceProbeState { return agentsvc.ServiceProbeNone }
	d.agy.rt.mu.Unlock()

	d.recheckAntigravityServicePins()

	d.agy.rt.mu.Lock()
	stillSet := d.agy.rt.client == client
	pending := d.agy.rt.restartPending
	d.agy.rt.mu.Unlock()
	if stillSet {
		t.Fatal("client stayed alive after its service listener exited")
	}
	if pending {
		t.Fatal("restart stayed pending after the client was recycled")
	}
}

func stateName(state agentsvc.ServiceProbeState) string {
	switch state {
	case agentsvc.ServiceProbeFound:
		return "found"
	case agentsvc.ServiceProbeUnknown:
		return "unknown"
	default:
		return "none"
	}
}

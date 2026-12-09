package nodebridge

import (
	"context"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func (b *Bridge) loopbackInst(nodeID string, port int) *loopbackPortProxy {
	key := loopbackKey{nodeID: normalizeNodeTarget(nodeID), port: port}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ports == nil {
		return nil
	}
	return b.ports[key]
}

func (b *Bridge) deviceInst(nodeID string) *deviceLoopbackProxy {
	normNode := normalizeNodeTarget(nodeID)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.devices == nil {
		return nil
	}
	return b.devices[normNode]
}

// LoopbackTicketForTest returns the cached loopback ticket for nodeID/port in tests.
func (b *Bridge) LoopbackTicketForTest(nodeID string, port int) string {
	inst := b.loopbackInst(nodeID, port)
	if inst == nil {
		return ""
	}
	if cur := inst.ticket.Load(); cur != nil {
		return cur.Ticket
	}
	return ""
}

// SetLoopbackTicketForTest overwrites the cached loopback ticket for nodeID/port in tests.
func (b *Bridge) SetLoopbackTicketForTest(nodeID string, port int, ticket string, expiresAtMs int64) {
	inst := b.loopbackInst(nodeID, port)
	if inst == nil {
		return
	}
	inst.ticket.Store(&kongrpc.LoopbackTicketOutput{
		Ticket:      ticket,
		ExpiresAtMs: expiresAtMs,
	})
}

// InvalidateLoopbackTicketForTest invokes loopback ticket invalidation in tests.
func (b *Bridge) InvalidateLoopbackTicketForTest(nodeID string, port int, bad string) {
	if inst := b.loopbackInst(nodeID, port); inst != nil {
		inst.invalidateTicket(bad)
	}
}

// DeviceTicketForTest returns the cached device hub ticket for nodeID in tests.
func (b *Bridge) DeviceTicketForTest(nodeID string) string {
	inst := b.deviceInst(nodeID)
	if inst == nil {
		return ""
	}
	if cur := inst.ticket.Load(); cur != nil {
		return cur.Ticket
	}
	return ""
}

// SetDeviceTicketForTest overwrites the cached device hub ticket for nodeID in tests.
func (b *Bridge) SetDeviceTicketForTest(nodeID string, ticket string, expiresAtMs int64) {
	inst := b.deviceInst(nodeID)
	if inst == nil {
		return
	}
	inst.ticket.Store(&kongproto.HubTicketOutput{
		Ticket:      ticket,
		ExpiresAtMs: expiresAtMs,
	})
}

// InvalidateDeviceTicketForTest invokes device hub ticket invalidation in tests.
func (b *Bridge) InvalidateDeviceTicketForTest(nodeID string, bad string) {
	if inst := b.deviceInst(nodeID); inst != nil {
		inst.invalidateTicket(bad)
	}
}

// EnsureDeviceTicketForTest mints or returns the cached device hub ticket for nodeID in tests.
func (b *Bridge) EnsureDeviceTicketForTest(ctx context.Context, cli *kongrpc.Client, nodeID string) (string, error) {
	inst := b.deviceInst(nodeID)
	if inst == nil {
		return "", nil
	}
	return inst.ensureTicket(ctx, cli)
}

// MapForwardedPorts lets one computer stand in for both ends of a Route.
func (r *Route) MapForwardedPorts(f func(int) int) { r.remotePort = f }

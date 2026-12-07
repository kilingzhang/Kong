package remotedesktop

import (
	"context"
	"errors"
	"strings"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// ErrHostNeedsPairing means the host has not paired this device for remote
// desktop yet, so nothing can be streamed from it.
var ErrHostNeedsPairing = errRemoteDesktopNeedsPairing

// ErrHostNoEncryptedRoute means no encrypted route to the host is available.
var ErrHostNoEncryptedRoute = errRemoteDesktopNoEncryptedRoute

// HostForServer returns the paired remote desktop host behind a session's
// serverID, with the dial credentials filled in, or false when serverID is
// this device or no paired host matches it.
func (r *Controller) HostForServer(serverID string) (kongproto.HostRecord, bool) {
	sid := kit.NormalizeServerID(serverID)
	if r == nil || sid == "" || sid == kit.LocalServerID {
		return kongproto.HostRecord{}, false
	}
	for _, rec := range r.host.RemoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		if strings.EqualFold(rec.ID, sid) || strings.EqualFold(rec.HostID, sid) {
			return r.enrichRemoteDesktopHostRecord(rec), true
		}
	}
	return kongproto.HostRecord{}, false
}

// HostLabel is the name to show for rec.
func HostLabel(rec kongproto.HostRecord) string {
	return remoteDesktopRecordDisplayLabel(rec)
}

// DialHost opens the same encrypted control connection to rec that remote
// desktop streams over. The caller closes the client.
func (r *Controller) DialHost(ctx context.Context, rec kongproto.HostRecord) (*kongrpc.Client, error) {
	if r == nil {
		return nil, errors.New("remote desktop is unavailable")
	}
	rec = r.enrichRemoteDesktopHostRecord(rec)
	device, _ := gateway.PairingDeviceProof(kongproto.PairingProofConnection, rec.Token)
	return dialRemoteDesktopControl(ctx, remoteDesktopDialOptions{
		Record:          rec,
		PrimaryEndpoint: r.desktopEndpointFor(rec),
		StateDir:        r.host.StateDir(),
		AllowSSH:        r.host.IsDesktopPlatform(),
		LocalNet:        r.host.LocalNetSnapshot(),
		ClientLabel:     r.host.ClientLabelLookup()(ctx),
		PairingDevice:   device,
		AskpassHandler:  r.host.AskpassHandlerForHost(rec.ID, kit.DisplayHostLabel(rec.Label)),
		P2PDialFor:      r.host.P2PDialFor,
	})
}

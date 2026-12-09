package remotedesktop

import (
	"context"
	"errors"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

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
		ViaServer:       r.host.IsDesktopPlatform(),
		ClientLabel:     r.host.ClientLabelLookup()(ctx),
		PairingDevice:   device,
	})
}

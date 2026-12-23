package remotedesktop

import (
	"context"
	"errors"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// ErrHostNeedsPairing means the host has not paired this device for remote
// desktop yet, so nothing can be streamed from it.
var ErrHostNeedsPairing = errors.New("remote page: device is not authorized")

// ErrHostNoEncryptedRoute means no encrypted route to the host is available.
var ErrHostNoEncryptedRoute = errRemoteDesktopNoEncryptedRoute

// HostForServer returns the paired remote desktop host behind a session's
// serverID, with the dial credentials filled in, or false when serverID is
// this device or no paired host matches it.
func (r *Controller) HostForServer(serverID string) (kongproto.HostRecord, bool) {
	sid := kit.NormalizeServerID(serverID)
	if r == nil {
		return kongproto.HostRecord{}, false
	}
	if sid == "" || sid == kit.LocalServerID {
		return r.mobileIngressRemoteDesktopHost()
	}
	if rec, ok := r.mobileIngressRemoteDesktopHost(); ok && (strings.EqualFold(rec.ID, sid) || strings.EqualFold(rec.HostID, sid)) {
		return rec, true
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
	client, err := dialRemoteDesktopControl(ctx, remoteDesktopDialOptions{
		Record:          rec,
		PrimaryEndpoint: r.desktopEndpointFor(rec),
		StateDir:        r.host.StateDir(),
		ViaServer:       r.host.IsDesktopPlatform(),
		ClientLabel:     r.host.ClientLabelLookup()(ctx),
	})
	if remoteDesktopIsNotYours(err) {
		return nil, errors.Join(ErrHostNeedsPairing, err)
	}
	return client, err
}

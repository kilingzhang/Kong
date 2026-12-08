package devices

import (
	"strings"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

type mobilePairingTestHost struct {
	*fakeHost
	t *testing.T
}

func (h *mobilePairingTestHost) RemoteHostStore() RemoteHostStore {
	h.t.Fatal("a mobile pairing code must not be sent to the current gateway for redemption")
	return nil
}

func TestMobilePairingCodeWaitsForLocalGatewayStore(t *testing.T) {
	h := &mobilePairingTestHost{fakeHost: newFakeHost(), t: t}
	h.desktop = false
	code, err := kongrpc.EncodePairingCode(kongproto.PairingBundle{
		Version: 2, HostID: "host-1", Label: "Mac",
		Card: &kongproto.NodeCard{HostID: "host-1", Label: "Mac", Channels: kongproto.NodeChannelManifest{
			P2P: kongproto.P2PChannelInfo{EndpointID: strings.Repeat("ab", 32)},
		}},
		Token: strings.Repeat("a", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	New(h).PairRemoteHostFromInput(code)
	if h.pendingOpenURL != code {
		t.Fatal("the phone must retain the invitation until its own gateway store is ready")
	}
}

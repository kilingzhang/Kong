//go:build !ios && !android

package kongd

import (
	"slices"
	"testing"

	"kong/internal/kongproto"
)

// A saved host is reached by its device key and, where it has one, its SSH
// endpoint; an iCloud record that holds only a card is reached by the key
// on that card.
func TestResolveHostCandidatesNamesDeviceThenSSH(t *testing.T) {
	stateDir := t.TempDir()
	key, ep := testKeyEndpoint("a1")
	card := kongproto.NodeCard{
		Version:  kongproto.NodeCardVersion,
		HostID:   "hostid:0123456789abcdef0123456789abcdef",
		Label:    "peer",
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: key}},
	}
	if _, err := PutHostRecordInStateDir(stateDir, kongproto.HostRecord{
		ID:        "host:peer",
		Label:     "peer",
		HostID:    card.HostID,
		Token:     "tok",
		Endpoints: []string{"ssh://dev@peer", ep},
		Card:      &card,
	}); err != nil {
		t.Fatal(err)
	}
	cands, err := ResolveHostCandidates(stateDir, "peer")
	if err != nil {
		t.Fatal(err)
	}
	var eps []string
	for _, c := range cands {
		eps = append(eps, c.Endpoint)
		if c.Token != "tok" || c.Card == nil || c.Card.DeviceKey() != key {
			t.Fatalf("candidate %q lost the token or card: %+v", c.Endpoint, c)
		}
	}
	if !slices.Equal(eps, []string{ep, "ssh://dev@peer"}) {
		t.Fatalf("candidates = %v, want the device endpoint then SSH", eps)
	}

	cloudKey, cloudEP := testKeyEndpoint("b2")
	cloudCard := kongproto.NodeCard{
		Version:  kongproto.NodeCardVersion,
		HostID:   "hostid:cloud",
		Label:    "cloud-peer",
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: cloudKey}},
	}
	if _, err := PutHostRecordInStateDir(stateDir, kongproto.HostRecord{
		ID:              "host:cloud",
		Label:           "cloud-peer",
		HostID:          cloudCard.HostID,
		RegistryManaged: true,
		Source:          "icloud",
		Card:            &cloudCard,
	}); err != nil {
		t.Fatal(err)
	}
	cands, err = ResolveHostCandidates(stateDir, "cloud-peer")
	if err != nil || len(cands) != 1 || cands[0].Endpoint != cloudEP {
		t.Fatalf("card-only candidates = %+v (%v), want %q", cands, err, cloudEP)
	}

	if _, err := PutHostRecordInStateDir(stateDir, kongproto.HostRecord{
		ID:                "host:apple",
		Label:             "apple-only",
		RemoteDesktopMode: kongproto.RemoteDesktopModeAppleShare,
		AppleShareAddr:    "10.0.0.42:5900",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveHostCandidates(stateDir, "apple-only"); err == nil {
		t.Fatal("a host with neither a device key nor SSH resolved to a candidate")
	}
}

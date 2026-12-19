package kongproto

import (
	"strings"
	"testing"
)

// Both devices derive the same number whichever key sorts first; changing
// any input changes it, so a device in the middle, which must pick its own
// nonce before it sees the other side's, gets one guess in a million.
func TestAskNumber(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	na, nb := strings.Repeat("1", 64), strings.Repeat("2", 64)
	n := AskNumber(a, b, na, nb)
	if len(n) != 6 || strings.Trim(n, "0123456789") != "" {
		t.Fatalf("AskNumber = %q, want 6 digits", n)
	}
	if AskNumber(strings.ToUpper(a), b, na, nb) != n {
		t.Fatal("the number depends on key case")
	}
	if AskNumber(b, a, na, nb) != n {
		t.Fatal("the number depends on which key is the asker's")
	}
	m := strings.Repeat("c", 64)
	for _, other := range []string{AskNumber(a, m, na, nb), AskNumber(a, b, nb, na), AskNumber(a, b, na, strings.Repeat("3", 64))} {
		if other == n {
			t.Fatal("a changed input kept the number")
		}
	}
}

func TestAskCommitAndFormat(t *testing.T) {
	nonce, err := NewAskNonce()
	if err != nil || !ValidAskNonce(nonce) {
		t.Fatalf("NewAskNonce = %q, %v", nonce, err)
	}
	if c := AskCommit(nonce); c == nonce || !ValidAskNonce(c) || c != AskCommit(nonce) {
		t.Fatalf("AskCommit = %q", c)
	}
	if FormatAskNumber("482913") != "482 913" || NormalizeAskNumber(" 482-913 ") != "482913" || NormalizeAskNumber("482 913") != "482913" {
		t.Fatal("number spacing")
	}
}

// A link carries only what joining needs, so its QR code stays easy to
// scan, and reads back to the same device.
func TestJoinLinkIsShortAndRoundTrips(t *testing.T) {
	key := strings.Repeat("d2", 32)
	card := NodeCard{Version: NodeCardVersion, HostID: "hostid:0123456789abcdef0123456789abcdef", Label: "Kevin's MacBook Pro", Platform: "macos",
		Capabilities: NodeCapabilities{OS: "darwin", Arch: "arm64", SupportsRemoteDesktop: true}}
	card.Channels.P2P = P2PChannelInfo{EndpointID: key, RelayURLs: []string{"https://usw1-1.relay.n0.iroh.link./"},
		DirectAddrs: []string{"203.0.113.104:65481", "192.168.32.28:65481", "[fd00:1234:5678:9abc:def0:1234:5678:9abc]:64467"}}
	secret := strings.Repeat("7c", 32)
	link, err := EncodeJoinLink(JoinLink{Card: &card, Secret: secret, Via: DeviceAddedSSH})
	if err != nil {
		t.Fatal(err)
	}
	if len(link) > 600 {
		t.Fatalf("link is %d characters: %s", len(link), link)
	}
	l, err := ParseJoinLink(link)
	if err != nil {
		t.Fatal(err)
	}
	if l.Card.DeviceKey() != key || l.Card.Label != card.Label || l.Card.Platform != "macos" || l.Secret != secret ||
		l.AddedVia() != DeviceAddedSSH || len(l.Card.Channels.P2P.DirectAddrs) != 3 || l.Card.HostID != card.HostID {
		t.Fatalf("read back %+v", l)
	}
	plain, _ := EncodeJoinLink(JoinLink{Card: &card, Secret: secret})
	if l, _ := ParseJoinLink(plain); l.AddedVia() != DeviceAddedLink {
		t.Fatalf("a plain link reads as %q", l.AddedVia())
	}
}

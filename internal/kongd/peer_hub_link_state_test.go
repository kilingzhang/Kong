package kongd

import (
	"errors"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

// stateLink is a link whose state the test sets.
type stateLink struct {
	meshconn.Link
	state meshconn.LinkState
}

func (l *stateLink) State() meshconn.LinkState { return l.state }

// A peer that went away keeps its session while its events stream is down.
// It shows as connecting only while its link is on its way back, never for
// as long as its link stays down (a computer asleep for hours, showed as
// connecting on every device).
func TestPeerWithDroppedStreamFollowsItsLink(t *testing.T) {
	h := &peerHub{}
	cli := &kongrpc.Client{}
	link := &stateLink{state: meshconn.LinkUp}
	p := &peerEntry{record: kongproto.HostRecord{ID: "peer-1"}, client: cli, link: link, online: true}

	h.setPeerStreamDown(p, cli, errors.New("events stream lost"))
	if p.online || !p.connecting {
		t.Fatalf("stream down on a live link: online=%v connecting=%v, want connecting", p.online, p.connecting)
	}

	for _, step := range []struct {
		state meshconn.LinkState
		want  bool
	}{
		{meshconn.LinkDown, false},
		{meshconn.LinkConnecting, true},
		{meshconn.LinkDown, false},
		{meshconn.LinkUpdateRequired, false},
		{meshconn.LinkRestarting, true},
		{meshconn.LinkUp, true},
	} {
		link.state = step.state
		h.followPeerLink(p, cli)
		if p.connecting != step.want || p.online {
			t.Fatalf("link %s: connecting=%v online=%v, want connecting=%v", step.state, p.connecting, p.online, step.want)
		}
	}

	// A stream that drops once the link is already down shows offline.
	link.state = meshconn.LinkDown
	p.online = true
	h.setPeerStreamDown(p, cli, errors.New("events stream lost"))
	if p.connecting {
		t.Fatal("stream down on a down link shows connecting, want offline")
	}

	// An online peer, or another session's link change, is left alone.
	p.online, p.connecting = true, false
	link.state = meshconn.LinkConnecting
	h.followPeerLink(p, cli)
	h.followPeerLink(p, &kongrpc.Client{})
	if !p.online || p.connecting {
		t.Fatalf("online peer changed: online=%v connecting=%v", p.online, p.connecting)
	}
}

// An SSH link opens on demand when the stream reopens, so its peer shows as
// connecting even while no SSH session is open.
func TestPeerOnSSHLinkWithDroppedStreamIsConnecting(t *testing.T) {
	h := &peerHub{}
	cli := &kongrpc.Client{}
	p := &peerEntry{client: cli, link: &stateLink{state: meshconn.LinkDown}, sshLink: true, online: true}
	h.setPeerStreamDown(p, cli, errors.New("events stream lost"))
	if !p.connecting {
		t.Fatal("SSH peer with a dropped stream is not connecting")
	}
}

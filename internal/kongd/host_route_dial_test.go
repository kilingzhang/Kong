//go:build !ios && !android

package kongd

import (
	"slices"
	"strings"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

func TestResolveHostCandidatesRespectsRoutePolicy(t *testing.T) {
	stateDir := t.TempDir()
	p2pID := strings.Repeat("a1", 32)
	hostID := "hostid:0123456789abcdef0123456789abcdef"
	lanEP := "https://192.168.1.50:8421"
	tsEP := "https://peer.tail123.ts.net:8421"
	p2pEP := kongproto.FormatIrohP2PEndpoint(p2pID)
	relayEP := kongproto.FormatRelayEndpoint(hostID)
	pinnedP2PRelay := "https://pinned-relay.example:7842"

	base := kongproto.HostRecord{
		ID:        "host:peer",
		HostID:    hostID,
		Label:     "peer",
		Token:     "tok",
		RelayURL:  "kong-relay://secret@relay.example:8443",
		Endpoints: []string{lanEP, tsEP, p2pEP, relayEP},
		P2PPolicy: kongproto.HostP2PPolicy{
			Mode:     kongproto.HostP2PRouteModeRelayOnly,
			RelayURL: pinnedP2PRelay,
		},
	}

	cases := []struct {
		channel string
		wantEP  string
	}{
		{channel: kongproto.HostRouteChannelLAN, wantEP: lanEP},
		{channel: kongproto.HostRouteChannelTailscale, wantEP: tsEP},
		{channel: kongproto.HostRouteChannelP2P, wantEP: p2pEP},
		{channel: kongproto.HostRouteChannelRelay, wantEP: relayEP},
	}
	for _, tc := range cases {
		rec := base
		rec.RoutePolicy = kongproto.HostRoutePolicy{
			Mode:    kongproto.HostRouteModeFixed,
			Channel: tc.channel,
		}
		if _, err := PutHostRecordInStateDir(stateDir, rec); err != nil {
			t.Fatalf("PutHostRecordInStateDir(%s): %v", tc.channel, err)
		}
		cands, err := ResolveHostCandidates(stateDir, "peer")
		if err != nil {
			t.Fatalf("ResolveHostCandidates(%s): %v", tc.channel, err)
		}
		if len(cands) != 1 || cands[0].Endpoint != tc.wantEP {
			t.Fatalf("channel %s candidates = %+v, want single %q", tc.channel, cands, tc.wantEP)
		}
		if !cands[0].P2PPolicy.RelayOnly() || cands[0].P2PPolicy.RelayURL != pinnedP2PRelay {
			t.Fatalf("channel %s lost P2PPolicy: %+v", tc.channel, cands[0].P2PPolicy)
		}
	}

	// Fixed SSH when no SSH endpoint exists must return an error without falling back.
	sshOnly := base
	sshOnly.RoutePolicy = kongproto.HostRoutePolicy{
		Mode:    kongproto.HostRouteModeFixed,
		Channel: kongproto.HostRouteChannelSSH,
	}
	if _, err := PutHostRecordInStateDir(stateDir, sshOnly); err != nil {
		t.Fatalf("PutHostRecordInStateDir(ssh): %v", err)
	}
	if cands, err := ResolveHostCandidates(stateDir, "peer"); err == nil {
		t.Fatalf("expected error for missing fixed SSH route, got candidates=%+v", cands)
	}
}

func TestPlanRemoteAgentHostEndpointsRespectsRoutePolicy(t *testing.T) {
	p2pID := strings.Repeat("b2", 32)
	hostID := "hostid:0123456789abcdef0123456789abcdef"
	lanEP := "https://192.168.1.50:8421"
	tsEP := "https://peer.tail123.ts.net:8421"
	p2pEP := kongproto.FormatIrohP2PEndpoint(p2pID)
	relayEP := kongproto.FormatRelayEndpoint(hostID)

	base := kongproto.HostRecord{
		ID:        "host:peer",
		HostID:    hostID,
		Label:     "peer",
		Token:     "tok",
		RelayURL:  "kong-relay://secret@relay.example:8443",
		Endpoints: []string{lanEP, tsEP, p2pEP, relayEP},
	}

	allReady := meshconn.LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, TailscaleReady: true}
	p2pFixed := base
	p2pFixed.RoutePolicy = kongproto.HostRoutePolicy{
		Mode:    kongproto.HostRouteModeFixed,
		Channel: kongproto.HostRouteChannelP2P,
	}
	planned, err := planRemoteAgentHostEndpoints(p2pFixed, allReady)
	if err != nil {
		t.Fatalf("planRemoteAgentHostEndpoints(fixed p2p): %v", err)
	}
	wantP2P := []plannedHostEndpoint{{channel: meshconn.ChannelP2P, endpoint: p2pEP}}
	if !slices.Equal(planned, wantP2P) {
		t.Fatalf("fixed p2p plan = %+v, want %+v", planned, wantP2P)
	}

	// Fixed LAN when HasLAN is false must fail rather than falling back to Tailscale/P2P/Relay.
	noLAN := meshconn.LocalNetSnapshot{HasAnyNetwork: true, HasLAN: false, TailscaleReady: true}
	lanFixed := base
	lanFixed.RoutePolicy = kongproto.HostRoutePolicy{
		Mode:    kongproto.HostRouteModeFixed,
		Channel: kongproto.HostRouteChannelLAN,
	}
	if got, err := planRemoteAgentHostEndpoints(lanFixed, noLAN); err == nil {
		t.Fatalf("expected fixed LAN unavailable error, got %+v", got)
	}

	// Auto mode filters out unavailable LAN and Tailscale and keeps P2P + Relay.
	cellular := meshconn.LocalNetSnapshot{HasAnyNetwork: true, HasLAN: false, TailscaleReady: false}
	plannedAuto, err := planRemoteAgentHostEndpoints(base, cellular)
	if err != nil {
		t.Fatalf("planRemoteAgentHostEndpoints(auto): %v", err)
	}
	wantAuto := []plannedHostEndpoint{
		{channel: meshconn.ChannelP2P, endpoint: p2pEP},
		{channel: meshconn.ChannelRelay, endpoint: relayEP},
	}
	if !slices.Equal(plannedAuto, wantAuto) {
		t.Fatalf("auto cellular plan = %+v, want %+v", plannedAuto, wantAuto)
	}
}

func TestBuildPeerTransportDialersHonorsP2PPolicy(t *testing.T) {
	p2pID := strings.Repeat("c3", 32)
	p2pEP := kongproto.FormatIrohP2PEndpoint(p2pID)
	peerRelay := "https://peer-relay.example:7842"
	pinnedRelay := "https://pinned-relay.example:7842"
	directAddr := "192.168.1.50:41641"

	recRelayOnly := kongproto.HostRecord{
		ID:              "host:peer",
		Label:           "peer",
		IrohRelayURL:    peerRelay,
		IrohDirectAddrs: []string{directAddr},
		P2PPolicy: kongproto.HostP2PPolicy{
			Mode:     kongproto.HostP2PRouteModeRelayOnly,
			RelayURL: pinnedRelay,
		},
	}
	_, p2pDial, gotRelay, gotDirect := buildPeerTransportDialers(nil, recRelayOnly, meshconn.ChannelP2P, p2pEP)
	if p2pDial == nil {
		t.Fatal("expected p2pDial installed for relay_only even when p2pListenerService is nil")
	}
	if gotRelay != pinnedRelay {
		t.Fatalf("irohRelayURL = %q, want %q", gotRelay, pinnedRelay)
	}
	if len(gotDirect) != 0 {
		t.Fatalf("expected directAddrs cleared in relay_only mode, got %v", gotDirect)
	}

	recAuto := recRelayOnly
	recAuto.P2PPolicy = kongproto.HostP2PPolicy{Mode: kongproto.HostP2PRouteModeAuto}
	_, p2pDialAuto, gotRelayAuto, gotDirectAuto := buildPeerTransportDialers(nil, recAuto, meshconn.ChannelP2P, p2pEP)
	if p2pDialAuto == nil {
		t.Fatal("expected p2pDial installed in auto mode")
	}
	if gotRelayAuto != peerRelay {
		t.Fatalf("auto irohRelayURL = %q, want %q", gotRelayAuto, peerRelay)
	}
	if !slices.Equal(gotDirectAuto, []string{directAddr}) {
		t.Fatalf("auto directAddrs = %v, want [%s]", gotDirectAuto, directAddr)
	}
}

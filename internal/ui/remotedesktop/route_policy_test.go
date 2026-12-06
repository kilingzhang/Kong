package remotedesktop

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

func dialTestClientAtWS(t *testing.T, addr string) *kongrpc.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:  "ws://" + addr,
		AutoStart: false,
		CustomDial: func(dCtx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(dCtx, "tcp", addr)
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })
	return cli
}

func dialTestClientAtP2P(t *testing.T, p2pEP, wsAddr string) *kongrpc.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:  p2pEP,
		AutoStart: false,
		P2PDial: func(_ context.Context) (meshconn.P2PDialResult, error) {
			return meshconn.P2PDialResult{
				PathKind: "direct",
				RawDial: func(dCtx context.Context) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(dCtx, "tcp", wsAddr)
				},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl(p2p): %v", err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })
	return cli
}

func TestNotifyHostRoutePolicyChangedSwitchesMismatchedSessionAndKeepsMatching(t *testing.T) {
	p2pID := strings.Repeat("c", 64)
	p2pEP := "p2p://" + p2pID
	mockAddr, _ := startMockControlWSServer(t)
	tsEP := "ws://" + mockAddr

	r, ah := newAsyncTestController(t)
	ah.desktop = true
	ah.p2pDialFor = func(_ kongproto.HostRecord, _ string) func(context.Context) (meshconn.P2PDialResult, error) {
		return func(ctx context.Context) (meshconn.P2PDialResult, error) {
			return meshconn.P2PDialResult{}, context.DeadlineExceeded
		}
	}
	defer ah.syncUI(t, func() { r.Close(false) })

	rec := kongproto.HostRecord{
		ID:        "host:dev-remote",
		HostID:    p2pID,
		Label:     "dev-remote",
		Endpoints: []string{tsEP, p2pEP},
		Card: &kongproto.NodeCard{
			Version: kongproto.NodeCardVersion,
			HostID:  p2pID,
			Channels: kongproto.NodeChannelManifest{
				Tailscale: kongproto.TailscaleChannelInfo{Enabled: true, Endpoints: []string{tsEP}},
				P2P:       kongproto.P2PChannelInfo{Enabled: true, EndpointID: p2pID},
			},
		},
	}
	ah.hosts = []kongproto.HostRecord{rec}

	cliTS := dialTestClientAtWS(t, mockAddr)
	var st *remoteDesktopState
	var gen1 uint64
	ah.syncUI(t, func() {
		var key string
		st, key, _ = r.activatePoolKey(rec)
		st.open = true
		st.gen = r.allocateGen()
		gen1 = st.gen
		st.connMeta.sessionKey = key
		st.recordID = rec.ID
		st.hostID = rec.HostID
		st.phase = remoteDesktopStreaming
		st.client = cliTS

		// Switching Auto -> Fixed Tailscale while already on Tailscale keeps the live session intact.
		tsFixed := kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeFixed, Channel: kongproto.HostRouteChannelTailscale}
		r.NotifyHostRoutePolicyChanged(rec.ID, rec.HostID, kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeAuto}, tsFixed, kongproto.HostP2PPolicy{}, kongproto.HostP2PPolicy{})
		if st.gen != gen1 || st.client != cliTS || st.phase != remoteDesktopStreaming {
			t.Fatalf("expected matching Tailscale session preserved: gen=%d/%d clientSame=%v phase=%v", st.gen, gen1, st.client == cliTS, st.phase)
		}

		// Switching Fixed Tailscale -> Fixed P2P while on Tailscale tears down and reconnects immediately.
		p2pFixed := kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeFixed, Channel: kongproto.HostRouteChannelP2P}
		r.NotifyHostRoutePolicyChanged(rec.ID, rec.HostID, tsFixed, p2pFixed, kongproto.HostP2PPolicy{}, kongproto.HostP2PPolicy{})
		if st.gen == gen1 || st.phase != remoteDesktopConnecting {
			t.Fatalf("expected mismatch switch to increment gen and enter connecting: gen=%d old=%d phase=%v", st.gen, gen1, st.phase)
		}
	})

	// Changing P2PPolicy while connected over P2P must also re-dial P2P.
	cliP2P := dialTestClientAtP2P(t, p2pEP, mockAddr)
	ah.syncUI(t, func() {
		st.phase = remoteDesktopStreaming
		st.client = cliP2P
		genBeforeP2P := st.gen
		p2pFixed := kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeFixed, Channel: kongproto.HostRouteChannelP2P}
		r.NotifyHostRoutePolicyChanged(
			rec.ID,
			rec.HostID,
			p2pFixed,
			p2pFixed,
			kongproto.HostP2PPolicy{Mode: kongproto.HostP2PRouteModeAuto},
			kongproto.HostP2PPolicy{Mode: kongproto.HostP2PRouteModeRelayOnly, RelayURL: "https://relay.example:7842"},
		)
		if st.gen == genBeforeP2P || st.phase != remoteDesktopConnecting {
			t.Fatalf("expected P2PPolicy change on P2P session to reconnect: gen=%d old=%d phase=%v", st.gen, genBeforeP2P, st.phase)
		}
	})
}

func TestNotifyHostActiveRouteChangedFollowsHostInAutoModeOnly(t *testing.T) {
	p2pID := strings.Repeat("d", 64)
	p2pEP := "p2p://" + p2pID
	mockAddr, _ := startMockControlWSServer(t)
	tsEP := "ws://" + mockAddr

	r, ah := newAsyncTestController(t)
	ah.desktop = true
	ah.p2pDialFor = func(_ kongproto.HostRecord, _ string) func(context.Context) (meshconn.P2PDialResult, error) {
		return func(_ context.Context) (meshconn.P2PDialResult, error) {
			return meshconn.P2PDialResult{}, context.DeadlineExceeded
		}
	}
	defer ah.syncUI(t, func() { r.Close(false) })

	recFixed := kongproto.HostRecord{
		ID:        "host:dev-remote",
		HostID:    p2pID,
		Label:     "dev-remote",
		Endpoints: []string{tsEP, p2pEP},
		RoutePolicy: kongproto.HostRoutePolicy{
			Mode:    kongproto.HostRouteModeFixed,
			Channel: kongproto.HostRouteChannelTailscale,
		},
		Card: &kongproto.NodeCard{
			Version: kongproto.NodeCardVersion,
			HostID:  p2pID,
			Channels: kongproto.NodeChannelManifest{
				Tailscale: kongproto.TailscaleChannelInfo{Enabled: true, Endpoints: []string{tsEP}},
				P2P:       kongproto.P2PChannelInfo{Enabled: true, EndpointID: p2pID},
			},
		},
	}

	cliFixed := dialTestClientAtWS(t, mockAddr)
	ah.hosts = []kongproto.HostRecord{recFixed}
	var st *remoteDesktopState
	var genFixed uint64
	ah.syncUI(t, func() {
		var key string
		st, key, _ = r.activatePoolKey(recFixed)
		st.open = true
		st.gen = r.allocateGen()
		genFixed = st.gen
		st.connMeta.sessionKey = key
		st.recordID = recFixed.ID
		st.hostID = recFixed.HostID
		st.phase = remoteDesktopStreaming
		st.client = cliFixed

		// Fixed policy ignores active route follow events.
		r.NotifyHostActiveRouteChanged(recFixed.ID, recFixed.HostID, kongproto.HostRouteChannelP2P, p2pEP)
		if st.gen != genFixed || st.client != cliFixed {
			t.Fatalf("fixed-policy session unexpectedly followed active route change: gen=%d/%d", st.gen, genFixed)
		}
	})

	// Switch record to Auto outside UI callback, then re-verify Auto mode follows host switch.
	recAuto := recFixed
	recAuto.RoutePolicy = kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeAuto}
	cliAuto := dialTestClientAtWS(t, mockAddr)
	ah.syncUI(t, func() {
		ah.hosts = []kongproto.HostRecord{recAuto}
		st.client = cliAuto
		st.phase = remoteDesktopStreaming
		genAuto := st.gen
		r.NotifyHostActiveRouteChanged(recAuto.ID, recAuto.HostID, kongproto.HostRouteChannelP2P, p2pEP)
		if st.gen == genAuto || st.phase != remoteDesktopConnecting {
			t.Fatalf("auto-policy session did not follow host switch to p2p: gen=%d/%d phase=%v", st.gen, genAuto, st.phase)
		}
	})
}

func TestStartRemoteDesktopAutoConnectSkipsAppleShareForPinnedP2P(t *testing.T) {
	r, ah := newAsyncTestController(t)
	ah.desktop = true
	ah.p2pDialFor = func(_ kongproto.HostRecord, _ string) func(context.Context) (meshconn.P2PDialResult, error) {
		return func(_ context.Context) (meshconn.P2PDialResult, error) {
			return meshconn.P2PDialResult{}, context.DeadlineExceeded
		}
	}
	defer ah.syncUI(t, func() { r.Close(false) })

	p2pID := strings.Repeat("e", 64)
	rec := kongproto.HostRecord{
		ID:                "host:mac",
		HostID:            p2pID,
		Label:             "Mac Studio",
		RemoteDesktopMode: kongproto.RemoteDesktopModeAuto,
		AppleShareAddr:    "192.168.1.20:5900",
		AppleShareUser:    "dev",
		Endpoints:         []string{"p2p://" + p2pID},
		RoutePolicy: kongproto.HostRoutePolicy{
			Mode:    kongproto.HostRouteModeFixed,
			Channel: kongproto.HostRouteChannelP2P,
		},
	}
	_ = ah.SaveAppleSharePassword(appleShareSecretKey(rec, "192.168.1.20:5900", "dev"), "secret")

	ah.syncUI(t, func() {
		st, key, _ := r.activatePoolKey(rec)
		st.open = true
		st.gen = r.allocateGen()
		st.connMeta.sessionKey = key
		st.recordID = rec.ID
		st.hostID = rec.HostID
		r.startRemoteDesktopAutoConnect(st, rec)
		if st.apple == nil || st.apple.mode != kongproto.RemoteDesktopModeKong {
			t.Fatalf("expected pinned P2P auto-connect to select Kong mode directly, got %+v", st.apple)
		}
		if st.apple.connecting {
			t.Fatal("expected Apple Share probe not to start under fixed P2P route policy")
		}
	})
}

func TestRunSessionReconnectWaitDropsNonCompliantExistingClient(t *testing.T) {
	p2pID := strings.Repeat("f", 64)
	mockAddr, methods := startMockControlWSServer(t)
	tsEP := "ws://" + mockAddr

	var statusCalled atomic.Bool
	go func() {
		for m := range methods {
			if m == "remotehost.status" {
				statusCalled.Store(true)
			}
		}
	}()

	r, ah := newAsyncTestController(t)
	ah.desktop = true
	defer ah.syncUI(t, func() { r.Close(false) })

	// Old record used Tailscale; updated record pins LAN (no LAN available, only Tailscale),
	// so existing Tailscale client fails policy compliance and must be dropped instead of fast-recovered.
	recOld := kongproto.HostRecord{
		ID:        "host:dev-remote",
		HostID:    p2pID,
		Label:     "dev-remote",
		Endpoints: []string{tsEP},
		Card: &kongproto.NodeCard{
			Version: kongproto.NodeCardVersion,
			HostID:  p2pID,
			Channels: kongproto.NodeChannelManifest{
				Tailscale: kongproto.TailscaleChannelInfo{Enabled: true, Endpoints: []string{tsEP}},
			},
		},
	}
	recUpdated := recOld
	recUpdated.RoutePolicy = kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeFixed, Channel: kongproto.HostRouteChannelLAN}
	ah.hosts = []kongproto.HostRecord{recUpdated}

	cliTS := dialTestClientAtWS(t, mockAddr)
	var gen uint64
	var key string
	var st *remoteDesktopState
	ah.syncUI(t, func() {
		st, key, _ = r.activatePoolKey(recOld)
		st.open = true
		gen = r.allocateGen()
		st.gen = gen
		st.connMeta.sessionKey = key
		st.recordID = recOld.ID
		st.hostID = recOld.HostID
		st.phase = remoteDesktopConnecting
		st.residency.reconnecting = true
		st.residency.reconnectSeq = 1
		st.client = cliTS
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		r.runSessionReconnectWait(rdReconnectWaitArgs{
			key:         key,
			gen:         gen,
			seq:         1,
			delay:       5 * time.Millisecond,
			wakeCh:      make(chan struct{}, 1),
			rec:         recOld,
			stateDir:    ah.StateDir(),
			clientLabel: ah.ClientLabelLookup(),
		})
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for runSessionReconnectWait")
	}

	ah.syncUI(t, func() {
		if st.client != nil {
			t.Fatal("expected non-compliant existing client to be cleared on reconnect")
		}
		if st.stream != nil {
			t.Fatal("expected stream not to fast-recover over disallowed Tailscale client")
		}
		if st.phase == remoteDesktopNeedsEncryption {
			t.Fatal("expected unavailable pinned route to stay recoverable rather than needs_encryption")
		}
	})
	if cliTS.Connected() {
		t.Fatal("expected non-compliant existing client to be closed")
	}
	if statusCalled.Load() {
		t.Fatal("tryFastStreamRecover must not call remotehost.status on a non-compliant client")
	}
}

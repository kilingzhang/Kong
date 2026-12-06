package meshconn

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/kongproto"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func sampleMultiChannelCard() kongproto.NodeCard {
	return kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  "hostid:studio-01",
		Label:   "Mac Studio",
		TLSFP:   "sha256:" + strings.Repeat("aa", 32),
		Channels: kongproto.NodeChannelManifest{
			LAN:       kongproto.LANChannelInfo{Enabled: true, Endpoints: []string{"https://192.168.1.50:8421"}},
			Tailscale: kongproto.TailscaleChannelInfo{Enabled: true, Endpoints: []string{"https://100.88.1.5:8421"}},
			P2P:       kongproto.P2PChannelInfo{Enabled: true, EndpointID: strings.Repeat("b", 64)},
			Relay:     kongproto.RelayChannelInfo{Enabled: true, Endpoint: "relay://hostid:studio-01"},
		},
	}
}

func TestBuildHostDialPlanSkipsDisabledUnavailableAndCooledDownChannels(t *testing.T) {
	card := sampleMultiChannelCard()
	card.Channels.Tailscale.Enabled = false // disabled on peer -> 0 dials

	// 1. Cellular network (HasAnyNetwork=true, HasLAN=false, TailscaleReady=false), missing relay secret:
	//    LAN skipped (no_local_lan), Tailscale skipped (disabled_on_peer), Relay skipped (missing_relay_secret),
	//    SSH skipped on mobile (client_unsupported), ONLY P2P is eligible!
	planCell := BuildHostDialPlan(HostDialInput{
		Card:        card,
		SSHEndpoint: "ssh://dev@10.0.0.2:22",
		AllowSSH:    false,
		RelaySecret: "",
	}, LocalNetSnapshot{
		HasAnyNetwork:  true,
		HasLAN:         false,
		TailscaleReady: false,
		PathSignature:  "sig:cellular",
	}, "")

	if len(planCell.Candidates) != 1 || planCell.Candidates[0].Channel != ChannelP2P {
		t.Fatalf("expected ONLY p2p candidate on cellular without relay secret, got %+v", planCell.Candidates)
	}
	reasons := map[string]string{}
	for _, st := range planCell.Statuses {
		reasons[st.Channel] = st.SkippedReason
	}
	if reasons[ChannelSSH] != SkipClientUnsupported ||
		reasons[ChannelLAN] != SkipNoLocalLAN ||
		reasons[ChannelTailscale] != SkipDisabledOnPeer ||
		reasons[ChannelRelay] != SkipMissingRelaySecret {
		t.Fatalf("unexpected skip reasons: %+v", reasons)
	}

	// 2. Foreign Wi-Fi with LAN path cooldown active -> LAN skipped with lan_path_cooldown!
	planCooled := BuildHostDialPlan(HostDialInput{
		Card:        sampleMultiChannelCard(),
		RelaySecret: "kong-relay://secret@relay.example:8443",
	}, LocalNetSnapshot{
		HasAnyNetwork:  true,
		HasLAN:         true,
		TailscaleReady: false,
		PathSignature:  "sig:cafe-wifi",
	}, "sig:cafe-wifi")

	for _, c := range planCooled.Candidates {
		if c.Channel == ChannelLAN || c.Channel == ChannelTailscale {
			t.Fatalf("expected LAN (cooled down) and Tailscale (local off) to be skipped, got %+v", planCooled.Candidates)
		}
	}

	// 3. Complete offline -> 0 candidates!
	planOffline := BuildHostDialPlan(HostDialInput{
		Card:        sampleMultiChannelCard(),
		RelaySecret: "kong-relay://secret@relay.example:8443",
	}, LocalNetSnapshot{
		HasAnyNetwork: false,
		PathSignature: "sig:offline",
	}, "")
	if len(planOffline.Candidates) != 0 {
		t.Fatalf("expected 0 candidates when completely offline, got %+v", planOffline.Candidates)
	}
}

func TestHostConnectorForeignLANCooldownAndPathSwitchReset(t *testing.T) {
	var mu sync.Mutex
	snap := LocalNetSnapshot{
		HasAnyNetwork: true,
		HasLAN:        true,
		PathSignature: "sig:foreign-wifi-1",
	}
	var lanDials, p2pDials atomic.Int32

	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{
			Card:        sampleMultiChannelCard(),
			RelaySecret: "kong-relay://secret@relay.example:8443",
		},
		StaggerDelay:   25 * time.Millisecond,
		DirectTimeout:  60 * time.Millisecond,
		OverlayTimeout: 200 * time.Millisecond,
		LocalNet: func(context.Context) LocalNetSnapshot {
			mu.Lock()
			defer mu.Unlock()
			return snap
		},
		DialEndpoint: func(ctx context.Context, channel, endpoint string) (string, error) {
			switch channel {
			case ChannelLAN:
				lanDials.Add(1)
				// Simulate foreign Wi-Fi blackhole timing out on private IP 192.168.1.50.
				<-ctx.Done()
				return "", ctx.Err()
			case ChannelP2P:
				p2pDials.Add(1)
				return "p2p-conn", nil
			default:
				return "", errors.New("unreachable")
			}
		},
	})

	// Pass 1 on foreign-wifi-1: LAN is tried once, times out/loses to P2P -> LAN cooled down for sig:foreign-wifi-1!
	out1, hard, err := hc.DialOnce(context.Background())
	if err != nil || hard || out1.Channel != ChannelP2P {
		t.Fatalf("DialOnce 1: out=%+v hard=%v err=%v", out1, hard, err)
	}
	if lanDials.Load() != 1 || p2pDials.Load() != 1 {
		t.Fatalf("expected 1 LAN dial and 1 P2P dial on first foreign Wi-Fi attempt, got lan=%d p2p=%d", lanDials.Load(), p2pDials.Load())
	}

	// Pass 2 on the SAME foreign-wifi-1: LAN must be skipped completely (0 new LAN dials)!
	out2, _, err := hc.DialOnce(context.Background())
	if err != nil || out2.Channel != ChannelP2P {
		t.Fatalf("DialOnce 2: out=%+v err=%v", out2, err)
	}
	if lanDials.Load() != 1 {
		t.Fatalf("expected 0 new LAN dials while on cooled-down sig:foreign-wifi-1, got total lan=%d", lanDials.Load())
	}

	// Pass 3 after switching Wi-Fi to sig:home-wifi: LAN cooldown resets automatically!
	mu.Lock()
	snap.PathSignature = "sig:home-wifi"
	mu.Unlock()
	_, _, _ = hc.DialOnce(context.Background())
	if lanDials.Load() != 2 {
		t.Fatalf("expected LAN cooldown to clear upon switching PathSignature, got total lan=%d", lanDials.Load())
	}
}

func TestHostConnectorHardAuthCircuitBreakerAndICloudSingleRefresh(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var dials atomic.Int32
	var refreshCalls atomic.Int32
	var authLatched atomic.Bool
	authErrCh := make(chan string, 1)

	card := kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  "hostid:mac-auth",
		Label:   "Mac Auth",
		TLSFP:   "sha256:" + strings.Repeat("cc", 32),
		Channels: kongproto.NodeChannelManifest{
			P2P: kongproto.P2PChannelInfo{Enabled: true, EndpointID: strings.Repeat("d", 64)},
		},
	}

	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: card},
		Source:       "icloud",
		Backoffs:     []time.Duration{20 * time.Millisecond},
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, PathSignature: "sig:net1"}
		},
		DialEndpoint: func(_ context.Context, _, _ string) (string, error) {
			dials.Add(1)
			return "", &testHandshakeErr{status: 401, body: "invalid bearer token"}
		},
		OnRefreshAuth: func(context.Context) (HostDialInput, bool) {
			refreshCalls.Add(1)
			// Simulate CloudKit returning a rotated credential once; second dial still 401s -> must latch AuthFailed!
			return HostDialInput{Card: card}, true
		},
		OnAuthFailed: func(errStr string) {
			authLatched.Store(true)
			select {
			case authErrCh <- errStr:
			default:
			}
		},
	})

	hc.Start(ctx)
	defer hc.Stop()

	select {
	case msg := <-authErrCh:
		if !strings.Contains(msg, "HTTP 401") {
			t.Fatalf("unexpected auth error: %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for AuthFailed circuit breaker")
	}

	// Wait 120ms (6x backoff) and verify ZERO blind retries happen after AuthFailed!
	countAtLatch := dials.Load()
	time.Sleep(120 * time.Millisecond)
	if got := dials.Load(); got != countAtLatch || got != 2 {
		t.Fatalf("expected exactly 2 dials (initial + 1 iCloud refresh) and 0 blind retries after 401, got %d", got)
	}
	if refreshCalls.Load() != 1 || !authLatched.Load() {
		t.Fatalf("expected exactly 1 iCloud auth refresh and latched AuthFailed, refresh=%d latched=%v", refreshCalls.Load(), authLatched.Load())
	}
}

func TestHostConnectorZeroPollingWhileConnectedWiFiUpgradeAndPause(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var mu sync.Mutex
	snap := LocalNetSnapshot{
		HasAnyNetwork: true,
		HasLAN:        false, // Start on cellular
		PathSignature: "sig:5g",
	}
	var p2pDials, lanDials atomic.Int32
	connectedCh := make(chan HostDialOutcome[string], 4)

	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: sampleMultiChannelCard()},
		Backoffs:     []time.Duration{30 * time.Millisecond},
		LocalNet: func(context.Context) LocalNetSnapshot {
			mu.Lock()
			defer mu.Unlock()
			return snap
		},
		DialEndpoint: func(_ context.Context, channel, _ string) (string, error) {
			switch channel {
			case ChannelP2P:
				p2pDials.Add(1)
				return "conn-p2p", nil
			case ChannelLAN:
				lanDials.Add(1)
				return "conn-lan", nil
			default:
				return "", errors.New("disabled")
			}
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			connectedCh <- out
		},
	})

	hc.Start(ctx)
	defer hc.Stop()

	// 1. Connects over P2P on cellular with 0 LAN dials.
	first := <-connectedCh
	if first.Channel != ChannelP2P || lanDials.Load() != 0 {
		t.Fatalf("expected initial cellular connection on p2p with 0 LAN dials, got chan=%s lanDials=%d", first.Channel, lanDials.Load())
	}

	// 2. While connected, 0 background probes occur.
	time.Sleep(100 * time.Millisecond)
	if p2pDials.Load() != 1 || lanDials.Load() != 0 {
		t.Fatalf("expected 0 background polling while connected, got p2p=%d lan=%d", p2pDials.Load(), lanDials.Load())
	}

	// 3. Joining Wi-Fi (HasLAN: false -> true) triggers a single background LAN upgrade!
	mu.Lock()
	snap = LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, PathSignature: "sig:office-wifi"}
	mu.Unlock()
	hc.NotifyNetworkChanged()

	upgraded := <-connectedCh
	if upgraded.Channel != ChannelLAN || lanDials.Load() != 1 {
		t.Fatalf("expected automatic 1-shot upgrade to LAN on Wi-Fi join, got chan=%s lanDials=%d", upgraded.Channel, lanDials.Load())
	}

	// 4. Pausing (mobile background) transitions to HostStatePaused with 0 reconnect dials.
	hc.SetPaused(true)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		st, _, _, _, _, _, _, _ := hc.Snapshot()
		if st == HostStatePaused {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	st, _, _, _, _, _, _, _ := hc.Snapshot()
	if st != HostStatePaused {
		t.Fatalf("expected HostStatePaused when backgrounded, got %s", st)
	}
}

func TestHostConnectorUpgradesToTailscaleWhenTailnetBecomesReady(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	snap := LocalNetSnapshot{HasAnyNetwork: true, HasLAN: false, TailscaleReady: false, PathSignature: "sig:boot"}

	var p2pDials, tsDials atomic.Int32
	connectedCh := make(chan HostDialOutcome[string], 4)

	card := sampleMultiChannelCard()
	card.Channels.LAN.Enabled = false
	card.Channels.LAN.Endpoints = nil

	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: card},
		LocalNet: func(context.Context) LocalNetSnapshot {
			mu.Lock()
			defer mu.Unlock()
			return snap
		},
		DialEndpoint: func(_ context.Context, channel, _ string) (string, error) {
			switch channel {
			case ChannelP2P:
				p2pDials.Add(1)
				return "conn-p2p", nil
			case ChannelTailscale:
				tsDials.Add(1)
				return "conn-ts", nil
			default:
				return "", errors.New("disabled")
			}
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			connectedCh <- out
		},
	})

	hc.Start(ctx)
	defer hc.Stop()

	// 1. Before tsnet finishes signing in: connects over P2P with Tailscale skipped as local_tailscale_off.
	first := <-connectedCh
	if first.Channel != ChannelP2P || tsDials.Load() != 0 {
		t.Fatalf("expected initial connection over p2p before tailnet ready, got chan=%s tsDials=%d", first.Channel, tsDials.Load())
	}
	foundSkipped := false
	for _, cs := range first.Statuses {
		if cs.Channel == ChannelTailscale && cs.SkippedReason == SkipLocalTailscaleOff {
			foundSkipped = true
		}
	}
	if !foundSkipped {
		t.Fatalf("expected Tailscale channel initially skipped as %q, got %+v", SkipLocalTailscaleOff, first.Statuses)
	}

	// 2. Embedded tsnet finishes connecting -> NotifyNetworkChanged triggers 1-shot Tailscale upgrade and clears SkipLocalTailscaleOff.
	mu.Lock()
	snap.TailscaleReady = true
	mu.Unlock()
	hc.NotifyNetworkChanged()

	upgraded := <-connectedCh
	if upgraded.Channel != ChannelTailscale || tsDials.Load() != 1 {
		t.Fatalf("expected automatic 1-shot upgrade to tailscale when tsnet becomes ready, got chan=%s tsDials=%d", upgraded.Channel, tsDials.Load())
	}
	for _, cs := range upgraded.Statuses {
		if cs.Channel == ChannelTailscale {
			if cs.SkippedReason != "" || !cs.Active || !cs.Eligible {
				t.Fatalf("expected Tailscale channel active & eligible after upgrade, got %+v", cs)
			}
		}
	}
}

func TestHostConnectorStale401DoesNotLatchAfterConcurrentUpdateInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var tokenMu sync.Mutex
	curToken := "stale-t1"
	firstDialStarted := make(chan struct{})
	releaseFirstDial := make(chan struct{})
	var authFailedCalls atomic.Int32
	connectedCh := make(chan HostDialOutcome[string], 2)

	card := kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  "hostid:mac-race",
		Label:   "Mac Race",
		TLSFP:   "sha256:" + strings.Repeat("dd", 32),
		Channels: kongproto.NodeChannelManifest{
			P2P: kongproto.P2PChannelInfo{Enabled: true, EndpointID: strings.Repeat("e", 64)},
		},
	}

	var dialCount atomic.Int32
	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: card},
		Source:       "icloud",
		Backoffs:     []time.Duration{20 * time.Millisecond},
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, PathSignature: "sig:net1"}
		},
		DialEndpoint: func(_ context.Context, _, _ string) (string, error) {
			n := dialCount.Add(1)
			tokenMu.Lock()
			tok := curToken
			tokenMu.Unlock()
			if n == 1 {
				close(firstDialStarted)
				<-releaseFirstDial
			}
			if tok != "fresh-t2" {
				return "", &testHandshakeErr{status: 401, body: "Pair this client before connecting."}
			}
			return "conn-t2", nil
		},
		OnRefreshAuth: func(context.Context) (HostDialInput, bool) {
			// Even if OnRefreshAuth sees no further change (because UpdateInput already delivered T2),
			// the stale 401 from T1 must NOT trip AuthFailed.
			return HostDialInput{}, false
		},
		OnAuthFailed: func(string) {
			authFailedCalls.Add(1)
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			connectedCh <- out
		},
	})

	hc.Start(ctx)
	defer hc.Stop()

	<-firstDialStarted
	tokenMu.Lock()
	curToken = "fresh-t2"
	tokenMu.Unlock()
	hc.UpdateInput(HostDialInput{Card: card}, true)
	close(releaseFirstDial)

	select {
	case out := <-connectedCh:
		if out.Conn != "conn-t2" {
			t.Fatalf("expected connection with fresh-t2, got %+v", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for connector to retry with fresh credentials after concurrent UpdateInput")
	}
	if authFailedCalls.Load() != 0 {
		t.Fatalf("expected 0 OnAuthFailed calls for stale 401, got %d", authFailedCalls.Load())
	}
}

func TestHostConnectorLastGoodEndpointPrioritizedOnReconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var dialed []string
	var dialMu sync.Mutex
	connectedCh := make(chan HostDialOutcome[string], 4)

	card := kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  "hostid:ep-order",
		Label:   "Endpoint Order",
		TLSFP:   "sha256:" + strings.Repeat("aa", 32),
		Channels: kongproto.NodeChannelManifest{
			Tailscale: kongproto.TailscaleChannelInfo{
				Enabled:   true,
				Endpoints: []string{"https://dead.ts.net", "https://100.64.0.9:8421"},
			},
		},
	}

	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: card},
		StaggerDelay: 10 * time.Millisecond,
		Backoffs:     []time.Duration{20 * time.Millisecond},
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, TailscaleReady: true, PathSignature: "sig:ts1"}
		},
		DialEndpoint: func(_ context.Context, ch, ep string) (string, error) {
			dialMu.Lock()
			dialed = append(dialed, ch+":"+ep)
			dialMu.Unlock()
			if ep == "https://dead.ts.net" {
				return "", errors.New("connection refused")
			}
			return ep, nil
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			connectedCh <- out
		},
	})

	hc.Start(ctx)
	defer hc.Stop()

	out1 := <-connectedCh
	if out1.Endpoint != "https://100.64.0.9:8421" {
		t.Fatalf("first connect endpoint = %q, want direct IP endpoint", out1.Endpoint)
	}

	dialMu.Lock()
	dialed = nil
	dialMu.Unlock()

	hc.NotifySessionLost(errors.New("drop"))
	out2 := <-connectedCh
	if out2.Endpoint != "https://100.64.0.9:8421" {
		t.Fatalf("reconnect endpoint = %q, want cached good endpoint", out2.Endpoint)
	}

	dialMu.Lock()
	defer dialMu.Unlock()
	if len(dialed) == 0 || dialed[0] != "tailscale:https://100.64.0.9:8421" {
		t.Fatalf("expected reconnect to try last good endpoint first without hitting dead CertDomain first, got %v", dialed)
	}
}

func TestHostConnectorKeepsFastP2POverSlowTailscaleUpgrade(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var tailscaleReady atomic.Bool
	var closed []string
	var closeMu sync.Mutex
	var switchedCount atomic.Int32
	connectedCh := make(chan HostDialOutcome[string], 4)

	card := kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  "hostid:p2p-vs-ts",
		Label:   "Fast P2P",
		TLSFP:   "sha256:" + strings.Repeat("bb", 32),
		Channels: kongproto.NodeChannelManifest{
			Tailscale: kongproto.TailscaleChannelInfo{Enabled: true, Endpoints: []string{"https://100.64.0.5:8421"}},
			P2P:       kongproto.P2PChannelInfo{Enabled: true, EndpointID: strings.Repeat("b", 64)},
		},
	}

	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: card},
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, TailscaleReady: tailscaleReady.Load(), PathSignature: "sig:net1"}
		},
		DialEndpoint: func(_ context.Context, ch, ep string) (string, error) {
			return ch, nil
		},
		MeasureRTT: func(conn string) (int, bool) {
			switch conn {
			case ChannelP2P:
				return 85, true
			case ChannelTailscale:
				return 3500, true
			default:
				return 0, false
			}
		},
		CloseConn: func(conn string) {
			closeMu.Lock()
			closed = append(closed, conn)
			closeMu.Unlock()
		},
		OnConnected: func(out HostDialOutcome[string], upgraded bool) {
			if upgraded {
				switchedCount.Add(1)
			}
			connectedCh <- out
		},
	})

	hc.Start(ctx)
	defer hc.Stop()

	first := <-connectedCh
	if first.Channel != ChannelP2P || first.RTTMs != 85 {
		t.Fatalf("expected P2P @ 85ms initial connect, got %+v", first)
	}

	tailscaleReady.Store(true)
	hc.NotifyNetworkChanged()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		closeMu.Lock()
		n := len(closed)
		closeMu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	closeMu.Lock()
	closedSnap := slices.Clone(closed)
	closeMu.Unlock()
	if !slices.Contains(closedSnap, ChannelTailscale) {
		t.Fatalf("expected slow Tailscale probe conn to be closed without switching, closed=%v", closedSnap)
	}
	if switchedCount.Load() != 0 {
		t.Fatalf("expected 0 upgrades away from fast P2P, got %d", switchedCount.Load())
	}
	_, activeCh, _, rtt, _, _, _, statuses := hc.Snapshot()
	if activeCh != ChannelP2P || rtt != 85 {
		t.Fatalf("expected active channel to remain P2P @ 85ms, got channel=%s rtt=%d", activeCh, rtt)
	}
	var tsRTT int
	for _, st := range statuses {
		if st.Channel == ChannelTailscale {
			tsRTT = st.RTTMs
		}
	}
	if tsRTT != 3500 {
		t.Fatalf("expected rejected Tailscale RTT to be recorded in statuses, got %d (%+v)", tsRTT, statuses)
	}
}

func TestHostConnectorOneShotP2PRescueOnHighRTTTailscale(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var p2pEnabled atomic.Bool
	var p2pDialCount atomic.Int32
	p2pDialedCh := make(chan struct{}, 8)
	connectedCh := make(chan HostDialOutcome[string], 4)

	card := kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  "hostid:ts-rescue",
		Label:   "TS Rescue",
		TLSFP:   "sha256:" + strings.Repeat("cc", 32),
		Channels: kongproto.NodeChannelManifest{
			Tailscale: kongproto.TailscaleChannelInfo{Enabled: true, Endpoints: []string{"https://100.64.0.8:8421"}},
			P2P:       kongproto.P2PChannelInfo{Enabled: true, EndpointID: strings.Repeat("c", 64)},
		},
	}

	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: card},
		StaggerDelay: 500 * time.Millisecond,
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, TailscaleReady: true, PathSignature: "sig:ts"}
		},
		DialEndpoint: func(_ context.Context, ch, _ string) (string, error) {
			if ch == ChannelP2P {
				p2pDialCount.Add(1)
				select {
				case p2pDialedCh <- struct{}{}:
				default:
				}
				if !p2pEnabled.Load() {
					return "", errors.New("p2p initially unavailable")
				}
			}
			return ch, nil
		},
		MeasureRTT: func(conn string) (int, bool) {
			if conn == ChannelTailscale {
				return 1200, true
			}
			if conn == ChannelP2P {
				return 90, true
			}
			return 0, false
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			connectedCh <- out
		},
	})

	hc.Start(ctx)
	defer hc.Stop()

	first := <-connectedCh
	if first.Channel != ChannelTailscale || first.RTTMs != 1200 {
		t.Fatalf("expected initial Tailscale connect @ 1200ms, got %+v", first)
	}

	// Wait for the one-shot rescue P2P attempt spawned by initial high-RTT Tailscale connect.
	select {
	case <-p2pDialedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial one-shot P2P rescue probe")
	}

	// Wait briefly until probe finishes cleanly, then confirm ReportLiveRTT does not re-probe P2P.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		hc.mu.Lock()
		running := hc.upgradeRunning
		hc.mu.Unlock()
		if !running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	p2pEnabled.Store(true)
	hc.ReportLiveRTT(ChannelTailscale, "https://100.64.0.8:8421", 1500)
	time.Sleep(30 * time.Millisecond)
	if dials := p2pDialCount.Load(); dials != 1 {
		t.Fatalf("expected exactly 1 one-shot P2P rescue probe without repeating, got %d", dials)
	}

	// Verify ReportLiveRTT crossing >=400ms on Tailscale triggers one-shot P2P rescue and upgrades.
	var hc2P2PDials atomic.Int32
	hc2 := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: card},
		StaggerDelay: 500 * time.Millisecond,
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, TailscaleReady: true, PathSignature: "sig:ts2"}
		},
		DialEndpoint: func(_ context.Context, ch, _ string) (string, error) {
			if ch == ChannelP2P {
				hc2P2PDials.Add(1)
			}
			return ch, nil
		},
		MeasureRTT: func(conn string) (int, bool) {
			if conn == ChannelTailscale {
				return 200, true // starts < 400ms threshold
			}
			return 60, true
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			connectedCh <- out
		},
	})
	hc2.Start(ctx)
	defer hc2.Stop()
	initial2 := <-connectedCh
	if initial2.Channel != ChannelTailscale {
		t.Fatalf("expected hc2 initial Tailscale connect, got %+v", initial2)
	}
	if hc2P2PDials.Load() != 0 {
		t.Fatalf("expected 0 P2P probes on low-RTT Tailscale, got %d", hc2P2PDials.Load())
	}
	// Live PingPong RTT crosses 400ms threshold -> fires one-shot P2P rescue and upgrades to P2P.
	hc2.ReportLiveRTT(ChannelTailscale, "https://100.64.0.8:8421", 850)
	select {
	case upgraded := <-connectedCh:
		if upgraded.Channel != ChannelP2P || upgraded.RTTMs != 60 {
			t.Fatalf("expected high-RTT live PingPong report to trigger one-shot P2P rescue @ 60ms, got %+v", upgraded)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for high-RTT live PingPong P2P rescue upgrade")
	}
	if hc2P2PDials.Load() != 1 {
		t.Fatalf("expected exactly 1 P2P rescue dial on hc2, got %d", hc2P2PDials.Load())
	}
}

func TestClassifyLocalNetAddrCGNATAndVirtualBridgeMatrix(t *testing.T) {
	cases := []struct {
		iface   string
		ip      string
		wantTS  bool
		wantLAN bool
	}{
		{iface: "pdp_ip0", ip: "100.64.0.1", wantTS: false, wantLAN: false},
		{iface: "en0", ip: "100.64.0.1", wantTS: false, wantLAN: false},
		{iface: "utun3", ip: "100.64.0.1", wantTS: true, wantLAN: false},
		{iface: "tailscale0", ip: "100.100.1.2", wantTS: true, wantLAN: false},
		{iface: "bridge100", ip: "192.168.64.1", wantTS: false, wantLAN: false},
		{iface: "en0", ip: "192.168.64.5", wantTS: false, wantLAN: false},
		{iface: "en0", ip: "192.168.1.10", wantTS: false, wantLAN: true},
	}
	for _, tc := range cases {
		gotTS, gotLAN := classifyLocalNetAddr(tc.iface, net.ParseIP(tc.ip))
		if gotTS != tc.wantTS || gotLAN != tc.wantLAN {
			t.Errorf("classifyLocalNetAddr(%q, %s) = (%t, %t), want (%t, %t)", tc.iface, tc.ip, gotTS, gotLAN, tc.wantTS, tc.wantLAN)
		}
	}
}

func TestProbeChannelUpgradeStaggeredRaceClosesLosingConn(t *testing.T) {
	var mu sync.Mutex
	closed := make(map[string]int)
	var ep1Done atomic.Bool

	hc := NewHostConnector(HostConnectorConfig[string]{
		StaggerDelay: 20 * time.Millisecond,
		DialEndpoint: func(ctx context.Context, _ string, ep string) (string, error) {
			if ep == "ep1" {
				// Return ep1 slightly after ep2 wins (without checking ctx) to verify CloseConn runs.
				time.Sleep(45 * time.Millisecond)
				ep1Done.Store(true)
				return "ep1-conn", nil
			}
			return "ep2-conn", nil
		},
		CloseConn: func(conn string) {
			mu.Lock()
			closed[conn]++
			mu.Unlock()
		},
	})
	hc.mu.Lock()
	hc.state = HostStateConnected
	hc.activeChannel = ChannelRelay
	hc.rttMs = 300
	hc.statuses = []ChannelStatus{{Channel: ChannelLAN}}
	hc.mu.Unlock()

	switched, anyOK := hc.probeChannelUpgrade(ChannelLAN, []string{"ep1", "ep2"}, time.Second, LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true}, true, true)
	if !switched || !anyOK {
		t.Fatalf("expected upgrade race to switch via ep2, got switched=%t anyOK=%t", switched, anyOK)
	}
	hc.mu.Lock()
	winEP := hc.activeEndpoint
	hc.mu.Unlock()
	if winEP != "ep2" {
		t.Fatalf("activeEndpoint = %q, want ep2", winEP)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := closed["ep1-conn"]
		mu.Unlock()
		if ep1Done.Load() && n == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	t.Fatalf("expected losing ep1-conn to be closed once, got %+v", closed)
}

func TestHostConnectorFiniteBackoffEntersDormantOfflineWithZeroDials(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var dials atomic.Int32
	offlineCh := make(chan struct{}, 2)

	card := sampleMultiChannelCard()
	card.Channels.LAN.Enabled = false
	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: card},
		Backoffs:     []time.Duration{15 * time.Millisecond, 20 * time.Millisecond},
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, PathSignature: "sig:net1"}
		},
		DialEndpoint: func(_ context.Context, _, _ string) (string, error) {
			dials.Add(1)
			return "", errors.New("dial refused")
		},
		OnStateChanged: func(state HostState, _ []ChannelStatus, _ string) {
			if state == HostStateOffline {
				select {
				case offlineCh <- struct{}{}:
				default:
				}
			}
		},
	})

	hc.Start(ctx)
	defer hc.Stop()

	select {
	case <-offlineCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for finite backoff exhaustion -> HostStateOffline")
	}

	dialsAtPark := dials.Load()
	if dialsAtPark != 3 {
		t.Fatalf("expected initial + 2 backoff attempts = 3 dials before parking, got %d", dialsAtPark)
	}
	st, _, _, _, _, _, _, _ := hc.Snapshot()
	pState, pReason, _, dormant := hc.PresenceSnapshot()
	if st != HostStateOffline || !dormant || pState != kongproto.NodePresenceOffline || pReason != "timeout" {
		t.Fatalf("unexpected dormant snapshot: state=%s pState=%s reason=%q dormant=%v", st, pState, pReason, dormant)
	}

	// Wait 5x max backoff and verify ZERO background dials occur once dormant!
	time.Sleep(120 * time.Millisecond)
	if got := dials.Load(); got != dialsAtPark {
		t.Fatalf("expected 0 dials after parking in HostStateOffline, got %d -> %d", dialsAtPark, got)
	}
}

func TestHostConnectorColdStartDormantAndStaleHeartbeatZeroDials(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	now := time.Unix(1_700_000_000, 0)
	for _, tc := range []struct {
		name  string
		pres  kongproto.NodePresence
		updMs int64
		want  kongproto.NodePresenceState
	}{
		{
			name:  "explicit_stopped",
			pres:  kongproto.NodePresence{State: kongproto.NodePresenceStopped, StateChangedMs: now.UnixMilli()},
			updMs: now.UnixMilli(),
			want:  kongproto.NodePresenceStopped,
		},
		{
			name:  "explicit_sleeping",
			pres:  kongproto.NodePresence{State: kongproto.NodePresenceSleeping, StateChangedMs: now.UnixMilli()},
			updMs: now.UnixMilli(),
			want:  kongproto.NodePresenceSleeping,
		},
		{
			name:  "stale_online_heartbeat",
			pres:  kongproto.NodePresence{State: kongproto.NodePresenceOnline, HeartbeatAtMs: now.Add(-20 * time.Minute).UnixMilli()},
			updMs: now.Add(-20 * time.Minute).UnixMilli(),
			want:  kongproto.NodePresenceOffline,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			card := sampleMultiChannelCard()
			card.Presence = tc.pres
			card.UpdatedAtMs = tc.updMs
			var dials atomic.Int32
			var offlineEmits atomic.Int32
			offlineCh := make(chan struct{}, 2)
			hc := NewHostConnector(HostConnectorConfig[string]{
				InitialInput: HostDialInput{Card: card},
				Now:          func() time.Time { return now },
				LocalNet: func(context.Context) LocalNetSnapshot {
					return LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, PathSignature: "sig:net1"}
				},
				DialEndpoint: func(_ context.Context, _, _ string) (string, error) {
					dials.Add(1)
					return "conn", nil
				},
				OnStateChanged: func(st HostState, _ []ChannelStatus, _ string) {
					if st == HostStateOffline {
						offlineEmits.Add(1)
						select {
						case offlineCh <- struct{}{}:
						default:
						}
					}
				},
			})
			hc.Start(ctx)
			defer hc.Stop()
			select {
			case <-offlineCh:
			case <-time.After(time.Second):
				t.Fatalf("expected OnStateChanged(HostStateOffline) on dormant cold start for %s", tc.name)
			}
			time.Sleep(80 * time.Millisecond)
			if got := dials.Load(); got != 0 {
				t.Fatalf("expected 0 dials on cold start for %s, got %d", tc.name, got)
			}
			if emits := offlineEmits.Load(); emits != 1 {
				t.Fatalf("expected OnStateChanged(HostStateOffline) once on cold start for %s, got %d", tc.name, emits)
			}
			st, _, _, _, _, _, _, _ := hc.Snapshot()
			pState, _, _, dormant := hc.PresenceSnapshot()
			if st != HostStateOffline || !dormant || pState != tc.want {
				t.Fatalf("unexpected state for %s: st=%s pState=%s dormant=%v", tc.name, st, pState, dormant)
			}
		})
	}
}

func TestHostConnectorNotifyRemotePresenceStopSleepAndRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var dials atomic.Int32
	var allowDial atomic.Bool
	allowDial.Store(true)
	connectedCh := make(chan HostDialOutcome[string], 4)
	offlineCh := make(chan HostState, 4)

	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: sampleMultiChannelCard()},
		Backoffs:     []time.Duration{25 * time.Millisecond, 25 * time.Millisecond},
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, PathSignature: "sig:net1"}
		},
		DialEndpoint: func(_ context.Context, ch, _ string) (string, error) {
			dials.Add(1)
			if !allowDial.Load() {
				return "", errors.New("still restarting")
			}
			return ch, nil
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			connectedCh <- out
		},
		OnStateChanged: func(state HostState, _ []ChannelStatus, _ string) {
			if state == HostStateOffline {
				select {
				case offlineCh <- state:
				default:
				}
			}
		},
	})
	hc.Start(ctx)
	defer hc.Stop()

	<-connectedCh
	dialsBeforeStop := dials.Load()

	// 1. Explicit stop parks immediately with ZERO reconnect dials.
	hc.NotifyRemotePresence(kongproto.NodePresenceStopped, kongproto.StopReasonStopping, "ep-1", time.Now().UnixMilli())
	hc.NotifySessionLost(errors.New("eof"))
	select {
	case <-offlineCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for HostStateOffline on NotifyRemotePresence(stopped)")
	}
	time.Sleep(80 * time.Millisecond)
	if got := dials.Load(); got != dialsBeforeStop {
		t.Fatalf("expected 0 reconnect dials after explicit stop, got %d -> %d", dialsBeforeStop, got)
	}

	// 2. Wake on online signal, then test sleeping -> immediate park without waiting for lostCh.
	hc.WakeFromPeerSignal("ep-2")
	<-connectedCh
	dialsBeforeSleep := dials.Load()
	hc.NotifyRemotePresence(kongproto.NodePresenceSleeping, "sleep", "ep-2", time.Now().UnixMilli())
	select {
	case <-offlineCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for HostStateOffline on NotifyRemotePresence(sleeping)")
	}
	time.Sleep(80 * time.Millisecond)
	if got := dials.Load(); got != dialsBeforeSleep {
		t.Fatalf("expected 0 reconnect dials after sleep, got %d -> %d", dialsBeforeSleep, got)
	}

	// 3. Restarting triggers finite retries and succeeds when server comes back!
	hc.WakeFromPeerSignal("ep-2")
	<-connectedCh
	allowDial.Store(false)
	hc.NotifyRemotePresence(kongproto.NodePresenceRestarting, kongproto.StopReasonRestarting, "ep-2", time.Now().UnixMilli())
	hc.NotifySessionLost(errors.New("restarting"))
	time.Sleep(35 * time.Millisecond)
	allowDial.Store(true)
	select {
	case <-connectedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected restarting peer to reconnect during finite retry window")
	}
}

func TestHostConnectorUpdateInputWakesOnCloudOnlineOrNewEpochOnly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var dials atomic.Int32
	var allowDial atomic.Bool
	connectedCh := make(chan HostDialOutcome[string], 2)
	offlineCh := make(chan struct{}, 4)

	t0 := time.Unix(1_700_000_000, 0)
	curNow := t0
	var nowMu sync.Mutex
	nowFn := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curNow
	}

	card := sampleMultiChannelCard()
	card.Presence = kongproto.NodePresence{
		State:         kongproto.NodePresenceOnline,
		Epoch:         "epoch-1",
		HeartbeatAtMs: t0.Add(-1 * time.Minute).UnixMilli(),
	}
	card.UpdatedAtMs = card.Presence.HeartbeatAtMs

	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: card},
		Source:       "icloud",
		Now:          nowFn,
		Backoffs:     []time.Duration{15 * time.Millisecond},
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, PathSignature: "sig:net1"}
		},
		DialEndpoint: func(_ context.Context, ch, _ string) (string, error) {
			dials.Add(1)
			if !allowDial.Load() {
				return "", errors.New("unreachable")
			}
			return ch, nil
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			connectedCh <- out
		},
		OnStateChanged: func(state HostState, _ []ChannelStatus, _ string) {
			if state == HostStateOffline {
				select {
				case offlineCh <- struct{}{}:
				default:
				}
			}
		},
	})
	hc.Start(ctx)
	defer hc.Stop()

	<-offlineCh
	dialsAtPark := dials.Load()

	// Re-delivering the exact same online card (older heartbeat than timeout) must NOT wake a dormant connector!
	hc.UpdateInput(HostDialInput{Card: card}, true)
	time.Sleep(60 * time.Millisecond)
	if got := dials.Load(); got != dialsAtPark {
		t.Fatalf("expected stale online card UpdateInput NOT to wake dormant connector (%d -> %d)", dialsAtPark, got)
	}

	// Advancing to a new boot Epoch DOES wake the dormant connector immediately.
	allowDial.Store(true)
	nowMu.Lock()
	curNow = t0.Add(2 * time.Minute)
	nowMu.Unlock()
	freshCard := card
	freshCard.Presence.Epoch = "epoch-2"
	freshCard.Presence.HeartbeatAtMs = curNow.UnixMilli()
	freshCard.UpdatedAtMs = curNow.UnixMilli()
	hc.UpdateInput(HostDialInput{Card: freshCard}, true)
	select {
	case <-connectedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected new Epoch UpdateInput to wake dormant connector")
	}
}

func TestHostConnectorNotifyNetworkChangedSkipsStoppedSleepingAndProbesUncertainOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Stopped iCloud peer must ignore NotifyNetworkChanged completely (0 dials).
	stoppedCard := sampleMultiChannelCard()
	stoppedCard.Presence = kongproto.NodePresence{State: kongproto.NodePresenceStopped, StateChangedMs: time.Now().UnixMilli()}
	var stoppedDials atomic.Int32
	hcStopped := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: stoppedCard},
		Source:       "icloud",
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, PathSignature: "sig:wifi-2"}
		},
		DialEndpoint: func(_ context.Context, _, _ string) (string, error) {
			stoppedDials.Add(1)
			return "", errors.New("unreachable")
		},
	})
	hcStopped.Start(ctx)
	defer hcStopped.Stop()
	hcStopped.NotifyNetworkChanged()
	time.Sleep(60 * time.Millisecond)
	if got := stoppedDials.Load(); got != 0 {
		t.Fatalf("expected stopped host to stay silent on NotifyNetworkChanged, got %d dials", got)
	}

	// 2. Uncertain offline peer that went offline due to missing local network gets ONE single-shot probe when network returns.
	var mu sync.Mutex
	snap := LocalNetSnapshot{HasAnyNetwork: false, PathSignature: "sig:offline"}
	var uncertainDials atomic.Int32
	pausedCh := make(chan struct{}, 2)
	offlineCh := make(chan struct{}, 4)

	hcUncertain := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: sampleMultiChannelCard()},
		Source:       "paired",
		Backoffs:     []time.Duration{15 * time.Millisecond},
		LocalNet: func(context.Context) LocalNetSnapshot {
			mu.Lock()
			defer mu.Unlock()
			return snap
		},
		DialEndpoint: func(_ context.Context, _, _ string) (string, error) {
			uncertainDials.Add(1)
			return "", errors.New("still down")
		},
		OnStateChanged: func(state HostState, _ []ChannelStatus, _ string) {
			if state == HostStatePaused {
				select {
				case pausedCh <- struct{}{}:
				default:
				}
			}
			if state == HostStateOffline {
				select {
				case offlineCh <- struct{}{}:
				default:
				}
			}
		},
	})
	hcUncertain.Start(ctx)
	defer hcUncertain.Stop()
	<-pausedCh

	// Bring network online -> fails finite retries -> parks in HostStateOffline.
	mu.Lock()
	snap = LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, PathSignature: "sig:wifi-1"}
	mu.Unlock()
	hcUncertain.NotifyNetworkChanged()
	<-offlineCh
	beforeProbe := uncertainDials.Load()

	// ProbeOnceIfOffline runs exactly ONE dial and returns to HostStateOffline without backoff retries.
	hcUncertain.ProbeOnceIfOffline()
	<-offlineCh
	time.Sleep(60 * time.Millisecond)
	if got := uncertainDials.Load(); got != beforeProbe+1 {
		t.Fatalf("expected ProbeOnceIfOffline to run exactly 1 dial (%d -> %d), got %d", beforeProbe, beforeProbe+1, got)
	}
}

type testHandshakeErr struct {
	status int
	body   string
}

func (e *testHandshakeErr) Error() string {
	return fmt.Sprintf("websocket handshake HTTP %d: %s", e.status, e.body)
}
func (e *testHandshakeErr) HTTPStatus() int { return e.status }

func TestHostConnectorRelayedP2PRescuesToTailscale(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Part A: Initial relayed P2P at 320ms (>= 200ms threshold) triggers one-shot
	// Tailscale rescue probe (90ms) and upgrades immediately.
	card := kongproto.NodeCard{
		HostID: "relayed-p2p-host",
		Label:  "Relayed P2P Host",
		TLSFP:  "sha256:" + strings.Repeat("dd", 32),
		Channels: kongproto.NodeChannelManifest{
			P2P:       kongproto.P2PChannelInfo{Enabled: true, EndpointID: strings.Repeat("d", 64)},
			Tailscale: kongproto.TailscaleChannelInfo{Enabled: true, Endpoints: []string{"https://100.64.0.9:8421"}},
		},
	}

	var tsDials atomic.Int32
	connectedCh := make(chan HostDialOutcome[string], 4)
	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: card},
		StaggerDelay: 500 * time.Millisecond,
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, TailscaleReady: true, PathSignature: "sig:ts-rescue"}
		},
		DialEndpoint: func(_ context.Context, ch, _ string) (string, error) {
			if ch == ChannelTailscale {
				if tsDials.Add(1) == 1 {
					// Fail initial cold Tailscale dial so P2P connects first, then succeed on rescue.
					return "", errors.New("initial cold ts dial failed")
				}
				return ChannelTailscale, nil
			}
			return ChannelP2P, nil
		},
		IsRelayedConn: func(conn string) bool {
			return conn == ChannelP2P
		},
		MeasureRTT: func(conn string) (int, bool) {
			if conn == ChannelP2P {
				return 320, true
			}
			if conn == ChannelTailscale {
				return 90, true
			}
			return 0, false
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			connectedCh <- out
		},
	})
	hc.Start(ctx)
	defer hc.Stop()

	first := <-connectedCh
	if first.Channel != ChannelP2P || first.RTTMs != 320 {
		t.Fatalf("expected initial relayed P2P connect @ 320ms, got %+v", first)
	}
	select {
	case upgraded := <-connectedCh:
		if upgraded.Channel != ChannelTailscale || upgraded.RTTMs != 90 {
			t.Fatalf("expected relayed P2P rescue upgrade to Tailscale @ 90ms, got %+v", upgraded)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for relayed P2P -> Tailscale rescue upgrade")
	}

	// Part B: Direct (non-relayed) P2P at 250ms (< 400ms threshold) does NOT probe Tailscale;
	// crossing to relayed via ReportLivePathRelayed + ReportLiveRTT fires one-shot rescue.
	var hc2TSDials atomic.Int32
	connected2 := make(chan HostDialOutcome[string], 4)
	hc2 := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: card},
		StaggerDelay: 500 * time.Millisecond,
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, TailscaleReady: true, PathSignature: "sig:ts-rescue2"}
		},
		DialEndpoint: func(_ context.Context, ch, _ string) (string, error) {
			if ch == ChannelTailscale {
				if hc2TSDials.Add(1) == 1 {
					return "", errors.New("initial ts cold dial timeout")
				}
				return ChannelTailscale, nil
			}
			return ChannelP2P, nil
		},
		IsRelayedConn: func(string) bool { return false },
		MeasureRTT: func(conn string) (int, bool) {
			if conn == ChannelP2P {
				return 250, true
			}
			return 85, true
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			connected2 <- out
		},
	})
	hc2.Start(ctx)
	defer hc2.Stop()

	init2 := <-connected2
	if init2.Channel != ChannelP2P {
		t.Fatalf("expected hc2 initial P2P connect, got %+v", init2)
	}
	time.Sleep(40 * time.Millisecond)
	if dials := hc2TSDials.Load(); dials != 1 {
		t.Fatalf("expected no Tailscale rescue probe for direct P2P @ 250ms, got tsDials=%d", dials)
	}

	// Report live relayed path + 250ms RTT -> triggers one-shot Tailscale rescue and upgrades.
	hc2.ReportLivePathRelayed(ChannelP2P, "", true)
	hc2.ReportLiveRTT(ChannelP2P, "", 250)
	select {
	case up2 := <-connected2:
		if up2.Channel != ChannelTailscale || up2.RTTMs != 85 {
			t.Fatalf("expected live relayed P2P -> Tailscale upgrade @ 85ms, got %+v", up2)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ReportLivePathRelayed Tailscale rescue upgrade")
	}

	// Part C: One-shot Tailscale rescue does not repeat on subsequent ReportLiveRTT updates
	// when Tailscale rescue returns slower RTT (or fails).
	var hc3TSDials atomic.Int32
	connected3 := make(chan HostDialOutcome[string], 4)
	hc3 := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: card},
		StaggerDelay: 500 * time.Millisecond,
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, TailscaleReady: true, PathSignature: "sig:ts-rescue3"}
		},
		DialEndpoint: func(_ context.Context, ch, _ string) (string, error) {
			if ch == ChannelTailscale {
				if hc3TSDials.Add(1) == 1 {
					return "", errors.New("initial ts dial failed")
				}
				return ChannelTailscale, nil
			}
			return ChannelP2P, nil
		},
		IsRelayedConn: func(conn string) bool { return conn == ChannelP2P },
		MeasureRTT: func(conn string) (int, bool) {
			if conn == ChannelP2P {
				return 300, true
			}
			return 450, true // Tailscale is slower -> keep active P2P
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			connected3 <- out
		},
	})
	hc3.Start(ctx)
	defer hc3.Stop()
	if init3 := <-connected3; init3.Channel != ChannelP2P {
		t.Fatalf("expected hc3 initial P2P, got %+v", init3)
	}
	deadline3 := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline3) && hc3TSDials.Load() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	deadline3 = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline3) {
		hc3.mu.Lock()
		running := hc3.upgradeRunning
		hc3.mu.Unlock()
		if !running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	hc3.ReportLiveRTT(ChannelP2P, "", 350)
	time.Sleep(40 * time.Millisecond)
	if dials := hc3TSDials.Load(); dials != 2 {
		t.Fatalf("expected exactly 2 TS dials total (initial + one-shot rescue), got %d", dials)
	}
}

func TestUpdateInputTriggersImmediateLANUpgradeWhenTailscaleConnected(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	initialCard := kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  "hostid:magic-b",
		Channels: kongproto.NodeChannelManifest{
			Tailscale: kongproto.TailscaleChannelInfo{
				Enabled:   true,
				Endpoints: []string{"https://magic-b.ts.example.net"},
			},
		},
	}

	connected := make(chan HostDialOutcome[string], 4)
	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{Card: initialCard},
		LocalNet: func(context.Context) LocalNetSnapshot {
			return LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, TailscaleReady: true, PathSignature: "sig:lan1"}
		},
		DialEndpoint: func(_ context.Context, ch, ep string) (string, error) {
			return ch + "@" + ep, nil
		},
		MeasureRTT: func(conn string) (int, bool) {
			if strings.HasPrefix(conn, ChannelLAN+"@") {
				return 1, true
			}
			return 2, true
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			connected <- out
		},
	})
	hc.Start(ctx)
	defer hc.Stop()

	first := <-connected
	if first.Channel != ChannelTailscale {
		t.Fatalf("expected initial connection via tailscale, got %+v", first)
	}

	// Simulate mesh.tailscale.bootstrap upgrading the NodeCard to include LAN endpoints.
	upgradedCard := initialCard
	upgradedCard.Channels.LAN = kongproto.LANChannelInfo{
		Enabled:   true,
		Endpoints: []string{"https://192.168.199.169:8421"},
	}
	hc.UpdateInput(HostDialInput{Card: upgradedCard}, false)

	second := <-connected
	if second.Channel != ChannelLAN || second.Endpoint != "https://192.168.199.169:8421" {
		t.Fatalf("expected immediate upgrade to LAN channel after UpdateInput, got %+v", second)
	}
}

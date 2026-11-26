package kongd

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func sampleMultiChannelCard() NodeCard {
	return NodeCard{
		Version: NodeCardVersion,
		HostID:  "hostid:studio-01",
		Label:   "Mac Studio",
		TLSFP:   "sha256:" + strings.Repeat("aa", 32),
		Channels: NodeChannelManifest{
			LAN:       LANChannelInfo{Enabled: true, Endpoints: []string{"https://192.168.1.50:8421"}},
			Tailscale: TailscaleChannelInfo{Enabled: true, Endpoints: []string{"https://100.88.1.5:8421"}},
			P2P:       P2PChannelInfo{Enabled: true, EndpointID: strings.Repeat("b", 64)},
			Relay:     RelayChannelInfo{Enabled: true, Endpoint: "relay://hostid:studio-01"},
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

	card := NodeCard{
		Version: NodeCardVersion,
		HostID:  "hostid:mac-auth",
		Label:   "Mac Auth",
		TLSFP:   "sha256:" + strings.Repeat("cc", 32),
		Channels: NodeChannelManifest{
			P2P: P2PChannelInfo{Enabled: true, EndpointID: strings.Repeat("d", 64)},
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
			return "", &wsHandshakeError{status: 401, body: "invalid bearer token"}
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

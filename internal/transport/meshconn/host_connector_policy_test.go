package meshconn

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func policyTestSnap() LocalNetSnapshot {
	return LocalNetSnapshot{
		HasAnyNetwork:  true,
		HasLAN:         true,
		TailscaleReady: true,
		PathSignature:  "sig:home",
	}
}

func TestBuildHostDialPlanFixedFiltersToSingleChannel(t *testing.T) {
	in := HostDialInput{
		Card:        sampleMultiChannelCard(),
		RelaySecret: "kong-relay://secret@relay.example:8443",
	}
	plan := BuildHostDialPlan(in, policyTestSnap(), "")
	if len(plan.Candidates) != 4 {
		t.Fatalf("expected LAN/Tailscale/P2P/Relay candidates in auto mode, got %+v", plan.Candidates)
	}

	for _, channel := range []string{ChannelLAN, ChannelTailscale, ChannelP2P, ChannelRelay} {
		fixed := in
		fixed.RoutePolicy = kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeFixed, Channel: channel}
		got := BuildHostDialPlan(fixed, policyTestSnap(), "")
		if len(got.Candidates) != 1 || got.Candidates[0].Channel != channel {
			t.Fatalf("fixed %s: expected exactly that candidate, got %+v", channel, got.Candidates)
		}
		for _, st := range got.Statuses {
			if st.Channel == channel || !st.Enabled {
				continue
			}
			if st.Eligible || st.SkippedReason != SkipFixedOtherChannel {
				t.Fatalf("fixed %s: channel %s should be skipped as fixed_other_channel, got %+v", channel, st.Channel, st)
			}
		}
	}
}

func TestBuildHostDialPlanFixedLANIgnoresCooldown(t *testing.T) {
	in := HostDialInput{
		Card:        sampleMultiChannelCard(),
		RelaySecret: "kong-relay://secret@relay.example:8443",
		RoutePolicy: kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeFixed, Channel: ChannelLAN},
	}
	plan := BuildHostDialPlan(in, policyTestSnap(), "sig:home")
	if len(plan.Candidates) != 1 || plan.Candidates[0].Channel != ChannelLAN {
		t.Fatalf("fixed LAN must bypass the LAN cooldown, got %+v", plan.Candidates)
	}
}

func TestHostConnectorFixedRouteFailureKeepsActiveConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	connectedCh := make(chan struct{}, 4)
	var lanDials atomic.Int32
	card := sampleMultiChannelCard()
	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{
			Card:        card,
			RelaySecret: "kong-relay://secret@relay.example:8443",
		},
		StaggerDelay:   5 * time.Millisecond,
		DirectTimeout:  60 * time.Millisecond,
		OverlayTimeout: 120 * time.Millisecond,
		LocalNet:       func(context.Context) LocalNetSnapshot { return policyTestSnap() },
		DialEndpoint: func(_ context.Context, channel, _ string) (string, error) {
			if channel == ChannelRelay {
				return "relay-conn", nil
			}
			if channel == ChannelLAN {
				lanDials.Add(1)
			}
			return "", errors.New("channel unavailable")
		},
		OnConnected: func(_ HostDialOutcome[string], _ bool) {
			select {
			case connectedCh <- struct{}{}:
			default:
			}
		},
	})
	hc.Start(ctx)
	defer hc.Stop()

	select {
	case <-connectedCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for relay connection")
	}
	if _, active, _, _, _, _, _, _ := hc.Snapshot(); active != ChannelRelay {
		t.Fatalf("expected auto mode to connect over relay, got %s", active)
	}

	lanDialsBefore := lanDials.Load()
	hc.UpdateInput(HostDialInput{
		Card:        card,
		RelaySecret: "kong-relay://secret@relay.example:8443",
		RoutePolicy: kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeFixed, Channel: ChannelP2P},
	}, false)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		state, _, _, _, _, _, _, statuses := hc.Snapshot()
		var p2pErr string
		for _, st := range statuses {
			if st.Channel == ChannelP2P {
				p2pErr = st.LastError
			}
		}
		if state == HostStateConnected && p2pErr != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	state, active, _, _, _, _, _, statuses := hc.Snapshot()
	if state != HostStateConnected || active != ChannelRelay {
		t.Fatalf("failed fixed probe must keep the relay connection, got state=%s active=%s", state, active)
	}
	var p2pErr string
	for _, st := range statuses {
		if st.Channel == ChannelP2P {
			p2pErr = st.LastError
		}
	}
	if p2pErr == "" || !strings.Contains(p2pErr, "unavailable") {
		t.Fatalf("expected P2P failure to be recorded, got %q", p2pErr)
	}
	if got := lanDials.Load(); got != lanDialsBefore {
		t.Fatalf("fixed mode must not dial other channels, LAN dials %d -> %d", lanDialsBefore, got)
	}
}

func TestHostConnectorReturnToAutoResumesLANUpgrade(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	connectedCh := make(chan string, 8)
	var lanDials atomic.Int32
	card := sampleMultiChannelCard()
	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{
			Card:        card,
			RelaySecret: "kong-relay://secret@relay.example:8443",
			RoutePolicy: kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeFixed, Channel: ChannelRelay},
		},
		StaggerDelay:   5 * time.Millisecond,
		DirectTimeout:  60 * time.Millisecond,
		OverlayTimeout: 120 * time.Millisecond,
		LocalNet:       func(context.Context) LocalNetSnapshot { return policyTestSnap() },
		DialEndpoint: func(_ context.Context, channel, _ string) (string, error) {
			switch channel {
			case ChannelLAN:
				lanDials.Add(1)
				return "lan-conn", nil
			case ChannelRelay:
				return "relay-conn", nil
			default:
				return "", errors.New("channel unavailable")
			}
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			select {
			case connectedCh <- out.Channel:
			default:
			}
		},
	})
	hc.Start(ctx)
	defer hc.Stop()

	waitConnectedChannel(t, connectedCh, ChannelRelay)
	if got := lanDials.Load(); got != 0 {
		t.Fatalf("fixed relay mode must not dial LAN, got %d dials", got)
	}

	hc.UpdateInput(HostDialInput{
		Card:        card,
		RelaySecret: "kong-relay://secret@relay.example:8443",
		RoutePolicy: kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeAuto},
	}, false)

	waitConnectedChannel(t, connectedCh, ChannelLAN)
	if _, active, _, _, _, _, _, _ := hc.Snapshot(); active != ChannelLAN {
		t.Fatalf("expected LAN upgrade after returning to auto, got %s", active)
	}
}

func TestHostConnectorP2PPolicyChangeRedialsActiveP2P(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	connectedCh := make(chan string, 8)
	var p2pDials atomic.Int32
	card := sampleMultiChannelCard()
	hc := NewHostConnector(HostConnectorConfig[string]{
		InitialInput: HostDialInput{
			Card:        card,
			RelaySecret: "kong-relay://secret@relay.example:8443",
		},
		StaggerDelay:   5 * time.Millisecond,
		DirectTimeout:  60 * time.Millisecond,
		OverlayTimeout: 120 * time.Millisecond,
		LocalNet:       func(context.Context) LocalNetSnapshot { return policyTestSnap() },
		DialEndpoint: func(_ context.Context, channel, _ string) (string, error) {
			if channel == ChannelP2P {
				p2pDials.Add(1)
				return "p2p-conn", nil
			}
			return "", errors.New("channel unavailable")
		},
		OnConnected: func(out HostDialOutcome[string], _ bool) {
			select {
			case connectedCh <- out.Channel:
			default:
			}
		},
	})
	hc.Start(ctx)
	defer hc.Stop()

	waitConnectedChannel(t, connectedCh, ChannelP2P)
	initialDials := p2pDials.Load()

	hc.UpdateInput(HostDialInput{
		Card:        card,
		RelaySecret: "kong-relay://secret@relay.example:8443",
		P2PPolicy:   kongproto.HostP2PPolicy{Mode: kongproto.HostP2PRouteModeRelayOnly},
	}, false)
	waitP2PDials(t, &p2pDials, initialDials+1)
	relayOnlyDials := p2pDials.Load()

	hc.UpdateInput(HostDialInput{
		Card:        card,
		RelaySecret: "kong-relay://secret@relay.example:8443",
		P2PPolicy:   kongproto.HostP2PPolicy{Mode: kongproto.HostP2PRouteModeAuto},
	}, false)
	waitP2PDials(t, &p2pDials, relayOnlyDials+1)

	if _, active, _, _, _, _, _, _ := hc.Snapshot(); active != ChannelP2P {
		t.Fatalf("expected P2P to stay active across policy changes, got %s", active)
	}
}

func waitConnectedChannel(t *testing.T, ch <-chan string, want string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case got := <-ch:
			if got == want {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s connection", want)
		}
	}
}

func waitP2PDials(t *testing.T, dials *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if dials.Load() >= want {
			// Let the probe finish promoting and clear upgradeRunning before the
			// next policy change.
			time.Sleep(50 * time.Millisecond)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d P2P dials, got %d", want, dials.Load())
}

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestNodeCardExchangeBroadcastAndTwoTierPermissions(t *testing.T) {
	srv, _, _ := startPhase1TestServer(t, daemonctl.Config{
		DirectListenAddr: "127.0.0.1:0",
		ExtraListeners:   []string{"tcp://127.0.0.1:0"},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	localCli, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: srv.cfg})
	if err != nil {
		t.Fatalf("local Connect: %v", err)
	}
	defer localCli.Close(ctx)

	var st kongproto.ServerStatus
	if _, err := localCli.Call(ctx, "management.status", nil, &st); err != nil {
		t.Fatalf("management.status: %v", err)
	}
	if st.NodeCard == nil || st.NodeCard.Version != kongproto.NodeCardVersion || st.NodeCard.HostID == "" {
		t.Fatalf("expected ServerStatus.NodeCard, got %+v", st.NodeCard)
	}
	if !st.NodeCard.Capabilities.SupportsSSHOutbound || !st.NodeCard.Channels.LAN.Enabled || len(st.NodeCard.Channels.LAN.Endpoints) == 0 {
		t.Fatalf("unexpected NodeCard capabilities/channels: %+v", st.NodeCard)
	}

	// Create pairing invitation and verify NodeCard is embedded in PairingBundle and returned from /api/pair/exchange.
	var pairInfo kongproto.PairingInfo
	if _, err := localCli.Call(ctx, "management.pairing.create", nil, &pairInfo); err != nil {
		t.Fatalf("management.pairing.create: %v", err)
	}
	if pairInfo.Bundle.Card == nil || pairInfo.Bundle.Card.HostID != st.HostID {
		t.Fatalf("expected NodeCard inside PairingBundle, got %+v", pairInfo.Bundle)
	}
	parsedBundle, err := kongrpc.ParsePairingCode(pairInfo.Code)
	if err != nil || parsedBundle.Card == nil {
		t.Fatalf("ParsePairingCode failed: err=%v bundle=%+v", err, parsedBundle)
	}

	pairedRec, err := kongrpc.ExchangePairingBundle(ctx, parsedBundle, "iPad Pro", nil)
	if err != nil {
		t.Fatalf("ExchangePairingBundle: %v", err)
	}
	if pairedRec.Card == nil || pairedRec.Card.HostID != st.HostID || pairedRec.Token == "" {
		t.Fatalf("expected paired HostRecord with NodeCard and access token, got %+v", pairedRec)
	}

	// Connect over LAN TLS as PrincipalExternal and listen for node_card_changed.
	nodeCardEvents := make(chan kongproto.NodeCard, 4)
	lanEP := st.NodeCard.Channels.LAN.Endpoints[0]
	extCli, extBoot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:         daemonctl.Config{StateDir: t.TempDir()},
		Endpoint:       lanEP,
		TLSFingerprint: st.NodeCard.TLSFP,
		BearerToken:    pairedRec.Token,
		ClientLabel:    "iPad Pro",
		ClientKind:     "ios",
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "node_card_changed" {
				var nc kongproto.NodeCard
				if json.Unmarshal(ev.Data, &nc) == nil {
					select {
					case nodeCardEvents <- nc:
					default:
					}
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect over LAN TLS: %v", err)
	}
	defer extCli.Close(ctx)

	if extBoot.ServerStatus.You == nil || extBoot.ServerStatus.You.Kind != kongproto.PrincipalKindExternal {
		t.Fatalf("expected PrincipalKindExternal on LAN TLS, got %+v", extBoot.ServerStatus.You)
	}
	// PrincipalExternal cannot call server.stop or writable creation.* (403 Refused).
	if _, err := extCli.CallRaw(ctx, "server.stop", map[string]any{"force": true}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected 403 on server.stop from PrincipalExternal, got %v", err)
	}
	if _, err := extCli.CallRaw(ctx, "creation.build", map[string]any{}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected 403 on creation.build from PrincipalExternal, got %v", err)
	}

	// PrincipalExternal CAN update server settings (e.g., toggle P2PEnabled=false), which emits node_card_changed with monotonic UpdatedAtMs!
	nextSettings := st.Settings
	nextSettings.P2PEnabled = false
	var updatedSt kongproto.ServerStatus
	if _, err := extCli.Call(ctx, "management.settings.update", nextSettings, &updatedSt); err != nil {
		t.Fatalf("PrincipalExternal management.settings.update failed: %v", err)
	}
	select {
	case pushedCard := <-nodeCardEvents:
		if pushedCard.Channels.P2P.Enabled {
			t.Fatalf("expected P2P.Enabled=false in pushed NodeCard, got %+v", pushedCard.Channels)
		}
		if pushedCard.UpdatedAtMs <= st.NodeCard.UpdatedAtMs {
			t.Fatalf("expected monotonic UpdatedAtMs (%d > %d)", pushedCard.UpdatedAtMs, st.NodeCard.UpdatedAtMs)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for node_card_changed broadcast")
	}

	// Verify /api/ping works over authenticated external HTTP.
	hc, baseURL := extCli.HTTPClient(3 * time.Second)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/ping", nil)
	req.Header.Set("Authorization", "Bearer "+pairedRec.Token)
	resp, err := hc.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 /api/ping, got resp=%+v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	_ = srv
}

func TestNodeCardRebucketsHeadscaleCustomTailscaleDomain(t *testing.T) {
	rec := kongproto.HostRecord{
		ID:        "host:dev-remote",
		HostID:    "hostid:dev-remote",
		Label:     "kong-dev-remote",
		Endpoints: []string{"https://kong-dev-remote.ts.example.net"},
		Card: &kongproto.NodeCard{
			Version: kongproto.NodeCardVersion,
			HostID:  "hostid:dev-remote",
			Label:   "kong-dev-remote",
			Channels: kongproto.NodeChannelManifest{
				LAN: kongproto.LANChannelInfo{
					Enabled:   true,
					Endpoints: []string{"https://kong-dev-remote.ts.example.net"},
				},
			},
		},
	}
	card := kongproto.NodeCardFromHostRecord(rec)
	if card.Channels.LAN.Enabled || len(card.Channels.LAN.Endpoints) != 0 {
		t.Fatalf("expected Headscale domain removed from LAN channel, got %+v", card.Channels.LAN)
	}
	if !card.Channels.Tailscale.Enabled || len(card.Channels.Tailscale.Endpoints) != 1 || card.Channels.Tailscale.Endpoints[0] != "https://kong-dev-remote.ts.example.net" {
		t.Fatalf("expected Headscale domain classified under Tailscale channel, got %+v", card.Channels.Tailscale)
	}
	if card.Channels.Tailscale.DNSName != "kong-dev-remote.ts.example.net" {
		t.Fatalf("expected Tailscale DNSName populated, got %q", card.Channels.Tailscale.DNSName)
	}
}

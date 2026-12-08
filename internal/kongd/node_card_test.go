package kongd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// The card names the device key and the link's local addresses; a pairing
// code carries it, the exchange returns it, and a paired device on the link
// handler is an external principal: it may change settings (and sees the
// new card pushed with a later time) but may not stop the server or build.
func TestNodeCardExchangeBroadcastAndTwoTierPermissions(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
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
	if !st.NodeCard.Capabilities.SupportsSSHOutbound || st.NodeCard.DeviceKey() == "" || len(st.NodeCard.Channels.P2P.DirectAddrs) == 0 {
		t.Fatalf("unexpected NodeCard capabilities/channels: %+v", st.NodeCard)
	}

	var pairInfo kongproto.PairingInfo
	if _, err := localCli.Call(ctx, "management.pairing.create", nil, &pairInfo); err != nil {
		t.Fatalf("management.pairing.create: %v", err)
	}
	if pairInfo.Bundle.Card == nil || pairInfo.Bundle.Card.DeviceKey() != st.NodeCard.DeviceKey() {
		t.Fatalf("expected NodeCard inside PairingBundle, got %+v", pairInfo.Bundle)
	}
	parsedBundle, err := kongrpc.ParsePairingCode(pairInfo.Code)
	if err != nil || parsedBundle.Card == nil {
		t.Fatalf("ParsePairingCode failed: err=%v bundle=%+v", err, parsedBundle)
	}

	// The handler every link stream is served by.
	linkSrv := httptest.NewServer(srv.remoteServeHandler(srv.authorizeLinkRequest))
	defer linkSrv.Close()
	exResp, err := http.Post(linkSrv.URL+"/api/pair/exchange", "application/json",
		strings.NewReader(`{"token":"`+parsedBundle.Token+`","label":"iPad Pro"}`))
	if err != nil {
		t.Fatalf("POST /api/pair/exchange: %v", err)
	}
	var ex kongproto.PairExchangeResult
	_ = json.NewDecoder(exResp.Body).Decode(&ex)
	exResp.Body.Close()
	if exResp.StatusCode != http.StatusOK || ex.AccessToken == "" || ex.Card.HostID != st.HostID || ex.Card.DeviceKey() != st.NodeCard.DeviceKey() {
		t.Fatalf("exchange = %d %+v, want a token and this device's card", exResp.StatusCode, ex)
	}

	nodeCardEvents := make(chan kongproto.NodeCard, 4)
	extCli, extBoot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: t.TempDir()},
		Endpoint:    linkSrv.URL,
		BearerToken: ex.AccessToken,
		ClientLabel: "iPad Pro",
		ClientKind:  "ios",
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
		t.Fatalf("Connect as the paired device: %v", err)
	}
	defer extCli.Close(ctx)
	if extBoot.ServerStatus.You == nil || extBoot.ServerStatus.You.Kind != kongproto.PrincipalKindExternal {
		t.Fatalf("expected PrincipalKindExternal, got %+v", extBoot.ServerStatus.You)
	}
	if _, err := extCli.CallRaw(ctx, "server.stop", map[string]any{"force": true}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected 403 on server.stop from PrincipalExternal, got %v", err)
	}
	if _, err := extCli.CallRaw(ctx, "creation.build", map[string]any{}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected 403 on creation.build from PrincipalExternal, got %v", err)
	}

	nextSettings := st.Settings
	nextSettings.Hostname = "renamed-kong"
	var updatedSt kongproto.ServerStatus
	if _, err := extCli.Call(ctx, "management.settings.update", nextSettings, &updatedSt); err != nil {
		t.Fatalf("PrincipalExternal management.settings.update failed: %v", err)
	}
	select {
	case pushedCard := <-nodeCardEvents:
		if pushedCard.Label != "renamed-kong" {
			t.Fatalf("pushed card label = %q, want the new name", pushedCard.Label)
		}
		if pushedCard.UpdatedAtMs <= st.NodeCard.UpdatedAtMs {
			t.Fatalf("expected monotonic UpdatedAtMs (%d > %d)", pushedCard.UpdatedAtMs, st.NodeCard.UpdatedAtMs)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for node_card_changed broadcast")
	}

	hc, baseURL := extCli.HTTPClient(3 * time.Second)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/ping", nil)
	req.Header.Set("Authorization", "Bearer "+ex.AccessToken)
	resp, err := hc.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 /api/ping, got resp=%+v err=%v", resp, err)
	}
	_ = resp.Body.Close()
}

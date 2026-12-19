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

// The card names the device key and the link's local addresses; a join
// link carries it, and one of the user's devices on the link handler is an
// external principal: it may change settings (and sees the new card pushed
// with a later time) but may not stop the server or rebuild Kong, which stay
// with the person at the computer.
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
	if err := localCli.Call(ctx, "management.status", nil, &st); err != nil {
		t.Fatalf("management.status: %v", err)
	}
	if st.NodeCard == nil || st.NodeCard.Version != kongproto.NodeCardVersion || st.NodeCard.HostID == "" {
		t.Fatalf("expected ServerStatus.NodeCard, got %+v", st.NodeCard)
	}
	if !st.NodeCard.Capabilities.SupportsSSHOutbound || st.NodeCard.DeviceKey() == "" || len(st.NodeCard.Channels.P2P.DirectAddrs) == 0 {
		t.Fatalf("unexpected NodeCard capabilities/channels: %+v", st.NodeCard)
	}

	var code kongproto.DevicesLink
	if err := localCli.Call(ctx, kongproto.DevicesLinkMethod, nil, &code); err != nil {
		t.Fatalf("devices.link: %v", err)
	}
	target, _, err := kongproto.DevicesJoinInput{Link: code.Link}.Resolve()
	if err != nil || target.DeviceKey() != st.NodeCard.DeviceKey() || target.HostID != st.HostID {
		t.Fatalf("join link card = %+v err=%v, want this device's card", target, err)
	}

	// The handler every link stream is served by, for an iPad that joined.
	ipadKey := testDeviceKey(0x46)
	srv.devicesList().add(ipadKey, "iPad Pro", "ipados", kongproto.DeviceAddedNearby)
	linkSrv := httptest.NewServer(srv.remoteServeHandler(func(*http.Request) (kongproto.Principal, error) {
		return srv.linkPrincipal(kongproto.Principal{Transport: "link", Path: "lan", Display: "lan", RemoteAddr: "p2p://" + ipadKey}, ipadKey), nil
	}))
	defer linkSrv.Close()

	nodeCardEvents := make(chan kongproto.NodeCard, 4)
	extCli, extBoot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:   daemonctl.Config{StateDir: t.TempDir()},
		Endpoint: linkSrv.URL,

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
		t.Fatalf("Connect as the iPad: %v", err)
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
	if err := extCli.Call(ctx, "management.settings.update", nextSettings, &updatedSt); err != nil {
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
	resp, err := hc.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 /api/ping, got resp=%+v err=%v", resp, err)
	}
	_ = resp.Body.Close()
}

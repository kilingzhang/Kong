//go:build !ios && !android

package servercli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/portfwd"
)

func startMockRemoteControlServer(t *testing.T, handler func(kongproto.RequestMessage) (any, *kongproto.APIError)) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/control", func(w http.ResponseWriter, r *http.Request) {
		ws, err := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{
			AllowedSubprotocols: []string{kongproto.ControlProtocol},
		})
		if err != nil {
			return
		}
		defer ws.ForceClose()
		if _, _, err := ws.ReadMessage(); err != nil {
			return
		}
		welcome, _ := json.Marshal(kongproto.WelcomeMessage{
			Type:        "welcome",
			APIRevision: kongproto.CurrentAPIRevision,
			Client:      &kongproto.WelcomeClient{ID: "cli-remote-test", ReconnectToken: "rt-remote"},
		})
		if err := ws.WriteText(welcome); err != nil {
			return
		}
		for {
			_, raw, rErr := ws.ReadMessage()
			if rErr != nil {
				return
			}
			var req kongproto.RequestMessage
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			respMsg := kongproto.ResponseMessage{
				Type: "response",
				ID:   req.ID,
				Seq:  1,
			}
			payload, apiErr := handler(req)
			if apiErr != nil {
				respMsg.Error = apiErr
			} else if payload != nil {
				b, _ := json.Marshal(payload)
				respMsg.Payload = b
			}
			rawResp, _ := json.Marshal(respMsg)
			if err := ws.WriteText(rawResp); err != nil {
				return
			}
		}
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func TestDispatchRemoteStatusJSONAndText(t *testing.T) {
	wantDoctor := kongproto.RemoteHostDoctorReport{
		Platform:        "darwin",
		Backend:         "macos-sck",
		HardwareEncoder: "VideoToolbox",
		Capabilities: kongproto.RemoteHostCapabilities{
			HEVC:           true,
			Chroma444:      true,
			HDR:            true,
			ZeroCopy:       true,
			VirtualDisplay: true,
		},
		Permissions: map[string]string{
			"screen_recording": "granted",
			"accessibility":    "granted",
		},
		PrivacyModes:     []kongproto.RemoteHostPrivacyMode{kongproto.RemoteHostPrivacyCurtain},
		PortForwardReady: true,
		GuardHealthy:     true,
		ActiveSessions:   1,
		ActiveLeases:     1,
	}
	wantPrivacy := kongproto.RemoteHostPrivacyState{
		Mode:        kongproto.RemoteHostPrivacyCurtain,
		HostMuted:   true,
		GuardActive: true,
	}

	ts := startMockRemoteControlServer(t, func(req kongproto.RequestMessage) (any, *kongproto.APIError) {
		switch req.Method {
		case "remotehost.doctor":
			return wantDoctor, nil
		case "remotehost.privacy.status":
			return wantPrivacy, nil
		default:
			return nil, &kongproto.APIError{Code: kongproto.ErrCodeMethodNotFound, Message: "unknown method"}
		}
	})

	target := cliTarget{stateDir: t.TempDir(), serverSelector: ts.URL}
	var out, errOut bytes.Buffer
	code := dispatchRemoteGroupWithIO(target, []string{"status", "--json"}, &out, &errOut)
	if code != remoteExitOK {
		t.Fatalf("remote status --json exit=%d, want 0; stderr=%s", code, errOut.String())
	}

	var got remoteStatusReport
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode JSON status failed: %v; raw=%s", err, out.String())
	}
	if got.HardwareEncoder != "VideoToolbox" || !got.Capabilities.Chroma444 || !got.Capabilities.VirtualDisplay {
		t.Fatalf("unexpected decoded doctor fields: %+v", got.RemoteHostDoctorReport)
	}
	if got.Privacy == nil || got.Privacy.Mode != kongproto.RemoteHostPrivacyCurtain || !got.Privacy.HostMuted || !got.Privacy.GuardActive {
		t.Fatalf("unexpected decoded privacy state: %+v", got.Privacy)
	}

	out.Reset()
	errOut.Reset()
	code = dispatchRemoteGroupWithIO(target, []string{"status"}, &out, &errOut)
	if code != remoteExitOK {
		t.Fatalf("remote status text exit=%d, want 0; stderr=%s", code, errOut.String())
	}
	text := out.String()
	for _, want := range []string{
		"Platform:      darwin",
		"Hardware Enc:  VideoToolbox",
		"HEVC/444/HDR:  true/true/true",
		"Privacy:       mode=curtain muted=true guard=true",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("status summary missing %q;\ngot:\n%s", want, text)
		}
	}
}

func TestDispatchRemoteWakeJSONTextAndUsage(t *testing.T) {
	ts := startMockRemoteControlServer(t, func(req kongproto.RequestMessage) (any, *kongproto.APIError) {
		if req.Method != "mesh.wol.wake" {
			return nil, &kongproto.APIError{Code: kongproto.ErrCodeMethodNotFound, Message: "unknown"}
		}
		var params map[string]string
		_ = json.Unmarshal(req.Payload, &params)
		return remoteWakeResponse{
			OK:           true,
			TargetNodeID: params["node_id"],
			TargetLabel:  "Workstation",
			RelayedVia:   "mac-mini",
			PacketsSent:  3,
			MACs:         []string{"aa:bb:cc:dd:ee:ff"},
			Broadcasts:   []string{"192.168.1.255:9"},
		}, nil
	})

	target := cliTarget{stateDir: t.TempDir(), serverSelector: ts.URL}
	var out, errOut bytes.Buffer

	if code := dispatchRemoteGroupWithIO(target, []string{"wake"}, &out, &errOut); code != remoteExitUsage {
		t.Fatalf("remote wake without args exit=%d, want %d", code, remoteExitUsage)
	}

	out.Reset()
	errOut.Reset()
	if code := dispatchRemoteGroupWithIO(target, []string{"wake", "node-win", "--json"}, &out, &errOut); code != remoteExitOK {
		t.Fatalf("remote wake --json exit=%d, want 0; stderr=%s", code, errOut.String())
	}
	var got remoteWakeResponse
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("decode wake JSON failed: %v", err)
	}
	if !got.OK || got.TargetNodeID != "node-win" || got.PacketsSent != 3 || got.RelayedVia != "mac-mini" {
		t.Fatalf("unexpected wake response: %+v", got)
	}

	out.Reset()
	errOut.Reset()
	if code := dispatchRemoteGroupWithIO(target, []string{"wake", "node-win"}, &out, &errOut); code != remoteExitOK {
		t.Fatalf("remote wake text exit=%d, want 0; stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "sent 3 wake packet(s) to Workstation (node-win) via relay mac-mini") {
		t.Fatalf("unexpected wake text output: %q", out.String())
	}
}

func TestDispatchRemotePortForwardPolicyAndUsage(t *testing.T) {
	ts := startMockRemoteControlServer(t, func(req kongproto.RequestMessage) (any, *kongproto.APIError) {
		if req.Method == "portfwd.ticket" {
			return nil, &kongproto.APIError{
				Code:    kongproto.ErrCodeRefused,
				Message: "policy denied: LAN port forwarding disabled (port_forward_allow_lan=false)",
			}
		}
		return nil, &kongproto.APIError{Code: kongproto.ErrCodeMethodNotFound, Message: "unknown"}
	})

	target := cliTarget{stateDir: t.TempDir(), serverSelector: ts.URL}
	var out, errOut bytes.Buffer

	if code := dispatchRemoteGroupWithIO(target, []string{"port-forward"}, &out, &errOut); code != remoteExitUsage {
		t.Fatalf("missing port-forward spec exit=%d, want %d", code, remoteExitUsage)
	}

	errOut.Reset()
	if code := dispatchRemoteGroupWithIO(target, []string{"port-forward", "5432:169.254.169.254:80"}, &out, &errOut); code != remoteExitPortForwardPolicy {
		t.Fatalf("metadata target exit=%d, want %d; stderr=%s", code, remoteExitPortForwardPolicy, errOut.String())
	}

	errOut.Reset()
	if code := dispatchRemoteGroupWithIO(target, []string{"port-forward", "18080:192.168.1.50:8080"}, &out, &errOut); code != remoteExitPortForwardPolicy {
		t.Fatalf("LAN policy denial exit=%d, want %d; stderr=%s", code, remoteExitPortForwardPolicy, errOut.String())
	}
}

func TestClassifyRemoteCLIExitCode(t *testing.T) {
	cases := []struct {
		name          string
		err           error
		isPortForward bool
		want          int
	}{
		{name: "nil", err: nil, want: remoteExitOK},
		{name: "generic", err: errors.New("boom"), want: remoteExitError},
		{name: "invalid target", err: fmt.Errorf("wrap: %w", portfwd.ErrInvalidTarget), isPortForward: true, want: remoteExitUsage},
		{name: "unauthorized refused", err: &kongproto.APIError{Code: kongproto.ErrCodeRefused, Message: "paired identity required"}, want: remoteExitUnauthorized},
		{name: "unauthorized identity", err: &kongproto.APIError{Code: kongproto.ErrCodeDesktopIdentityRequired, Message: "pair first"}, want: remoteExitUnauthorized},
		{name: "offline refused", err: syscall.ECONNREFUSED, want: remoteExitOffline},
		{name: "offline unavailable", err: &kongproto.APIError{Code: kongproto.ErrCodeClientUnavailable, Message: "node offline"}, want: remoteExitOffline},
		{name: "unsupported backend", err: &kongproto.APIError{Code: kongproto.ErrCodeRemoteHostUnsupported, Message: "unsupported"}, want: remoteExitUnsupported},
		{name: "unsupported permission", err: &kongproto.APIError{Code: kongproto.ErrCodePermissionDenied, Message: "screen recording denied"}, want: remoteExitUnsupported},
		{name: "portfwd sentinel", err: fmt.Errorf("blocked: %w", portfwd.ErrPolicyDenied), isPortForward: true, want: remoteExitPortForwardPolicy},
		{name: "portfwd rpc policy", err: &kongproto.APIError{Code: kongproto.ErrCodeRefused, Message: "policy denied: allow_lan"}, isPortForward: true, want: remoteExitPortForwardPolicy},
	}
	for _, tc := range cases {
		if got := classifyRemoteCLIExitCode(tc.err, tc.isPortForward); got != tc.want {
			t.Fatalf("%s: classifyRemoteCLIExitCode(%v, %t) = %d, want %d", tc.name, tc.err, tc.isPortForward, got, tc.want)
		}
	}
}

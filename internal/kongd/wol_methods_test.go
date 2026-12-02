//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRemoteHostDoctorRedactedReportAndPermissions(t *testing.T) {
	handle := &fakePrivacyGuardHandle{}
	withFakePrivacyGuardProvider(t, handle, nil)

	env := &remoteHostTestEnv{
		backend: &fakeRemoteHostBackend{
			displays: []kongproto.RemoteHostDisplay{{ID: 1, Width: 1920, Height: 1080, Scale: 2, IsMain: true}},
		},
		indicator: &fakeIndicator{},
		clock:     newFakeClock(),
		devices:   map[string]kongproto.PairedClientSummary{},
	}
	pBackend := &privacyFakeBackend{fakeRemoteHostBackend: env.backend, mode: kongproto.RemoteHostPrivacyOff}
	vb := &fakeVirtualDisplayBackend{fakeRemoteHostBackend: env.backend}
	_ = vb

	srv, _, _ := startPhase1TestServer(t, daemonctl.Config{}, WithServerDeps(ServerDeps{
		RemoteHostFactory: func() (kongproto.RemoteHostBackend, error) {
			return pBackend, nil
		},
		LocalUIVerifier: fakeLocalUIVerifier{},
	}))
	srv.meshSync.device.hardware = &kongproto.DeviceHardware{GPU: "Apple M4"}
	srv.remoteHost.env.Permissions = fakePermissionChecker{granted: true}
	srv.remoteHost.env.Backend = pBackend
	srv.remoteHost.deviceLookup = func(id string) (kongproto.PairedClientSummary, bool) {
		c, ok := env.devices[id]
		return c, ok
	}

	env.addDevice("dev-view", "Viewer", true, false)
	env.addDevice("dev-off", "NoView", false, false)
	env.addDevice("dev-ctrl", "Controller", true, true)

	// Unverified caller must be refused.
	if _, apiErr := srv.remoteHostDoctor(context.Background(), kongproto.Principal{Kind: "anonymous"}, nil); apiErr == nil || apiErr.Code != kongproto.ErrCodeDesktopIdentityRequired {
		t.Fatalf("expected desktop_identity_required for unverified caller, got %v", apiErr)
	}

	// Paired device without view permission must be refused.
	pOff := kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionPairedBearer, PairedClientID: "dev-off"}
	if _, apiErr := srv.remoteHostDoctor(context.Background(), pOff, nil); apiErr == nil || apiErr.Code != kongproto.ErrCodeRemoteDisabled {
		t.Fatalf("expected remote_disabled for view-off paired device, got %v", apiErr)
	}

	// Same-user local CLI Unix peer is allowed read-only doctor output.
	uid := os.Getuid()
	cliLocal := kongproto.Principal{Kind: "peer", Admission: kongproto.AdmissionPeerCredentials, Transport: "unix", UID: &uid, PID: intPtr(99999)}
	rawRes, apiErr := srv.remoteHostDoctor(context.Background(), cliLocal, nil)
	if apiErr != nil {
		t.Fatalf("local unix peer remoteHostDoctor failed: %v", apiErr)
	}
	rep := rawRes.(kongproto.RemoteHostDoctorReport)
	if rep.Platform != "darwin" || rep.Backend != "darwin" {
		t.Fatalf("unexpected platform/backend: %+v", rep)
	}
	if rep.Permissions["screen_recording"] != "granted" || rep.Permissions["accessibility"] != "granted" {
		t.Fatalf("unexpected permissions: %+v", rep.Permissions)
	}
	if rep.HardwareEncoder != "videotoolbox" || !rep.Capabilities.HEVC || !rep.Capabilities.Chroma444 || !rep.Capabilities.HDR || !rep.Capabilities.ZeroCopy {
		t.Fatalf("unexpected hardware capabilities for Apple M4: %+v", rep)
	}
	if !rep.PortForwardReady || !rep.GuardHealthy {
		t.Fatalf("expected port_forward_ready and guard_healthy true, got %+v", rep)
	}
	if len(rep.PrivacyModes) == 0 {
		t.Fatalf("expected non-empty privacy_modes, got %+v", rep)
	}

	// Paired viewer with active session + lease + armed privacy guard reflects live counts & guard health.
	pCtrl := kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionPairedBearer, PairedClientID: "dev-ctrl"}
	subjCtrl := srv.remoteHost.Subject(pCtrl)
	sid := attachTestPrivacyViewer(t, srv.remoteHost, subjCtrl)
	if _, _, err := srv.remoteHost.ControlAcquire(context.Background(), subjCtrl, sid); err != nil {
		t.Fatalf("ControlAcquire: %v", err)
	}
	if _, err := srv.remoteHost.SetPrivacyMode(context.Background(), subjCtrl, kongproto.RemoteHostPrivacyCurtain, nil); err != nil {
		t.Fatalf("SetPrivacyMode: %v", err)
	}

	pView := kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionPairedBearer, PairedClientID: "dev-view"}
	rawRes2, apiErr := srv.remoteHostDoctor(context.Background(), pView, nil)
	if apiErr != nil {
		t.Fatalf("paired viewer remoteHostDoctor failed: %v", apiErr)
	}
	rep2 := rawRes2.(kongproto.RemoteHostDoctorReport)
	if rep2.ActiveSessions != 1 || rep2.ActiveLeases != 1 || !rep2.GuardHealthy {
		t.Fatalf("expected active_sessions=1 active_leases=1 guard_healthy=true, got %+v", rep2)
	}

	// Simulate guard child dying while privacy guard is armed -> GuardHealthy becomes false.
	handle.mu.Lock()
	handle.armed = false
	handle.mu.Unlock()
	rawRes3, apiErr := srv.remoteHostDoctor(context.Background(), pView, nil)
	if apiErr != nil {
		t.Fatalf("remoteHostDoctor after guard drop: %v", apiErr)
	}
	if rawRes3.(kongproto.RemoteHostDoctorReport).GuardHealthy {
		t.Fatal("expected guard_healthy=false when armed guard process is dead")
	}

	// Redaction check: doctor payload never contains secrets, tokens, or local IPs.
	encoded, _ := json.Marshal(rep2)
	for _, forbidden := range []string{"127.0.0.1", "password", "token", "keychain", "Bearer", "/Users/"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("doctor report leaked %q: %s", forbidden, string(encoded))
		}
	}

	// Unsupported backend reports backend="none" and hardware_encoder="none".
	srv.remoteHost.env.Backend = remoteHostUnsupportedBackend{}
	rawNone, apiErr := srv.remoteHostDoctor(context.Background(), cliLocal, nil)
	if apiErr != nil {
		t.Fatalf("remoteHostDoctor unsupported: %v", apiErr)
	}
	repNone := rawNone.(kongproto.RemoteHostDoctorReport)
	if repNone.Backend != "none" || repNone.HardwareEncoder != "none" || repNone.Capabilities.HEVC || repNone.Capabilities.ZeroCopy {
		t.Fatalf("expected none backend capabilities, got %+v", repNone)
	}
}

func TestWOLInterfaceFilteringAndDirectedBroadcast(t *testing.T) {
	macEN0, _ := net.ParseMAC("aa:bb:cc:dd:ee:01")
	macEN1, _ := net.ParseMAC("aa:bb:cc:dd:ee:02")
	macUtun, _ := net.ParseMAC("aa:bb:cc:dd:ee:03")
	macZero, _ := net.ParseMAC("00:00:00:00:00:00")

	ifaces := []wolInterfaceInfo{
		{
			Name:         "en0",
			Flags:        net.FlagUp | net.FlagBroadcast,
			HardwareAddr: macEN0,
			Addrs: []net.Addr{
				&net.IPNet{IP: net.ParseIP("192.168.10.42"), Mask: net.CIDRMask(24, 32)},
				&net.IPNet{IP: net.ParseIP("100.64.1.5"), Mask: net.CIDRMask(32, 32)},    // Tailscale CGNAT ignored
				&net.IPNet{IP: net.ParseIP("169.254.4.5"), Mask: net.CIDRMask(16, 32)},  // Link-local ignored
				&net.IPNet{IP: net.ParseIP("192.168.64.5"), Mask: net.CIDRMask(24, 32)}, // VM bridge subnet ignored
			},
		},
		{
			Name:         "en1",
			Flags:        net.FlagBroadcast, // Down -> ignored
			HardwareAddr: macEN1,
			Addrs:        []net.Addr{&net.IPNet{IP: net.ParseIP("192.168.20.10"), Mask: net.CIDRMask(24, 32)}},
		},
		{
			Name:         "lo0",
			Flags:        net.FlagUp | net.FlagLoopback,
			HardwareAddr: macEN1,
			Addrs:        []net.Addr{&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)}},
		},
		{
			Name:         "utun4",
			Flags:        net.FlagUp | net.FlagPointToPoint,
			HardwareAddr: macUtun,
			Addrs:        []net.Addr{&net.IPNet{IP: net.ParseIP("10.8.0.2"), Mask: net.CIDRMask(24, 32)}},
		},
		{
			Name:         "docker0",
			Flags:        net.FlagUp | net.FlagBroadcast,
			HardwareAddr: macUtun,
			Addrs:        []net.Addr{&net.IPNet{IP: net.ParseIP("172.17.0.1"), Mask: net.CIDRMask(16, 32)}},
		},
		{
			Name:         "en2",
			Flags:        net.FlagUp | net.FlagBroadcast,
			HardwareAddr: macZero, // Missing / zero MAC -> ignored
			Addrs:        []net.Addr{&net.IPNet{IP: net.ParseIP("192.168.30.10"), Mask: net.CIDRMask(24, 32)}},
		},
	}

	got := wolTargetsFromInterfaces(ifaces)
	if len(got) != 2 {
		t.Fatalf("expected 2 WOLTargets for en0 (directed + 255.255.255.255), got %+v", got)
	}
	wantDirected := kongproto.WOLTarget{MAC: "aa:bb:cc:dd:ee:01", Broadcast: "192.168.10.255", Interface: "en0"}
	wantGlobal := kongproto.WOLTarget{MAC: "aa:bb:cc:dd:ee:01", Broadcast: "255.255.255.255", Interface: "en0"}
	if got[0] != wantDirected || got[1] != wantGlobal {
		t.Fatalf("got WOLTargets = %+v, want [%+v, %+v]", got, wantDirected, wantGlobal)
	}
}

func TestWOLMagicPacketFormatAndLocalBroadcast(t *testing.T) {
	mac, err := net.ParseMAC("11:22:33:44:55:66")
	if err != nil {
		t.Fatal(err)
	}
	pkt := buildMagicPacket(mac)
	if len(pkt) != 102 {
		t.Fatalf("magic packet length = %d, want 102", len(pkt))
	}
	for i := 0; i < 6; i++ {
		if pkt[i] != 0xff {
			t.Fatalf("header byte %d = %#x, want 0xff", i, pkt[i])
		}
	}
	for rep := 0; rep < 16; rep++ {
		off := 6 + rep*6
		if !bytes.Equal(pkt[off:off+6], mac) {
			t.Fatalf("repetition %d mismatch: %x", rep, pkt[off:off+6])
		}
	}

	// Verify real UDP send against a local loopback UDP listener.
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	if err := sendWOLMagicPacketUDP(context.Background(), pc.LocalAddr().String(), pkt); err != nil {
		t.Fatalf("sendWOLMagicPacketUDP: %v", err)
	}
	_ = pc.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 256)
	n, _, err := pc.ReadFrom(buf)
	if err != nil || n != 102 || !bytes.Equal(buf[:n], pkt) {
		t.Fatalf("UDP loopback received (%d, %v), want 102-byte magic packet", n, err)
	}

	srv, _, _ := startPhase1TestServer(t, daemonctl.Config{})
	uid := os.Getuid()
	localP := kongproto.Principal{Kind: kongproto.PrincipalKindLocal, Transport: "unix", UID: &uid}

	// Unauthenticated caller refused.
	if _, apiErr := srv.meshWOLWake(context.Background(), kongproto.Principal{Kind: "anonymous"}, json.RawMessage(`{"node_id":"nas"}`)); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("expected 403 for anonymous WOL caller, got %v", apiErr)
	}
	// Missing query returns 400.
	if _, apiErr := srv.meshWOLWake(context.Background(), localP, json.RawMessage(`{}`)); apiErr == nil || apiErr.Status != 400 {
		t.Fatalf("expected 400 for empty WOL query, got %v", apiErr)
	}
	// Unknown node returns 404 target_not_found.
	if _, apiErr := srv.meshWOLWake(context.Background(), localP, json.RawMessage(`{"node_id":"missing-node"}`)); apiErr == nil || apiErr.Code != kongproto.ErrCodeTargetNotFound {
		t.Fatalf("expected target_not_found, got %v", apiErr)
	}

	// Register offline target node with WOLTargets and node without WOLTargets.
	if _, _, _, err := srv.transports.hosts.put(kongproto.HostRecord{
		ID:        "host:no-wol",
		HostID:    "hid-no-wol",
		Label:     "No WOL",
		Endpoints: []string{"https://192.168.77.2:8421"},
		Disabled:  true,
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, apiErr := srv.meshWOLWake(context.Background(), localP, json.RawMessage(`{"node_id":"No WOL"}`)); apiErr == nil || apiErr.Code != kongproto.ErrCodeRemoteHostUnsupported {
		t.Fatalf("expected unsupported for node without WOL targets, got %v", apiErr)
	}

	if _, _, _, err := srv.transports.hosts.put(kongproto.HostRecord{
		ID:        "host:nas",
		HostID:    "hid-nas",
		Label:     "Office NAS",
		Endpoints: []string{"https://192.168.77.50:8421"},
		Disabled:  true,
		Card: &kongproto.NodeCard{
			Version: kongproto.NodeCardVersion,
			HostID:  "hid-nas",
			Label:   "Office NAS",
			WOLTargets: []kongproto.WOLTarget{
				{MAC: "11:22:33:44:55:66", Broadcast: "192.168.77.255", Interface: "en0"},
				{MAC: "11:22:33:44:55:66", Broadcast: "255.255.255.255", Interface: "en0"},
			},
		},
	}, false); err != nil {
		t.Fatal(err)
	}

	type sentRecord struct {
		addr string
		pkt  []byte
	}
	var mu sync.Mutex
	var sent []sentRecord
	wm := srv.wolState()
	wm.mu.Lock()
	wm.localTargets = func() []kongproto.WOLTarget {
		return []kongproto.WOLTarget{
			{MAC: "aa:bb:cc:dd:ee:00", Broadcast: "192.168.77.255", Interface: "en0"},
		}
	}
	wm.sendPacket = func(_ context.Context, addr string, p []byte) error {
		mu.Lock()
		sent = append(sent, sentRecord{addr: addr, pkt: append([]byte(nil), p...)})
		mu.Unlock()
		return nil
	}
	wm.mu.Unlock()

	rawOut, apiErr := srv.meshWOLWake(context.Background(), localP, json.RawMessage(`{"node_id":"Office NAS"}`))
	if apiErr != nil {
		t.Fatalf("meshWOLWake by label failed: %v", apiErr)
	}
	out := rawOut.(meshWOLWakeResult)
	if !out.OK || out.PacketsSent != 2 || out.RelayedVia != "" {
		t.Fatalf("unexpected local WOL result: %+v", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 2 {
		t.Fatalf("expected 2 UDP broadcasts (directed + 255.255.255.255), got %d", len(sent))
	}
	addrs := map[string]bool{}
	for _, rec := range sent {
		addrs[rec.addr] = true
		if !bytes.Equal(rec.pkt, pkt) {
			t.Fatalf("sent packet does not match 102-byte magic packet")
		}
	}
	if !addrs["192.168.77.255:9"] || !addrs["255.255.255.255:9"] {
		t.Fatalf("expected 192.168.77.255:9 and 255.255.255.255:9, got %+v", addrs)
	}
}

func TestWOLPeerHubRelayAndInfiniteHopPrevention(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Ingress srvA is on subnet 10.10.0.0/24; peer srvB is on subnet 192.168.50.0/24.
	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{DirectListenAddr: "127.0.0.1:0"})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{DirectListenAddr: "127.0.0.1:0"})

	srvB.mu.Lock()
	stB := srvB.statusLocked(nil)
	srvB.mu.Unlock()
	lanB := stB.Network.LANAddresses[0]

	connectUnix := func(dir string) *kongrpc.Client {
		sock := filepath.Join(dir, "s.sock")
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config:   daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: "unix://" + sock},
			Endpoint: "unix://" + sock,
		})
		if err != nil {
			t.Fatalf("connect unix %s: %v", dir, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	unixA := connectUnix(dirA)
	unixB := connectUnix(dirB)

	tokBforA, _, err := unixB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := unixA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:             "host:peer-b",
			Label:          "LAN Helper B",
			Endpoints:      []string{lanB},
			TLSFingerprint: stB.Network.TLSFingerprint,
			Token:          tokBforA,
		},
	}); err != nil {
		t.Fatalf("hosts.put B on A: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, unixA, "host:peer-b")

	// Inject subnet 10.10.0.0/24 on A and 192.168.50.0/24 on B (and on B's peer card in A).
	wmA := srvA.wolState()
	wmA.mu.Lock()
	wmA.localTargets = func() []kongproto.WOLTarget {
		return []kongproto.WOLTarget{{MAC: "aa:00:00:00:00:01", Broadcast: "10.10.0.255", Interface: "en0"}}
	}
	wmA.sendPacket = func(context.Context, string, []byte) error {
		t.Fatal("srvA should not broadcast locally for a different subnet")
		return nil
	}
	wmA.mu.Unlock()

	var muB sync.Mutex
	var sentB []string
	wmB := srvB.wolState()
	wmB.mu.Lock()
	wmB.localTargets = func() []kongproto.WOLTarget {
		return []kongproto.WOLTarget{{MAC: "bb:00:00:00:00:02", Broadcast: "192.168.50.255", Interface: "en0"}}
	}
	wmB.sendPacket = func(_ context.Context, addr string, p []byte) error {
		if len(p) != 102 {
			t.Fatalf("unexpected packet len %d", len(p))
		}
		muB.Lock()
		sentB = append(sentB, addr)
		muB.Unlock()
		return nil
	}
	wmB.mu.Unlock()

	// Update peer-b's cached NodeCard on srvA so A knows B sits on 192.168.50.255.
	srvA.transports.peerHub.mu.RLock()
	peerB := srvA.transports.peerHub.peers["host:peer-b"]
	srvA.transports.peerHub.mu.RUnlock()
	if peerB == nil {
		t.Fatal("missing peer-b in peerHub")
	}
	peerB.mu.Lock()
	if peerB.caps.card == nil {
		peerB.caps.card = &kongproto.NodeCard{HostID: stB.HostID, Label: "LAN Helper B"}
	}
	peerB.caps.card.WOLTargets = []kongproto.WOLTarget{
		{MAC: "bb:00:00:00:00:02", Broadcast: "192.168.50.255", Interface: "en0"},
	}
	peerB.mu.Unlock()

	// Store sleeping target node T on srvA (also on 192.168.50.255).
	if _, _, _, err := srvA.transports.hosts.put(kongproto.HostRecord{
		ID:        "host:target-t",
		HostID:    "hid-target-t",
		Label:     "Sleeping Mac",
		Endpoints: []string{"https://192.168.50.99:8421"},
		Disabled:  true,
		Card: &kongproto.NodeCard{
			Version: kongproto.NodeCardVersion,
			HostID:  "hid-target-t",
			Label:   "Sleeping Mac",
			WOLTargets: []kongproto.WOLTarget{
				{MAC: "cc:dd:ee:ff:00:11", Broadcast: "192.168.50.255", Interface: "en0"},
			},
		},
	}, false); err != nil {
		t.Fatal(err)
	}

	// Calling mesh.wol.wake on A must relay via PeerHub to B.
	var res meshWOLWakeResult
	if _, err := unixA.Call(ctx, "mesh.wol.wake", map[string]any{"node_id": "host:target-t"}, &res); err != nil {
		t.Fatalf("relayed mesh.wol.wake failed: %v", err)
	}
	if !res.OK || res.RelayedVia != "host:peer-b" || res.PacketsSent != 2 {
		t.Fatalf("unexpected relayed result: %+v", res)
	}
	muB.Lock()
	gotSentB := append([]string(nil), sentB...)
	muB.Unlock()
	if len(gotSentB) != 2 {
		t.Fatalf("expected helper B to send 2 packets, got %v", gotSentB)
	}

	// Relay=true must NEVER relay again (prevents infinite hops!).
	uid := os.Getuid()
	localP := kongproto.Principal{Kind: kongproto.PrincipalKindLocal, Transport: "unix", UID: &uid}
	if _, apiErr := srvA.meshWOLWake(ctx, localP, json.RawMessage(`{"node_id":"host:target-t","relay":true}`)); apiErr == nil || apiErr.Code != kongproto.ErrCodeClientUnavailable {
		t.Fatalf("expected client_unavailable when relay=true has no local subnet match, got %v", apiErr)
	}
}

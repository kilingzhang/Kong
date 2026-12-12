//go:build !ios && !android

package kongd

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestPeerPresenceGracefulStopSleepRestartAndInboundWake(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	zone := newInMemoryMeshZone()
	clientA := zone.client("apple-acct-presence")
	clientB := zone.client("apple-acct-presence")

	dirA := t.TempDir()
	dirB := t.TempDir()

	startB := func() (*Server, context.CancelFunc, <-chan error) {
		srvB, err := NewServer(daemonctl.Config{
			StateDir:                dirB,
			IrohP2PEnabled:          true,
			IrohDisableDefaultRelay: true,
			IrohDisableDiscovery:    true,
			ExtraListeners:          []string{"tcp://127.0.0.1:0"},
		}, nil)
		if err != nil {
			t.Fatalf("NewServer B: %v", err)
		}
		srvB.meshSync.meshBackend = clientB
		srvB.mu.Lock()
		srvB.settings.Hostname = "macbook-presence"
		srvB.mu.Unlock()

		bCtx, stopB := context.WithCancel(ctx)
		doneB := make(chan error, 1)
		go func() { doneB <- srvB.Run(bCtx) }()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if st, sErr := daemonctl.Status(ctx, srvB.cfg); sErr == nil && st.Running {
				return srvB, stopB, doneB
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatal("server B did not start in time")
		return nil, nil, nil
	}

	srvA, err := NewServer(daemonctl.Config{
		StateDir:                dirA,
		IrohP2PEnabled:          true,
		IrohDisableDefaultRelay: true,
		IrohDisableDiscovery:    true,
		ExtraListeners:          []string{"tcp://127.0.0.1:0"},
	}, nil)
	if err != nil {
		t.Fatalf("NewServer A: %v", err)
	}
	srvA.meshSync.meshBackend = clientA
	srvA.mu.Lock()
	srvA.settings.Hostname = "studio-presence"
	srvA.mu.Unlock()

	aCtx, stopA := context.WithCancel(ctx)
	doneA := make(chan error, 1)
	go func() { doneA <- srvA.Run(aCtx) }()
	defer func() {
		stopA()
		<-doneA
	}()

	srvB, stopB, doneB := startB()
	defer func() {
		if stopB != nil {
			stopB()
			<-doneB
		}
	}()

	aDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(aDeadline) {
		if st, sErr := daemonctl.Status(ctx, srvA.cfg); sErr == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	cliA, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dirA,
			SocketPath: srvA.cfg.SocketPath,
			Endpoint:   "unix://" + srvA.cfg.SocketPath,
		},
	})
	if err != nil {
		t.Fatalf("connect local A: %v", err)
	}
	defer cliA.Close(context.Background())

	if _, _, err := srvB.agent.AddProject("ProjPresence", t.TempDir()); err != nil {
		t.Fatalf("add project B: %v", err)
	}

	// waitPeer waits for peer B's summary; anyOnline skips the online check.
	waitPeer := func(anyOnline, wantOnline bool, wantState kongproto.NodePresenceState, wantDormant bool) kongrpc.MeshNodeSummary {
		t.Helper()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			var out kongrpc.MeshNodesListOutput
			if err := cliA.Call(ctx, "mesh.nodes.list", nil, &out); err == nil {
				for _, n := range out.Nodes {
					if n.HostID == srvB.hostID &&
						(anyOnline || n.Online == wantOnline) &&
						n.PresenceState == wantState &&
						n.Dormant == wantDormant {
						return n
					}
				}
			}
			time.Sleep(30 * time.Millisecond)
		}
		var out kongrpc.MeshNodesListOutput
		_ = cliA.Call(ctx, "mesh.nodes.list", nil, &out)
		t.Fatalf("timed out waiting for peer B online=%v state=%q dormant=%v in %+v", wantOnline, wantState, wantDormant, out.Nodes)
		return kongrpc.MeshNodeSummary{}
	}
	waitSummary := func(wantOnline bool, wantState kongproto.NodePresenceState, wantDormant bool) kongrpc.MeshNodeSummary {
		t.Helper()
		return waitPeer(false, wantOnline, wantState, wantDormant)
	}

	// 1. Both servers auto-mesh over iCloud and report online presence. B
	// publishes its project index only after the link is up, so wait for A to
	// cache it before shutting B down; otherwise the retained-projects check
	// below races the index sync instead of testing the cache.
	online := waitSummary(true, kongproto.NodePresenceOnline, false)
	indexDeadline := time.Now().Add(6 * time.Second)
	for len(online.AgentIndex.Projects) == 0 && time.Now().Before(indexDeadline) {
		time.Sleep(30 * time.Millisecond)
		online = waitSummary(true, kongproto.NodePresenceOnline, false)
	}
	if len(online.AgentIndex.Projects) == 0 {
		t.Fatal("peer B project index did not reach A before shutdown")
	}

	// 2. Host sleep marks peer B sleeping + dormant at once, then wake restores
	// online. The link itself stays up until the machine's network goes; the
	// sleeping side closing it first is the going_away notice.
	srvB.SetPowerSleeping(true)
	waitPeer(true, false, kongproto.NodePresenceSleeping, true)
	srvB.SetPowerSleeping(false)
	waitSummary(true, kongproto.NodePresenceOnline, false)

	// 3. Clean Shutdown publishes stopped NodeCard to CloudKit and stops A from probing, preserving cached projects.
	srvB.Shutdown()
	<-doneB
	stopB = nil

	stoppedSummary := waitSummary(false, kongproto.NodePresenceStopped, true)
	if stoppedSummary.LastError != "" {
		t.Fatalf("expected clean stopped host to clear scary LastError, got %q", stoppedSummary.LastError)
	}
	if len(stoppedSummary.AgentIndex.Projects) == 0 {
		t.Fatal("expected offline stopped peer to retain cached projects")
	}
	zone.mu.Lock()
	cloudB := zone.byScope["apple-acct-presence"][srvB.hostID]
	zone.mu.Unlock()
	if !strings.Contains(cloudB.NodeCardJSON, `"state":"stopped"`) {
		t.Fatalf("expected stopped state published to CloudKit on shutdown, got %s", cloudB.NodeCardJSON)
	}

	// 4. Restarting B from disk brings it back: B links to A again.
	srvB, stopB, doneB = startB()
	waitSummary(true, kongproto.NodePresenceOnline, false)

	// 5. ShutdownWithReason(StopReasonRestarting) transitions A to restarting (non-dormant) until B recovers.
	srvB.ShutdownWithReason(kongproto.StopReasonRestarting)
	<-doneB
	stopB = nil
	waitSummary(false, kongproto.NodePresenceRestarting, false)
	srvB, stopB, doneB = startB()
	waitSummary(true, kongproto.NodePresenceOnline, false)
}

func TestMDNSGoodbyeSetsZeroTTL(t *testing.T) {
	pkt, err := buildMDNSGoodbye(MDNSAdvertisement{
		HostID: "hostid:goodbye-1",
		Label:  "Studio",
		Port:   8421,
	}, []net.IP{net.IPv4(192, 168, 1, 10)})
	if err != nil {
		t.Fatalf("buildMDNSGoodbye: %v", err)
	}
	var p dnsmessage.Parser
	if _, err := p.Start(pkt); err != nil {
		t.Fatalf("Parser.Start: %v", err)
	}
	_ = p.SkipAllQuestions()
	for {
		hdr, err := p.AnswerHeader()
		if err == dnsmessage.ErrSectionDone {
			break
		}
		if err != nil {
			t.Fatalf("AnswerHeader: %v", err)
		}
		if hdr.TTL != 0 {
			t.Fatalf("expected goodbye answer TTL=0, got %d", hdr.TTL)
		}
		_ = p.SkipAnswer()
	}
	_ = p.SkipAllAuthorities()
	for {
		hdr, err := p.AdditionalHeader()
		if err == dnsmessage.ErrSectionDone {
			break
		}
		if err != nil {
			t.Fatalf("AdditionalHeader: %v", err)
		}
		if hdr.TTL != 0 {
			t.Fatalf("expected goodbye additional TTL=0, got %d", hdr.TTL)
		}
		_ = p.SkipAdditional()
	}
}

func TestNonICloudPeerStaleHeartbeatProbesOnColdStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srvA, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	srvB, _, cardB := startLinkedTestServer(t, daemonctl.Config{})

	connectLocal := func(srv *Server) *kongrpc.Client {
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config: daemonctl.Config{
				StateDir:   srv.cfg.StateDir,
				SocketPath: srv.cfg.SocketPath,
				Endpoint:   "unix://" + srv.cfg.SocketPath,
			},
		})
		if err != nil {
			t.Fatalf("connect local %s: %v", srv.cfg.StateDir, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	cliA := connectLocal(srvA)
	cliB := connectLocal(srvB)

	tokB, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}

	staleTS := time.Now().Add(-30 * time.Minute).UnixMilli()
	staleCard := kongproto.NodeCard{
		HostID:      srvB.hostID,
		Label:       "Paired Mac B",
		UpdatedAtMs: staleTS,
		Presence: kongproto.NodePresence{
			State:          kongproto.NodePresenceOnline,
			HeartbeatAtMs:  staleTS,
			StateChangedMs: staleTS,
		},
		Channels: kongproto.NodeChannelManifest{P2P: cardB.Channels.P2P},
	}.Normalized()
	if eff, _, _ := staleCard.EffectivePresence(time.Now()); !kongproto.IsDormantPresenceState(eff) {
		t.Fatalf("precondition failed: expected stale heartbeat to classify as dormant, got %q", eff)
	}

	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "paired-b",
			HostID:    srvB.hostID,
			Label:     "Paired Mac B",
			Source:    "paired",
			Endpoints: []string{deviceEndpoint(cardB)},
			Token:     tokB,
			Card:      &staleCard,
		},
	}); err != nil {
		t.Fatalf("hosts.put paired-b: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	connected := false
	for time.Now().Before(deadline) {
		var out kongrpc.MeshNodesListOutput
		if err := cliA.Call(ctx, "mesh.nodes.list", nil, &out); err == nil {
			for _, n := range out.Nodes {
				if n.HostID == srvB.hostID && n.Online && n.PresenceState == kongproto.NodePresenceOnline {
					connected = true
					break
				}
			}
		}
		if connected {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !connected {
		var out kongrpc.MeshNodesListOutput
		_ = cliA.Call(ctx, "mesh.nodes.list", nil, &out)
		t.Fatalf("expected non-iCloud stale-heartbeat peer to probe once and connect on cold start, got %+v", out.Nodes)
	}

	// An explicitly stopped non-iCloud peer shows as stopped and dormant; its
	// link keeps retrying on the registry schedule.
	stoppedKey := testDeviceKey(0x5c)
	stoppedTS := time.Now().UnixMilli()
	stoppedEP := kongproto.FormatIrohP2PEndpoint(stoppedKey)
	stoppedCard := kongproto.NodeCard{
		HostID:      "hostid:paired-stopped",
		Label:       "Stopped Mac C",
		UpdatedAtMs: stoppedTS,
		Presence: kongproto.NodePresence{
			State:          kongproto.NodePresenceStopped,
			StateChangedMs: stoppedTS,
		},
		Channels: kongproto.NodeChannelManifest{
			P2P: kongproto.P2PChannelInfo{EndpointID: stoppedKey},
		},
	}.Normalized()

	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "paired-stopped",
			HostID:    "hostid:paired-stopped",
			Label:     "Stopped Mac C",
			Source:    "paired",
			Endpoints: []string{stoppedEP},
			Token:     "tok-unused",
			Card:      &stoppedCard,
		},
	}); err != nil {
		t.Fatalf("hosts.put paired-stopped: %v", err)
	}

	var stoppedNode *kongrpc.MeshNodeSummary
	stopDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(stopDeadline) {
		var out kongrpc.MeshNodesListOutput
		if err := cliA.Call(ctx, "mesh.nodes.list", nil, &out); err == nil {
			for i := range out.Nodes {
				if out.Nodes[i].HostID == "hostid:paired-stopped" {
					nodeCopy := out.Nodes[i]
					stoppedNode = &nodeCopy
					break
				}
			}
		}
		if stoppedNode != nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if stoppedNode == nil || stoppedNode.Online || stoppedNode.PresenceState != kongproto.NodePresenceStopped || !stoppedNode.Dormant {
		t.Fatalf("expected stopped non-iCloud peer to remain offline dormant, got %+v", stoppedNode)
	}
}

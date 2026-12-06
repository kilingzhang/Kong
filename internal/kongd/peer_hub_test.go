//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"maps"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/applecloud"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestPeerHubSingleHopMeshRoutingSyncSecurityAndOfflineCache(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// Spin up 3 isolated servers: Ingress A connected directly to Peer B and Direct Child C.
	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvC, _, dirC := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})

	tcpA := findTCPListenerEndpoint(t, srvA)
	tcpB := findTCPListenerEndpoint(t, srvB)
	tcpC := findTCPListenerEndpoint(t, srvC)

	connectLocal := func(dir string, onEvent func(kongrpc.SequencedEvent)) *kongrpc.Client {
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config: daemonctl.Config{
				StateDir:   dir,
				SocketPath: filepath.Join(dir, "s.sock"),
				Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
			},
			OnEvent: onEvent,
		})
		if err != nil {
			t.Fatalf("connect local %s: %v", dir, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}

	eventsA := make(chan kongrpc.SequencedEvent, 64)
	cliA := connectLocal(dirA, func(ev kongrpc.SequencedEvent) {
		select {
		case eventsA <- ev:
		default:
		}
	})
	cliB := connectLocal(dirB, nil)
	cliC := connectLocal(dirC, nil)

	tokBforA, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}
	tokCforA, _, err := cliC.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on C: %v", err)
	}
	tokMobileA, _, err := cliA.MintPairedClient(ctx, "iPhone Edge Client")
	if err != nil {
		t.Fatalf("mint mobile token on A: %v", err)
	}

	projBDir := t.TempDir()
	projCDir := t.TempDir()
	if _, _, err := srvB.agent.AddProject("ProjB", projBDir); err != nil {
		t.Fatalf("add project on B: %v", err)
	}
	if _, _, err := srvC.agent.AddProject("ProjC", projCDir); err != nil {
		t.Fatalf("add project on C: %v", err)
	}

	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "host:node-b",
			Label:     "Mac B",
			Endpoints: []string{tcpB},
			Token:     tokBforA,
		},
	}); err != nil {
		t.Fatalf("A hosts.put B: %v", err)
	}
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "host:node-c",
			Label:     "Linux C",
			Endpoints: []string{tcpC},
			Token:     tokCforA,
		},
	}); err != nil {
		t.Fatalf("A hosts.put C: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, "host:node-b")
	waitForMeshNodeOnline(t, ctx, cliA, "host:node-c")

	// 1. Single-client full mesh visibility: mobile client connects ONLY to A and sees A, B, and C.
	mobileCli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: t.TempDir()},
		Endpoint:    tcpA,
		BearerToken: tokMobileA,
		ClientLabel: "iPhone",
		ClientKind:  "app",
	})
	if err != nil {
		t.Fatalf("mobile connect to A: %v", err)
	}
	defer mobileCli.Close(context.Background())

	var boot kongrpc.BootstrapOutput
	if _, err := mobileCli.Call(ctx, "server.bootstrap", kongrpc.BootstrapInput{}, &boot); err != nil {
		t.Fatalf("mobile bootstrap: %v", err)
	}
	nodeMap := make(map[string]kongrpc.MeshNodeSummary, len(boot.MeshNodes))
	for _, n := range boot.MeshNodes {
		nodeMap[n.ID] = n
	}
	if !nodeMap["self"].Online || !nodeMap["host:node-b"].Online || !nodeMap["host:node-c"].Online {
		t.Fatalf("expected all 3 nodes online via A bootstrap, got: %+v", boot.MeshNodes)
	}
	if len(nodeMap["host:node-b"].AgentIndex.Projects) == 0 || len(nodeMap["host:node-c"].AgentIndex.Projects) == 0 {
		t.Fatalf("expected aggregated projects from B and C, got B=%d C=%d",
			len(nodeMap["host:node-b"].AgentIndex.Projects), len(nodeMap["host:node-c"].AgentIndex.Projects))
	}

	// 2. Single-hop cross-node RPC routing (to B and C via A) + live node-attributed event fan-out.
	var putOutB DraftPutOutput
	if _, err := mobileCli.CallNode(ctx, "host:node-b", "draft.put", DraftPutInput{
		Draft: agentproto.ComposerDraft{Key: "sess:on-b", SessionID: "on-b", Draft: "typed on iphone for B"},
	}, &putOutB); err != nil {
		t.Fatalf("1-hop draft.put to B: %v", err)
	}
	if d, ok := srvB.agent.GetDraft("sess:on-b"); !ok || d.Draft != "typed on iphone for B" {
		t.Fatalf("B did not persist routed draft: ok=%v d=%+v", ok, d)
	}
	waitForNodeEvent(t, eventsA, "host:node-b", "draft_changed")

	var putOutC DraftPutOutput
	if _, err := mobileCli.CallNode(ctx, "host:node-c", "draft.put", DraftPutInput{
		Draft: agentproto.ComposerDraft{Key: "sess:on-c", SessionID: "on-c", Draft: "1-hop draft to linux C"},
	}, &putOutC); err != nil {
		t.Fatalf("1-hop draft.put to C: %v", err)
	}
	if d, ok := srvC.agent.GetDraft("sess:on-c"); !ok || d.Draft != "1-hop draft to linux C" {
		t.Fatalf("C did not persist routed draft: ok=%v d=%+v", ok, d)
	}

	// 3. MeshProfile auto-sync (A -> B & C) while NodeConfig stays strictly node-isolated.
	profA := srvA.MeshProfileSnapshot()
	profA.Interface.Scheme = 2
	profA.Interface.FontSize = 18
	if _, err := cliA.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: profA}, nil); err != nil {
		t.Fatalf("config.mesh.set on A: %v", err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if srvB.MeshProfileSnapshot().Interface.FontSize == 18 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if got := srvB.MeshProfileSnapshot().Interface.FontSize; got != 18 {
		t.Fatalf("MeshProfile did not replicate from A to B: B.FontSize=%v, want 18", got)
	}

	// Update NodeConfig on A -> must NOT touch NodeConfig on B.
	nodeA := srvA.RedactedNodeConfig()
	nodeA.OnboardingCompleted = true
	nodeA.Integrations.CodexBinaryPath = "/only/on/node-a/codex"
	if _, err := cliA.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: nodeA}, nil); err != nil {
		t.Fatalf("config.node.set on A: %v", err)
	}
	if got := srvB.RedactedNodeConfig().Integrations.CodexBinaryPath; got != "" {
		t.Fatalf("NodeConfig leaked from A to B: %q", got)
	}
	if srvB.RedactedNodeConfig().OnboardingCompleted {
		t.Fatalf("NodeConfig.OnboardingCompleted leaked from A to B")
	}

	// Updating MeshProfile on B and replicating back to A must NOT clear A's NodeConfig.OnboardingCompleted.
	profB := srvB.MeshProfileSnapshot()
	profB.Interface.FontSize = 16
	if _, err := cliB.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: profB}, nil); err != nil {
		t.Fatalf("config.mesh.set on B: %v", err)
	}
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if srvA.MeshProfileSnapshot().Interface.FontSize == 16 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if got := srvA.MeshProfileSnapshot().Interface.FontSize; got != 16 {
		t.Fatalf("MeshProfile did not replicate from B to A: A.FontSize=%v, want 16", got)
	}
	if !srvA.RedactedNodeConfig().OnboardingCompleted {
		t.Fatalf("MeshProfile sync from B cleared A's local NodeConfig.OnboardingCompleted")
	}

	// 4. Cross-hop two-tier security invariant: neither external client nor local owner on A can call server.stop on B!
	_, _, stopErr := mobileCli.CallNodeRaw(ctx, "host:node-b", "server.stop", map[string]any{"force": true})
	var apiErr *kongproto.APIError
	if !errors.As(stopErr, &apiErr) || apiErr.Status != 403 {
		t.Fatalf("expected 403 refused for cross-hop server.stop on B from mobile, got %v", stopErr)
	}
	_, _, localOwnerForwardStopErr := cliA.CallNodeRaw(ctx, "host:node-b", "server.stop", map[string]any{"force": true})
	if !errors.As(localOwnerForwardStopErr, &apiErr) || apiErr.Status != 403 {
		t.Fatalf("expected 403 refused for cross-hop server.stop on B from A local owner, got %v", localOwnerForwardStopErr)
	}

	// 5. Single-hop Forwarded guard rejects any request that already carries Forwarded=true!
	_, _, loopErr := cliA.CallNodeForwarded(ctx, "host:node-b", "server.status", nil)
	if !errors.As(loopErr, &apiErr) || apiErr.Status != 400 {
		t.Fatalf("expected 400 bad_request when re-forwarding already-forwarded request, got %v", loopErr)
	}

	// 6. Offline cached index preservation: shutting down B keeps B's cached projects readable in A's mesh.nodes.list.
	srvB.Shutdown()
	deadline = time.Now().Add(5 * time.Second)
	var cachedNodeB kongrpc.MeshNodeSummary
	for time.Now().Before(deadline) {
		var list kongrpc.MeshNodesListOutput
		if _, err := cliA.Call(ctx, "mesh.nodes.list", nil, &list); err == nil {
			for _, n := range list.Nodes {
				if n.ID == "host:node-b" {
					cachedNodeB = n
				}
			}
			if !cachedNodeB.Online {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	if cachedNodeB.Online {
		t.Fatalf("expected node-b marked offline after shutdown")
	}
	if len(cachedNodeB.AgentIndex.Projects) == 0 {
		t.Fatalf("expected offline node-b to preserve last-known cached projects, got empty index")
	}
}

func waitForMeshNodeOnline(t *testing.T, ctx context.Context, cli *kongrpc.Client, nodeID string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		var list kongrpc.MeshNodesListOutput
		if _, err := cli.Call(ctx, "mesh.nodes.list", nil, &list); err == nil {
			for _, n := range list.Nodes {
				if n.ID == nodeID && n.Online {
					return
				}
			}
		}
		time.Sleep(35 * time.Millisecond)
	}
	var finalList kongrpc.MeshNodesListOutput
	_, _ = cli.Call(ctx, "mesh.nodes.list", nil, &finalList)
	raw, _ := json.Marshal(finalList)
	t.Fatalf("timed out waiting for mesh node %q online; nodes=%s", nodeID, string(raw))
}

func waitForNodeEvent(t *testing.T, ch <-chan kongrpc.SequencedEvent, wantNode, wantType string) kongrpc.SequencedEvent {
	t.Helper()
	deadline := time.After(4 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.NodeID == wantNode && ev.Type == wantType {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for event node=%q type=%q", wantNode, wantType)
		}
	}
}

func TestPeerHubForwardsRemoteAgentSessionEventsAndBatchReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpB := findTCPListenerEndpoint(t, srvB)

	eventsA := make(chan kongrpc.SequencedEvent, 64)
	cliA, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dirA,
			SocketPath: filepath.Join(dirA, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dirA, "s.sock"),
		},
		OnEvent: func(ev kongrpc.SequencedEvent) {
			select {
			case eventsA <- ev:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("connect A: %v", err)
	}
	t.Cleanup(func() { cliA.Close(context.Background()) })

	cliB, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dirB,
			SocketPath: filepath.Join(dirB, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dirB, "s.sock"),
		},
	})
	if err != nil {
		t.Fatalf("connect B: %v", err)
	}
	t.Cleanup(func() { cliB.Close(context.Background()) })

	tokBforA, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}
	projB, _, err := srvB.agent.AddProject("ProjB", t.TempDir())
	if err != nil {
		t.Fatalf("add project on B: %v", err)
	}
	sessB, _, err := srvB.agent.CreateSession(projB.ID, "Remote Live Session", "", "")
	if err != nil {
		t.Fatalf("create session on B: %v", err)
	}

	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "host:node-b",
			Label:     "Mac B",
			Endpoints: []string{tcpB},
			Token:     tokBforA,
		},
	}); err != nil {
		t.Fatalf("A hosts.put B: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, "host:node-b")

	// 1. Client on A attaches to B's session via the real RPC method agent.session.attach.
	if _, err := cliA.CallNode(ctx, "host:node-b", "agent.session.attach", map[string]any{
		"session_id": sessB.ID,
		"hydrate":    false,
	}, nil); err != nil {
		t.Fatalf("agent.session.attach over mesh: %v", err)
	}

	// 2. Live agent_session_event emitted on B must arrive at cliA attributed to host:node-b.
	srvB.emitAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sessB.ID,
		Seq:       1,
		Type:      "turn_started",
		TurnID:    "turn-live-1",
	})
	liveEv := waitForNodeEvent(t, eventsA, "host:node-b", "agent_session_event")
	var gotSE agentproto.SessionEvent
	if err := json.Unmarshal(liveEv.Data, &gotSE); err != nil {
		t.Fatalf("unmarshal forwarded agent_session_event: %v", err)
	}
	if gotSE.SessionID != sessB.ID || gotSE.TurnID != "turn-live-1" {
		t.Fatalf("unexpected forwarded session event: %+v", gotSE)
	}

	// 3. agent_session_events_batch (JSON array of SessionEvent) must also be forwarded cleanly.
	batchPayload, err := json.Marshal([]agentproto.SessionEvent{
		{SessionID: sessB.ID, Seq: 2, Type: "item_delta", TurnID: "turn-live-1", Delta: "hello"},
		{SessionID: sessB.ID, Seq: 3, Type: "turn_completed", TurnID: "turn-live-1"},
	})
	if err != nil {
		t.Fatalf("marshal batch: %v", err)
	}
	srvB.agentSubState.agentSubMu.RLock()
	for cc := range srvB.agentSubState.agentSubs[sessB.ID] {
		cc.enqueueEvent("agent_session_events_batch", batchPayload)
	}
	srvB.agentSubState.agentSubMu.RUnlock()
	batchEv := waitForNodeEvent(t, eventsA, "host:node-b", "agent_session_events_batch")
	var gotBatch []agentproto.SessionEvent
	if err := json.Unmarshal(batchEv.Data, &gotBatch); err != nil {
		t.Fatalf("unmarshal forwarded agent_session_events_batch: %v", err)
	}
	if len(gotBatch) != 2 || gotBatch[0].Delta != "hello" || gotBatch[1].Type != "turn_completed" {
		t.Fatalf("unexpected forwarded batch: %+v", gotBatch)
	}

	// 4. Detaching via agent.session.detach removes subscription so subsequent events stop forwarding.
	if _, err := cliA.CallNode(ctx, "host:node-b", "agent.session.detach", map[string]any{
		"session_id": sessB.ID,
	}, nil); err != nil {
		t.Fatalf("agent.session.detach over mesh: %v", err)
	}
	srvA.transports.peerHub.mu.RLock()
	remaining := len(srvA.transports.peerHub.remoteSubs[peerRemoteAttachKey{nodeID: "host:node-b", sessionID: sessB.ID}])
	srvA.transports.peerHub.mu.RUnlock()
	if remaining != 0 {
		t.Fatalf("expected 0 remaining remote subscribers after detach, got %d", remaining)
	}
}

func TestMeshProfileSyncsIrohRelaysAcrossPeersAndNodeConfig(t *testing.T) {
	// 1. MergeMeshProfiles preserves relays even when the other node has a higher unrelated revision.
	localEmpty := kongproto.DefaultMeshProfile()
	localEmpty.Revision = 9
	incomingWithRelays := kongproto.DefaultMeshProfile()
	incomingWithRelays.Revision = 2
	incomingWithRelays.Network = kongproto.MeshNetworkConfig{
		IrohRelays: []kongproto.CustomIrohRelay{
			{ID: "r1", Name: "Shenzhen", URL: "https://203.0.113.10:7842/", Enabled: true},
		},
		IrohDisableDefaultRelays: true,
		IrohRelaysUpdatedAtUnix:  1795552488,
	}
	merged, changed := kongrpc.MergeMeshProfiles(localEmpty, incomingWithRelays)
	if !changed || len(merged.Network.IrohRelays) != 1 || !merged.Network.IrohDisableDefaultRelays {
		t.Fatalf("expected MergeMeshProfiles to adopt non-empty relays, changed=%v network=%+v", changed, merged.Network)
	}

	// 2. Live 2-node replication: config.mesh.set on Node A replicates IrohRelays to Node B's MeshProfile & NodeConfig.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpB := findTCPListenerEndpoint(t, srvB)

	cliA, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: dirA, SocketPath: filepath.Join(dirA, "s.sock"), Endpoint: "unix://" + filepath.Join(dirA, "s.sock")},
	})
	if err != nil {
		t.Fatalf("connect A: %v", err)
	}
	t.Cleanup(func() { cliA.Close(context.Background()) })

	cliB, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: dirB, SocketPath: filepath.Join(dirB, "s.sock"), Endpoint: "unix://" + filepath.Join(dirB, "s.sock")},
	})
	if err != nil {
		t.Fatalf("connect B: %v", err)
	}
	t.Cleanup(func() { cliB.Close(context.Background()) })

	tokBforA, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{ID: "host:node-b", Label: "Mac B", Endpoints: []string{tcpB}, Token: tokBforA},
	}); err != nil {
		t.Fatalf("A hosts.put B: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, "host:node-b")

	prof := srvA.MeshProfileSnapshot()
	prof.Network = kongproto.MeshNetworkConfig{
		IrohRelays: []kongproto.CustomIrohRelay{
			{ID: "relay-sz", Name: "Shenzhen", URL: "https://203.0.113.10:7842/", Enabled: true},
			{ID: "relay-gz", Name: "Guangzhou", URL: "https://198.51.100.20:7842/", Enabled: true},
		},
		IrohDisableDefaultRelays: false,
		IrohRelaysUpdatedAtUnix:  1795559999,
	}
	if _, err := cliA.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: prof}, nil); err != nil {
		t.Fatalf("config.mesh.set on A: %v", err)
	}

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		ncB := srvB.RedactedNodeConfig()
		mpB := srvB.MeshProfileSnapshot()
		if len(mpB.Network.IrohRelays) == 2 && len(ncB.Network.IrohRelays) == 2 {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("expected Node B to sync 2 IrohRelays into MeshProfile and NodeConfig, got mp=%+v nc=%+v",
		srvB.MeshProfileSnapshot().Network, srvB.RedactedNodeConfig().Network.IrohRelays)
}

func TestPeerHubPrunesSelfHostRecordsAndExposesEndpoints(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpA := findTCPListenerEndpoint(t, srvA)
	tcpB := findTCPListenerEndpoint(t, srvB)

	cliA, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: dirA, SocketPath: filepath.Join(dirA, "s.sock"), Endpoint: "unix://" + filepath.Join(dirA, "s.sock")},
	})
	if err != nil {
		t.Fatalf("connect A: %v", err)
	}
	t.Cleanup(func() { cliA.Close(context.Background()) })

	cliB, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: dirB, SocketPath: filepath.Join(dirB, "s.sock"), Endpoint: "unix://" + filepath.Join(dirB, "s.sock")},
	})
	if err != nil {
		t.Fatalf("connect B: %v", err)
	}
	t.Cleanup(func() { cliB.Close(context.Background()) })

	// 1. hosts.put must refuse saving the server's own HostID.
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{ID: "host:self-explicit", HostID: srvA.hostID, Label: "self-explicit", Endpoints: []string{tcpA}},
	}); err == nil {
		t.Fatalf("expected hosts.put with own HostID %q to fail", srvA.hostID)
	}

	// 2. Seed a stale self-loop record (wrong/old HostID pointing back at srvA's TCP listener)
	//    plus a real peer record for srvB.
	tokAforSelf, _, err := cliA.MintPairedClient(ctx, "Stale Self")
	if err != nil {
		t.Fatalf("mint self token on A: %v", err)
	}
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{ID: "host:stale-self", HostID: "hostid:stale-old-id", Label: "dev-remote", Endpoints: []string{tcpA}, Token: tokAforSelf},
	}); err != nil {
		t.Fatalf("seed stale self record on A: %v", err)
	}
	tokBforA, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{ID: "host:node-b", Label: "Mac B", Endpoints: []string{tcpB}, Token: tokBforA},
	}); err != nil {
		t.Fatalf("A hosts.put B: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, "host:node-b")

	// 3. Wait for PeerHub to detect the loopback self-record and prune it from hosts.json & MeshNodes.
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		var list kongrpc.MeshNodesListOutput
		if _, err := cliA.Call(ctx, "mesh.nodes.list", nil, &list); err == nil {
			var hostsOut kongproto.HostsListOutput
			if _, err := cliA.Call(ctx, "hosts.list", nil, &hostsOut); err == nil {
				hasStaleHost := false
				for _, h := range hostsOut.Hosts {
					if h.ID == "host:stale-self" {
						hasStaleHost = true
					}
				}
				if !hasStaleHost && len(list.Nodes) == 2 {
					var sawSelf, sawB bool
					for _, n := range list.Nodes {
						if n.IsIngress && n.IsLocalMachine && n.HostID == srvA.hostID {
							sawSelf = true
						}
						if n.ID == "host:node-b" && n.Online && len(n.Endpoints) == 1 && n.Endpoints[0] == tcpB {
							sawB = true
						}
					}
					if sawSelf && sawB {
						return
					}
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	var finalNodes kongrpc.MeshNodesListOutput
	_, _ = cliA.Call(ctx, "mesh.nodes.list", nil, &finalNodes)
	var finalHosts kongproto.HostsListOutput
	_, _ = cliA.Call(ctx, "hosts.list", nil, &finalHosts)
	t.Fatalf("expected stale self-loop record to be pruned; nodes=%+v hosts=%+v", finalNodes.Nodes, finalHosts.Hosts)
}

func TestPeerHubICloudAuthRefreshRaceAndManualRetry(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	zone := newInMemoryMeshZone()
	clientA := zone.client("apple-acct-retry")

	// Start Peer B on a loopback TCP listener requiring bearer auth.
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpB := findTCPListenerEndpoint(t, srvB)
	cliB, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: dirB, SocketPath: filepath.Join(dirB, "s.sock"), Endpoint: "unix://" + filepath.Join(dirB, "s.sock")},
	})
	if err != nil {
		t.Fatalf("connect B: %v", err)
	}
	t.Cleanup(func() { cliB.Close(context.Background()) })

	validTokB, tokSummaryB, err := cliB.MintPairedClient(ctx, "iCloud Mesh")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}

	// Publish Peer B's valid CloudKit record (carrying validTokB) in the zone.
	cardB := kongproto.NodeCard{
		Version:     kongproto.NodeCardVersion,
		HostID:      srvB.hostID,
		Label:       "Mac B",
		TLSFP:       "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		UpdatedAtMs: time.Now().UnixMilli(),
		Channels: kongproto.NodeChannelManifest{
			LAN: kongproto.LANChannelInfo{Enabled: true, Endpoints: []string{tcpB}},
		},
	}
	cardBJSON, err := json.Marshal(cardB)
	if err != nil {
		t.Fatalf("marshal cardB: %v", err)
	}
	if err := clientA.PutNodeCard(ctx, applecloud.CloudNodeEntry{
		HostID:       srvB.hostID,
		NodeCardJSON: string(cardBJSON),
		AccessToken:  validTokB,
		UpdatedAtMs:  cardB.UpdatedAtMs,
	}); err != nil {
		t.Fatalf("seed zone cardB: %v", err)
	}

	// Start Server A with a pre-seeded STALE iCloud token for Peer B before starting the registrar.
	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	cliA, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: dirA, SocketPath: filepath.Join(dirA, "s.sock"), Endpoint: "unix://" + filepath.Join(dirA, "s.sock")},
	})
	if err != nil {
		t.Fatalf("connect A: %v", err)
	}
	t.Cleanup(func() { cliA.Close(context.Background()) })

	// Attach registrar to A (without auto-watching yet) so OnRefreshAuth can invoke syncNow(ctx),
	// which triggers reconcileICloudPeers -> broadcastHostsChanged -> concurrent peerHub.Reconcile().
	srvA.mu.Lock()
	srvA.meshSync.meshBackend = clientA
	srvA.mu.Unlock()
	srvA.startMeshRegistrar(ctx)
	t.Cleanup(func() { srvA.stopMeshRegistrar() })

	// Overwrite A's peer record for B with a STALE token (and force auth_failed=false) so the
	// very next dial hits HTTP 401 -> OnRefreshAuth -> syncNow -> concurrent Reconcile().
	peerID := "host:peer-" + srvB.hostID[len("hostid:"):]
	staleCard := cardB
	staleCard.UpdatedAtMs = cardB.UpdatedAtMs - 1000
	if _, _, _, err := srvA.transports.hosts.put(kongproto.HostRecord{
		ID:              peerID,
		HostID:          srvB.hostID,
		Label:           "Mac B",
		Endpoints:       []string{tcpB},
		TLSFingerprint:  cardB.TLSFP,
		Token:           "stale-token-0000000000000000000000000000000000000000000000000000",
		Card:            &staleCard,
		Source:          "icloud",
		RegistryManaged: true,
	}, true); err != nil {
		t.Fatalf("seed stale iCloud peer on A: %v", err)
	}
	srvA.transports.peerHub.Reconcile()

	// 1. Auto-recovery: A must refresh from CloudKit via OnRefreshAuth despite concurrent Reconcile()
	//    and come online without latching AuthFailed.
	waitForMeshNodeOnline(t, ctx, cliA, peerID)

	// 2. Real 401 circuit-breaker latch + manual retry recovery:
	//    Revoke validTokB on B while CloudKit still holds validTokB so A genuinely disconnects,
	//    hits HTTP 401, refreshes CloudKit (no change), and latches auth_failed=true in kong.db.
	if _, err := srvB.transports.pairing.revoke(tokSummaryB.ID); err != nil {
		t.Fatalf("revoke token on B: %v", err)
	}
	srvB.disconnectPairedClient(tokSummaryB.ID)

	authLatchDeadline := time.Now().Add(8 * time.Second)
	latched := false
	for time.Now().Before(authLatchDeadline) {
		var list kongrpc.MeshNodesListOutput
		if _, err := cliA.Call(ctx, "mesh.nodes.list", nil, &list); err == nil {
			for _, n := range list.Nodes {
				if n.ID == peerID && !n.Online && n.AuthFailed {
					latched = true
					break
				}
			}
		}
		if latched {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !latched {
		t.Fatalf("expected peer %s to latch auth_failed=true after token revocation", peerID)
	}

	// Publish a brand-new valid token on B + CloudKit, then click manual Retry
	// (mesh.peers.reconcile with Retry: true) and verify A syncs CloudKit, clears auth_failed,
	// triggers reconnect, and brings B back online.
	validTokB2, _, err := cliB.MintPairedClient(ctx, "iCloud Mesh Rotated")
	if err != nil {
		t.Fatalf("mint second token on B: %v", err)
	}
	cardB.UpdatedAtMs = time.Now().UnixMilli() + 1000
	cardBJSON2, err := json.Marshal(cardB)
	if err != nil {
		t.Fatalf("marshal updated cardB: %v", err)
	}
	// Update zone directly (without waking registrar first) so manual Retry must perform syncNow + RetryPeer.
	zone.mu.Lock()
	zone.byScope["apple-acct-retry"][srvB.hostID] = applecloud.CloudNodeEntry{
		HostID:       srvB.hostID,
		NodeCardJSON: string(cardBJSON2),
		AccessToken:  validTokB2,
		UpdatedAtMs:  cardB.UpdatedAtMs,
	}
	zone.mu.Unlock()

	var recOut kongrpc.MeshNodesListOutput
	if _, err := cliA.Call(ctx, "mesh.peers.reconcile", kongrpc.MeshPeersReconcileInput{HostID: peerID, Retry: true}, &recOut); err != nil {
		t.Fatalf("mesh.peers.reconcile retry: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, peerID)

	var finalHosts kongproto.HostsListOutput
	if _, err := cliA.Call(ctx, "hosts.list", nil, &finalHosts); err != nil {
		t.Fatalf("hosts.list after retry: %v", err)
	}
	for _, h := range finalHosts.Hosts {
		if h.ID == peerID && h.AuthFailed {
			t.Fatalf("expected auth_failed to be cleared after manual retry, got %+v", h)
		}
	}

	// 3. Verify mesh_peer server.bootstrap omits transitive MeshNodes (even for older peers that don't set PeerOnly)
	//    so a peer never echoes other peers' megabyte-scale agent indexes back over WAN Tailscale/P2P.
	peerCli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: t.TempDir()},
		Endpoint:    tcpB,
		BearerToken: validTokB2,
		ClientLabel: "kongd-peer:test",
		ClientKind:  "mesh_peer",
	})
	if err != nil {
		t.Fatalf("connect mesh_peer to B: %v", err)
	}
	defer peerCli.Close(context.Background())

	var peerBoot kongrpc.BootstrapOutput
	if _, err := peerCli.Call(ctx, "server.bootstrap", kongrpc.BootstrapInput{}, &peerBoot); err != nil {
		t.Fatalf("mesh_peer server.bootstrap: %v", err)
	}
	if len(peerBoot.MeshNodes) != 0 || len(peerBoot.Hosts) != 0 || len(peerBoot.Plugins) != 0 {
		t.Fatalf("expected mesh_peer bootstrap to omit transitive MeshNodes/Hosts/Plugins, got nodes=%d hosts=%d plugins=%d",
			len(peerBoot.MeshNodes), len(peerBoot.Hosts), len(peerBoot.Plugins))
	}
	if peerBoot.ServerStatus.HostID != srvB.hostID || peerBoot.NodeConfig == nil {
		t.Fatalf("expected mesh_peer bootstrap to preserve ServerStatus and NodeConfig, got hostID=%q nodeCfg=%v",
			peerBoot.ServerStatus.HostID, peerBoot.NodeConfig)
	}

	// 4. Verify UI bootstrap omits duplicate self.AgentIndex while keeping peer AgentIndex,
	//    mesh_nodes_changed broadcasts stay status-only (no AgentIndex), and mesh_peer clients
	//    receive neither mesh_nodes_changed nor forwarded 2nd-hop (NodeID != "") events.
	if _, _, err := srvA.agent.AddProject("ProjSelfA", t.TempDir()); err != nil {
		t.Fatalf("add project on A: %v", err)
	}
	var uiBoot kongrpc.BootstrapOutput
	if _, err := cliA.Call(ctx, "server.bootstrap", kongrpc.BootstrapInput{}, &uiBoot); err != nil {
		t.Fatalf("UI bootstrap on A: %v", err)
	}
	if len(uiBoot.AgentIndex.Projects) == 0 {
		t.Fatalf("expected top-level uiBoot.AgentIndex.Projects populated")
	}
	if len(uiBoot.MeshNodes) == 0 || !uiBoot.MeshNodes[0].IsIngress || len(uiBoot.MeshNodes[0].AgentIndex.Projects) != 0 {
		t.Fatalf("expected IsIngress self summary in bootstrap MeshNodes to omit duplicate AgentIndex, got %+v", uiBoot.MeshNodes)
	}

	uiEvents := make(chan kongrpc.SequencedEvent, 32)
	uiSub, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dirA, SocketPath: filepath.Join(dirA, "s.sock"), Endpoint: "unix://" + filepath.Join(dirA, "s.sock")},
		ClientLabel: "Kong.app",
		ClientKind:  "app",
		OnEvent: func(ev kongrpc.SequencedEvent) {
			select {
			case uiEvents <- ev:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("connect UI subscriber to A: %v", err)
	}
	defer uiSub.Close(context.Background())

	tcpA := findTCPListenerEndpoint(t, srvA)
	tokAforPeer, _, err := cliA.MintPairedClient(ctx, "Peer Watcher")
	if err != nil {
		t.Fatalf("mint peer token on A: %v", err)
	}
	peerEvents := make(chan kongrpc.SequencedEvent, 32)
	peerSub, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: t.TempDir()},
		Endpoint:    tcpA,
		BearerToken: tokAforPeer,
		ClientLabel: "kongd-peer:watcher",
		ClientKind:  "mesh_peer",
		OnEvent: func(ev kongrpc.SequencedEvent) {
			select {
			case peerEvents <- ev:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("connect mesh_peer subscriber to A: %v", err)
	}
	defer peerSub.Close(context.Background())

	// Reset dirty-check cache and invoke broadcastMeshNodesChanged twice back-to-back:
	// uiSub should receive exactly 1 slim status-only mesh_nodes_changed (2nd call suppressed),
	// and peerSub should receive none (neither mesh_nodes_changed nor local-only hosts_changed/client_* nor 2nd-hop events).
	srvA.transports.peerHub.broadcast.reset()
	srvA.transports.peerHub.broadcastMeshNodesChanged()
	srvA.transports.peerHub.broadcastMeshNodesChanged()
	srvA.mu.Lock()
	srvA.broadcastAllLocked("hosts_changed", kongproto.HostsListOutput{Hash: "probe"})
	srvA.broadcastAllLocked("client_joined", map[string]any{"client_id": "probe-cli"})
	srvA.broadcastNodeEventRawLocked(peerID, "agent_index_delta", json.RawMessage(`{"revision":99}`))
	srvA.mu.Unlock()

	slimMeshCount := 0
	sawForwardedNodeEv := false
	evDeadline := time.After(2 * time.Second)
	for !(slimMeshCount > 0 && sawForwardedNodeEv) {
		select {
		case ev := <-uiEvents:
			if ev.Type == "mesh_nodes_changed" {
				var out kongrpc.MeshNodesListOutput
				if err := json.Unmarshal(ev.Data, &out); err != nil {
					t.Fatalf("unmarshal mesh_nodes_changed: %v", err)
				}
				for _, n := range out.Nodes {
					if len(n.AgentIndex.Projects) != 0 || len(n.AgentIndex.Sessions) != 0 || len(n.AgentIndex.ArchivedSessions) != 0 {
						t.Fatalf("expected status-only mesh_nodes_changed without AgentIndex, got node=%s idx=%+v", n.ID, n.AgentIndex)
					}
				}
				slimMeshCount++
			}
			if ev.NodeID == peerID && ev.Type == "agent_index_delta" {
				sawForwardedNodeEv = true
			}
		case <-evDeadline:
			t.Fatalf("timed out waiting for UI events: slimMeshCount=%d forwarded=%v", slimMeshCount, sawForwardedNodeEv)
		}
	}

	// Ensure duplicate mesh_nodes_changed was suppressed by dirty-check, and mesh_peer
	// received neither mesh_nodes_changed, local-only hosts_changed/client_*, nor 2nd-hop forwarded events.
	time.Sleep(150 * time.Millisecond)
	for {
		select {
		case ev := <-uiEvents:
			if ev.Type == "mesh_nodes_changed" {
				slimMeshCount++
			}
		default:
			goto checkMeshCount
		}
	}
checkMeshCount:
	if slimMeshCount != 1 {
		t.Fatalf("expected dirty-check to suppress duplicate mesh_nodes_changed, got count=%d", slimMeshCount)
	}
	for {
		select {
		case ev := <-peerEvents:
			if ev.Type == "mesh_nodes_changed" || ev.Type == "hosts_changed" || ev.Type == "client_joined" || ev.NodeID != "" {
				t.Fatalf("mesh_peer should not receive mesh_nodes_changed, local-only hosts/client events, or 2nd-hop events, got type=%s nodeID=%s", ev.Type, ev.NodeID)
			}
		default:
			goto checkConditionalBootstrapAndArchive
		}
	}

checkConditionalBootstrapAndArchive:
	// 5. Verify conditional server.bootstrap cache hit (KnownIndexRevision + KnownInstanceID)
	//    and on-demand archived session loading (OmitArchived + agent.index.archived.list,
	//    both locally on A and 1-hop routed to B).
	projArchB, _, err := srvB.agent.AddProject("ProjArchB", t.TempDir())
	if err != nil {
		t.Fatalf("add archive project on B: %v", err)
	}
	archSessB, _, err := srvB.agent.CreateSession(projArchB.ID, "Archived On B", "", "")
	if err != nil {
		t.Fatalf("create session on B: %v", err)
	}
	if _, err := srvB.agent.ArchiveSession(ctx, archSessB.ID); err != nil {
		t.Fatalf("archive session on B: %v", err)
	}

	// First OmitArchived bootstrap on A omits archived sessions and returns the current revision/instance.
	var omitBoot kongrpc.BootstrapOutput
	if _, err := cliA.Call(ctx, "server.bootstrap", kongrpc.BootstrapInput{OmitArchived: true}, &omitBoot); err != nil {
		t.Fatalf("OmitArchived bootstrap on A: %v", err)
	}
	if omitBoot.AgentIndexUnchanged {
		t.Fatalf("expected initial bootstrap to return full index (AgentIndexUnchanged=false)")
	}
	for _, n := range omitBoot.MeshNodes {
		if len(n.AgentIndex.ArchivedSessions) != 0 {
			t.Fatalf("expected OmitArchived bootstrap to omit peer ArchivedSessions, got %d on %s", len(n.AgentIndex.ArchivedSessions), n.ID)
		}
	}

	// Second bootstrap with matching KnownIndexRevision + KnownInstanceID skips AgentIndex (0 bytes).
	var cachedBoot kongrpc.BootstrapOutput
	if _, err := cliA.Call(ctx, "server.bootstrap", kongrpc.BootstrapInput{
		OmitArchived:       true,
		KnownIndexRevision: omitBoot.AgentIndex.Revision,
		KnownInstanceID:    omitBoot.ServerStatus.InstanceID,
	}, &cachedBoot); err != nil {
		t.Fatalf("cached bootstrap on A: %v", err)
	}
	if !cachedBoot.AgentIndexUnchanged || len(cachedBoot.AgentIndex.Projects) != 0 || len(cachedBoot.AgentIndex.Sessions) != 0 {
		t.Fatalf("expected conditional bootstrap cache hit with empty AgentIndex, got unchanged=%v projects=%d sessions=%d",
			cachedBoot.AgentIndexUnchanged, len(cachedBoot.AgentIndex.Projects), len(cachedBoot.AgentIndex.Sessions))
	}

	// Mismatched instance ID forces full index transfer even with same revision.
	var mismatchBoot kongrpc.BootstrapOutput
	if _, err := cliA.Call(ctx, "server.bootstrap", kongrpc.BootstrapInput{
		KnownIndexRevision: omitBoot.AgentIndex.Revision,
		KnownInstanceID:    "different-instance-id",
	}, &mismatchBoot); err != nil {
		t.Fatalf("mismatched instance bootstrap on A: %v", err)
	}
	if mismatchBoot.AgentIndexUnchanged || len(mismatchBoot.AgentIndex.Projects) == 0 {
		t.Fatalf("expected full index when KnownInstanceID mismatches, got unchanged=%v projects=%d",
			mismatchBoot.AgentIndexUnchanged, len(mismatchBoot.AgentIndex.Projects))
	}

	// On-demand agent.index.archived.list routed 1-hop to B returns the archived session.
	var archOut struct {
		Revision         uint64               `json:"revision"`
		ArchivedSessions []agentproto.Session `json:"archived_sessions"`
	}
	if _, err := cliA.CallNode(ctx, peerID, "agent.index.archived.list", nil, &archOut); err != nil {
		t.Fatalf("1-hop agent.index.archived.list to B: %v", err)
	}
	foundArch := false
	for _, s := range archOut.ArchivedSessions {
		if s.ID == archSessB.ID {
			foundArch = true
			break
		}
	}
	if !foundArch {
		t.Fatalf("expected on-demand agent.index.archived.list to return %s, got %+v", archSessB.ID, archOut.ArchivedSessions)
	}
}

func TestPeerHubForwardedMutationIndexStripping(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpB := findTCPListenerEndpoint(t, srvB)

	cliB, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dirB,
			SocketPath: filepath.Join(dirB, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dirB, "s.sock"),
		},
	})
	if err != nil {
		t.Fatalf("connect B: %v", err)
	}
	t.Cleanup(func() { cliB.Close(context.Background()) })

	tokBforA, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}

	sockA := filepath.Join(dirA, "s.sock")
	cliLegacyDelta, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dirA,
			SocketPath: sockA,
			Endpoint:   "unix://" + sockA,
		},
		AgentIndexDelta: true,
		Bootstrap:       kongrpc.ClientBootstrapOptions{OmitMutationIndex: false},
	})
	if err != nil {
		t.Fatalf("connect legacy-delta client to A: %v", err)
	}
	t.Cleanup(func() { cliLegacyDelta.Close(context.Background()) })

	const peerID = "host:node-b"
	if _, err := cliLegacyDelta.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        peerID,
			Label:     "Peer B",
			Endpoints: []string{tcpB},
			Token:     tokBforA,
		},
	}); err != nil {
		t.Fatalf("hosts.put B: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliLegacyDelta, peerID)

	peerDeltas := make(chan kongrpc.SequencedEvent, 16)
	cliSlimDelta, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dirA,
			SocketPath: sockA,
			Endpoint:   "unix://" + sockA,
		},
		AgentIndexDelta: true,
		Bootstrap:       kongrpc.ClientBootstrapOptions{OmitMutationIndex: true},
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.NodeID == peerID && ev.Type == "agent_index_delta" {
				select {
				case peerDeltas <- ev:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("connect slim-delta client to A: %v", err)
	}
	t.Cleanup(func() { cliSlimDelta.Close(context.Background()) })
	if !cliSlimDelta.SupportsFeature(kongproto.FeatureOmitMutationIndex) {
		t.Fatalf("expected server A welcome to advertise %q", kongproto.FeatureOmitMutationIndex)
	}

	// Forwarded mutation from a legacy delta client without FeatureOmitMutationIndex
	// must preserve "index" in the response from B.
	var legacyOut struct {
		Project agentproto.Project        `json:"project"`
		Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
	}
	if _, err := cliLegacyDelta.CallNode(ctx, peerID, "agent.project.add", map[string]any{
		"name":      "ForwardedLegacy",
		"root_path": t.TempDir(),
	}, &legacyOut); err != nil {
		t.Fatalf("forwarded agent.project.add (legacy): %v", err)
	}
	if legacyOut.Index == nil || legacyOut.Index.Revision == 0 || len(legacyOut.Index.Projects) == 0 {
		t.Fatalf("expected non-empty forwarded index for legacy delta caller, got %+v", legacyOut.Index)
	}

	// Forwarded mutation from an opt-in client (FeatureOmitMutationIndex) must omit "index"
	// from B's reply while A forwards B's incremental agent_index_delta event.
	var slimOut struct {
		Project agentproto.Project        `json:"project"`
		Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
	}
	if _, err := cliSlimDelta.CallNode(ctx, peerID, "agent.project.add", map[string]any{
		"name":      "ForwardedSlim",
		"root_path": t.TempDir(),
	}, &slimOut); err != nil {
		t.Fatalf("forwarded agent.project.add (slim): %v", err)
	}
	if slimOut.Index != nil {
		t.Fatalf("expected omitted index for opt-in forwarded mutation, got %+v", slimOut.Index)
	}
	_ = waitForNodeEvent(t, peerDeltas, peerID, "agent_index_delta")
	_ = srvA
}

func TestConfigMeshSetSidebarSessionGroupsTimestampAndPeerMerge(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpB := findTCPListenerEndpoint(t, srvB)

	cliA, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: dirA, SocketPath: filepath.Join(dirA, "s.sock"), Endpoint: "unix://" + filepath.Join(dirA, "s.sock")},
	})
	if err != nil {
		t.Fatalf("connect A: %v", err)
	}
	t.Cleanup(func() { cliA.Close(context.Background()) })

	cliB, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: dirB, SocketPath: filepath.Join(dirB, "s.sock"), Endpoint: "unix://" + filepath.Join(dirB, "s.sock")},
	})
	if err != nil {
		t.Fatalf("connect B: %v", err)
	}
	t.Cleanup(func() { cliB.Close(context.Background()) })

	tokBforA, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{ID: "host:node-b", Label: "Mac B", Endpoints: []string{tcpB}, Token: tokBforA},
	}); err != nil {
		t.Fatalf("A hosts.put B: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, "host:node-b")

	// 1. config.mesh.set changing SidebarSessionGroups stamps SidebarSessionGroupsUpdatedAtMs > 0.
	baseA := srvA.MeshProfileSnapshot()
	setGroups := baseA
	setGroups.Interface.SidebarSessionGroups = map[string]string{"sess-child": "sess-root"}
	var stamped kongproto.MeshProfile
	if _, err := cliA.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{
		Profile: setGroups,
		Base:    &baseA,
	}, &stamped); err != nil {
		t.Fatalf("config.mesh.set groups on A: %v", err)
	}
	if stamped.Interface.SidebarSessionGroupsUpdatedAtMs <= 0 {
		t.Fatalf("expected SidebarSessionGroupsUpdatedAtMs > 0, got %d", stamped.Interface.SidebarSessionGroupsUpdatedAtMs)
	}

	// 2. Unrelated config.mesh.set keeps SidebarSessionGroupsUpdatedAtMs unchanged.
	unrelated := stamped
	unrelated.Interface.FontSize = 18
	var afterUnrelated kongproto.MeshProfile
	if _, err := cliA.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{
		Profile: unrelated,
		Base:    &stamped,
	}, &afterUnrelated); err != nil {
		t.Fatalf("config.mesh.set unrelated on A: %v", err)
	}
	if afterUnrelated.Interface.SidebarSessionGroupsUpdatedAtMs != stamped.Interface.SidebarSessionGroupsUpdatedAtMs {
		t.Fatalf("unrelated update mutated SidebarSessionGroupsUpdatedAtMs: got %d, want %d",
			afterUnrelated.Interface.SidebarSessionGroupsUpdatedAtMs, stamped.Interface.SidebarSessionGroupsUpdatedAtMs)
	}

	// Wait for Peer B to receive the groups.
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if maps.Equal(srvB.MeshProfileSnapshot().Interface.SidebarSessionGroups, setGroups.Interface.SidebarSessionGroups) {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !maps.Equal(srvB.MeshProfileSnapshot().Interface.SidebarSessionGroups, setGroups.Interface.SidebarSessionGroups) {
		t.Fatalf("Peer B did not adopt SidebarSessionGroups: got %+v", srvB.MeshProfileSnapshot().Interface.SidebarSessionGroups)
	}

	// 3. Simulated legacy peer update (nil groups, ts=0, newer UpdatedAtUnixMs) does not wipe non-empty groups.
	legacyIncoming := kongproto.DefaultMeshProfile()
	legacyIncoming.Revision = afterUnrelated.Revision + 5
	legacyIncoming.UpdatedAtUnixMs = afterUnrelated.UpdatedAtUnixMs + 10000
	legacyIncoming.OriginHostID = "hostid:legacy-peer"
	legacyIncoming.Interface.FontSize = 16
	if _, _, err := srvA.MergeIncomingMeshProfile(legacyIncoming); err != nil {
		t.Fatalf("MergeIncomingMeshProfile legacyIncoming: %v", err)
	}
	if got := srvA.MeshProfileSnapshot().Interface.SidebarSessionGroups; !maps.Equal(got, setGroups.Interface.SidebarSessionGroups) {
		t.Fatalf("legacy peer update wiped SidebarSessionGroups: got %+v", got)
	}

	// 4. Clearing the last group via config.mesh.set advances SidebarSessionGroupsUpdatedAtMs and replicates to Peer B.
	curA := srvA.MeshProfileSnapshot()
	clearedReq := curA
	clearedReq.Interface.SidebarSessionGroups = nil
	var clearedRes kongproto.MeshProfile
	if _, err := cliA.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{
		Profile: clearedReq,
		Base:    &curA,
	}, &clearedRes); err != nil {
		t.Fatalf("config.mesh.set clear on A: %v", err)
	}
	if clearedRes.Interface.SidebarSessionGroupsUpdatedAtMs <= afterUnrelated.Interface.SidebarSessionGroupsUpdatedAtMs {
		t.Fatalf("expected clear to advance SidebarSessionGroupsUpdatedAtMs: got %d, prev %d",
			clearedRes.Interface.SidebarSessionGroupsUpdatedAtMs, afterUnrelated.Interface.SidebarSessionGroupsUpdatedAtMs)
	}
	if len(clearedRes.Interface.SidebarSessionGroups) != 0 {
		t.Fatalf("expected cleared groups on A, got %+v", clearedRes.Interface.SidebarSessionGroups)
	}

	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		mpB := srvB.MeshProfileSnapshot()
		if len(mpB.Interface.SidebarSessionGroups) == 0 && mpB.Interface.SidebarSessionGroupsUpdatedAtMs == clearedRes.Interface.SidebarSessionGroupsUpdatedAtMs {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	mpB := srvB.MeshProfileSnapshot()
	t.Fatalf("expected Peer B to replicate cleared SidebarSessionGroups, got groups=%+v ts=%d (want ts=%d)",
		mpB.Interface.SidebarSessionGroups, mpB.Interface.SidebarSessionGroupsUpdatedAtMs, clearedRes.Interface.SidebarSessionGroupsUpdatedAtMs)
}

func TestConfigMeshSetMultiHopPropagationTimestampsAndNodeAPIKey(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Chain topology A <-> B <-> C where A and C are NOT directly connected.
	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvC, _, dirC := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpB := findTCPListenerEndpoint(t, srvB)
	tcpC := findTCPListenerEndpoint(t, srvC)

	dialLocal := func(dir string) *kongrpc.Client {
		c, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config: daemonctl.Config{StateDir: dir, SocketPath: filepath.Join(dir, "s.sock"), Endpoint: "unix://" + filepath.Join(dir, "s.sock")},
		})
		if err != nil {
			t.Fatalf("connect %s: %v", dir, err)
		}
		t.Cleanup(func() { c.Close(context.Background()) })
		return c
	}
	cliA := dialLocal(dirA)
	cliB := dialLocal(dirB)
	cliC := dialLocal(dirC)

	tokB, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint B: %v", err)
	}
	tokC, _, err := cliC.MintPairedClient(ctx, "Server B")
	if err != nil {
		t.Fatalf("mint C: %v", err)
	}

	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{ID: "host:node-b", Label: "Mac B", Endpoints: []string{tcpB}, Token: tokB},
	}); err != nil {
		t.Fatalf("A hosts.put B: %v", err)
	}
	if _, err := cliB.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{ID: "host:node-c", Label: "Mac C", Endpoints: []string{tcpC}, Token: tokC},
	}); err != nil {
		t.Fatalf("B hosts.put C: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, "host:node-b")
	waitForMeshNodeOnline(t, ctx, cliB, "host:node-c")

	// Update a shared usage preference and a custom theme on A, verify C receives via B!
	baseA := srvA.MeshProfileSnapshot()
	req := baseA
	req.Usage.Metric = "cost"
	req.Themes.Custom = []kongproto.MeshCustomTheme{{ID: "custom-hop", Data: []byte(`{"id":"custom-hop","name":"Hop"}`)}}
	var res kongproto.MeshProfile
	if _, err := cliA.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: req, Base: &baseA}, &res); err != nil {
		t.Fatalf("config.mesh.set on A: %v", err)
	}
	if res.Usage.Metric != "cost" {
		t.Fatalf("expected usage metric applied, got %+v", res.Usage)
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		mpC := srvC.MeshProfileSnapshot()
		if mpC.Usage.Metric == "cost" && len(mpC.Themes.Custom) == 1 && mpC.Themes.Custom[0].ID == "custom-hop" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	mpC := srvC.MeshProfileSnapshot()
	if mpC.Usage.Metric != "cost" || len(mpC.Themes.Custom) != 1 || mpC.Themes.Custom[0].ID != "custom-hop" {
		t.Fatalf("multi-hop A->B->C did not propagate update to C: usage=%+v custom=%+v",
			mpC.Usage, mpC.Themes.Custom)
	}

	// Verify config.node.set with Config.Translation.APIKey and ClearAPIKey works cleanly.
	ncReq := srvA.RedactedNodeConfig()
	ncReq.Translation.APIKey = "sk-test-secret"
	ncReq.Translation.Enabled = true
	var ncOut kongproto.NodeConfig
	if _, err := cliA.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: ncReq}, &ncOut); err != nil {
		t.Fatalf("config.node.set APIKey: %v", err)
	}
	if !ncOut.Translation.HasAPIKey || ncOut.Translation.APIKey != "" || srvA.TranslationAPIKey() != "sk-test-secret" {
		t.Fatalf("unexpected Translation APIKey state after set: has=%v wire=%q store=%q",
			ncOut.Translation.HasAPIKey, ncOut.Translation.APIKey, srvA.TranslationAPIKey())
	}
	ncClear := ncOut
	ncClear.Translation.ClearAPIKey = true
	var ncCleared kongproto.NodeConfig
	if _, err := cliA.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: ncClear}, &ncCleared); err != nil {
		t.Fatalf("config.node.set ClearAPIKey: %v", err)
	}
	if ncCleared.Translation.HasAPIKey || srvA.TranslationAPIKey() != "" {
		t.Fatalf("expected Translation APIKey cleared: has=%v store=%q", ncCleared.Translation.HasAPIKey, srvA.TranslationAPIKey())
	}
}

func TestPeerHubRateLimitsSyncOnConnectAndLateBootstrap(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpA := findTCPListenerEndpoint(t, srvA)
	tcpB := findTCPListenerEndpoint(t, srvB)

	eventsA := make(chan kongrpc.SequencedEvent, 64)
	cliA, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dirA,
			SocketPath: filepath.Join(dirA, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dirA, "s.sock"),
		},
		OnEvent: func(ev kongrpc.SequencedEvent) {
			select {
			case eventsA <- ev:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("connect A: %v", err)
	}
	t.Cleanup(func() { cliA.Close(context.Background()) })

	cliB, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dirB,
			SocketPath: filepath.Join(dirB, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dirB, "s.sock"),
		},
	})
	if err != nil {
		t.Fatalf("connect B: %v", err)
	}
	t.Cleanup(func() { cliB.Close(context.Background()) })

	tokBforA, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint B token: %v", err)
	}
	tokLateA, _, err := cliA.MintPairedClient(ctx, "Late UI")
	if err != nil {
		t.Fatalf("mint A late UI token: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	futureReset := now.Add(5 * time.Minute).Format(time.RFC3339)
	limA := kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderClaude,
		AccountKey: "claude:alpha@example.com",
		Email:      "alpha@example.com",
		CheckedAt:  now.Format(time.RFC3339),
		Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 100, ResetsAt: futureReset}},
	}
	limB := kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderClaude,
		AccountKey: "claude:beta@example.com",
		Email:      "beta@example.com",
		CheckedAt:  now.Format(time.RFC3339),
		Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 100, ResetsAt: futureReset}},
	}
	srvA.agent.NotifyRateLimitsUpdated(limA)
	srvB.agent.NotifyRateLimitsUpdated(limB)

	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "host:node-b",
			Label:     "Mac B",
			Endpoints: []string{tcpB},
			Token:     tokBforA,
		},
	}); err != nil {
		t.Fatalf("A hosts.put B: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, "host:node-b")

	ev1 := waitForNodeEvent(t, eventsA, "host:node-b", "account_rate_limits_updated")
	var gotEv1 kongproto.ProviderAccountLimits
	if err := json.Unmarshal(ev1.Data, &gotEv1); err != nil || gotEv1.AccountKey != limB.AccountKey {
		t.Fatalf("unexpected initial connected peer rate limit event: err=%v got=%+v", err, gotEv1)
	}

	// Emit a newer update on B while online and verify it propagates and replaces the cached peer snapshot.
	laterReset := now.Add(10 * time.Minute).Format(time.RFC3339)
	limB2 := kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderClaude,
		AccountKey: "claude:beta@example.com",
		Email:      "beta@example.com",
		CheckedAt:  now.Add(1 * time.Minute).Format(time.RFC3339),
		Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 100, ResetsAt: laterReset}},
	}
	srvB.agent.NotifyRateLimitsUpdated(limB2)
	for {
		ev2 := waitForNodeEvent(t, eventsA, "host:node-b", "account_rate_limits_updated")
		var gotEv2 kongproto.ProviderAccountLimits
		if err := json.Unmarshal(ev2.Data, &gotEv2); err == nil && gotEv2.CheckedAt == limB2.CheckedAt {
			break
		}
	}

	// Late-connecting UI client should receive both A's AccountLimits and B's updated AccountLimits on bootstrap.
	lateCli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: t.TempDir()},
		Endpoint:    tcpA,
		BearerToken: tokLateA,
		ClientLabel: "Late Desktop",
		ClientKind:  "app",
	})
	if err != nil {
		t.Fatalf("connect late client to A: %v", err)
	}
	defer lateCli.Close(context.Background())

	var boot kongrpc.BootstrapOutput
	if _, err := lateCli.Call(ctx, "server.bootstrap", kongrpc.BootstrapInput{}, &boot); err != nil {
		t.Fatalf("late client bootstrap: %v", err)
	}
	if len(boot.AccountLimits) != 1 || boot.AccountLimits[0].AccountKey != limA.AccountKey {
		t.Fatalf("expected late bootstrap AccountLimits to contain A's cached limits, got %+v", boot.AccountLimits)
	}
	var foundNodeB bool
	for _, n := range boot.MeshNodes {
		if n.ID != "host:node-b" {
			continue
		}
		foundNodeB = true
		if len(n.AccountLimits) != 1 || n.AccountLimits[0].CheckedAt != limB2.CheckedAt || n.AccountLimits[0].Windows[0].ResetsAt != laterReset {
			t.Fatalf("expected late bootstrap MeshNode B AccountLimits=%+v, got %+v", limB2, n.AccountLimits)
		}
	}
	if !foundNodeB {
		t.Fatalf("expected host:node-b in late bootstrap MeshNodes: %+v", boot.MeshNodes)
	}
}

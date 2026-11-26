//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

func TestPeerHubSingleHopMeshRoutingSyncSecurityAndOfflineCache(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// Spin up 3 isolated servers: Ingress A connected directly to Peer B and Direct Child C.
	srvA, _, dirA := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvC, _, dirC := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})

	tcpA := findTCPListenerEndpoint(t, srvA)
	tcpB := findTCPListenerEndpoint(t, srvB)
	tcpC := findTCPListenerEndpoint(t, srvC)

	connectLocal := func(dir string, onEvent func(SequencedEvent)) *Client {
		cli, err := ConnectControl(ctx, ClientOptions{
			Config: Config{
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

	eventsA := make(chan SequencedEvent, 64)
	cliA := connectLocal(dirA, func(ev SequencedEvent) {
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

	if _, err := cliA.CallRaw(ctx, "hosts.put", HostsPutInput{
		Host: HostRecord{
			ID:        "host:node-b",
			Label:     "Mac B",
			Endpoints: []string{tcpB},
			Token:     tokBforA,
		},
	}); err != nil {
		t.Fatalf("A hosts.put B: %v", err)
	}
	if _, err := cliA.CallRaw(ctx, "hosts.put", HostsPutInput{
		Host: HostRecord{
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
	mobileCli, err := ConnectControl(ctx, ClientOptions{
		Config:      Config{StateDir: t.TempDir()},
		Endpoint:    tcpA,
		BearerToken: tokMobileA,
		ClientLabel: "iPhone",
		ClientKind:  "app",
	})
	if err != nil {
		t.Fatalf("mobile connect to A: %v", err)
	}
	defer mobileCli.Close(context.Background())

	var boot BootstrapOutput
	if _, err := mobileCli.Call(ctx, "server.bootstrap", BootstrapInput{}, &boot); err != nil {
		t.Fatalf("mobile bootstrap: %v", err)
	}
	nodeMap := make(map[string]MeshNodeSummary, len(boot.MeshNodes))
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
		Draft: agentsvc.ComposerDraft{Key: "sess:on-b", SessionID: "on-b", Draft: "typed on iphone for B"},
	}, &putOutB); err != nil {
		t.Fatalf("1-hop draft.put to B: %v", err)
	}
	if d, ok := srvB.agent.GetDraft("sess:on-b"); !ok || d.Draft != "typed on iphone for B" {
		t.Fatalf("B did not persist routed draft: ok=%v d=%+v", ok, d)
	}
	waitForNodeEvent(t, eventsA, "host:node-b", "draft_changed")

	var putOutC DraftPutOutput
	if _, err := mobileCli.CallNode(ctx, "host:node-c", "draft.put", DraftPutInput{
		Draft: agentsvc.ComposerDraft{Key: "sess:on-c", SessionID: "on-c", Draft: "1-hop draft to linux C"},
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
	if _, err := cliA.Call(ctx, "config.mesh.set", MeshProfileSetInput{Profile: profA}, nil); err != nil {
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
	if _, err := cliA.Call(ctx, "config.node.set", NodeConfigSetInput{Config: nodeA}, nil); err != nil {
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
	if _, err := cliB.Call(ctx, "config.mesh.set", MeshProfileSetInput{Profile: profB}, nil); err != nil {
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
	var apiErr *APIError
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
	var cachedNodeB MeshNodeSummary
	for time.Now().Before(deadline) {
		var list MeshNodesListOutput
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

func waitForMeshNodeOnline(t *testing.T, ctx context.Context, cli *Client, nodeID string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		var list MeshNodesListOutput
		if _, err := cli.Call(ctx, "mesh.nodes.list", nil, &list); err == nil {
			for _, n := range list.Nodes {
				if n.ID == nodeID && n.Online {
					return
				}
			}
		}
		time.Sleep(35 * time.Millisecond)
	}
	var finalList MeshNodesListOutput
	_, _ = cli.Call(ctx, "mesh.nodes.list", nil, &finalList)
	raw, _ := json.Marshal(finalList)
	t.Fatalf("timed out waiting for mesh node %q online; nodes=%s", nodeID, string(raw))
}

func waitForNodeEvent(t *testing.T, ch <-chan SequencedEvent, wantNode, wantType string) SequencedEvent {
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

	srvA, _, dirA := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpB := findTCPListenerEndpoint(t, srvB)

	eventsA := make(chan SequencedEvent, 64)
	cliA, err := ConnectControl(ctx, ClientOptions{
		Config: Config{
			StateDir:   dirA,
			SocketPath: filepath.Join(dirA, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dirA, "s.sock"),
		},
		OnEvent: func(ev SequencedEvent) {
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

	cliB, err := ConnectControl(ctx, ClientOptions{
		Config: Config{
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

	if _, err := cliA.CallRaw(ctx, "hosts.put", HostsPutInput{
		Host: HostRecord{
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
	srvB.emitAgentSessionEvent(agentsvc.SessionEvent{
		SessionID: sessB.ID,
		Seq:       1,
		Type:      "turn_started",
		TurnID:    "turn-live-1",
	})
	liveEv := waitForNodeEvent(t, eventsA, "host:node-b", "agent_session_event")
	var gotSE agentsvc.SessionEvent
	if err := json.Unmarshal(liveEv.Data, &gotSE); err != nil {
		t.Fatalf("unmarshal forwarded agent_session_event: %v", err)
	}
	if gotSE.SessionID != sessB.ID || gotSE.TurnID != "turn-live-1" {
		t.Fatalf("unexpected forwarded session event: %+v", gotSE)
	}

	// 3. agent_session_events_batch (JSON array of SessionEvent) must also be forwarded cleanly.
	batchPayload, err := json.Marshal([]agentsvc.SessionEvent{
		{SessionID: sessB.ID, Seq: 2, Type: "item_delta", TurnID: "turn-live-1", Delta: "hello"},
		{SessionID: sessB.ID, Seq: 3, Type: "turn_completed", TurnID: "turn-live-1"},
	})
	if err != nil {
		t.Fatalf("marshal batch: %v", err)
	}
	srvB.agentSubMu.RLock()
	for cc := range srvB.agentSubs[sessB.ID] {
		cc.enqueueEvent("agent_session_events_batch", batchPayload)
	}
	srvB.agentSubMu.RUnlock()
	batchEv := waitForNodeEvent(t, eventsA, "host:node-b", "agent_session_events_batch")
	var gotBatch []agentsvc.SessionEvent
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
	srvA.peerHub.mu.RLock()
	remaining := len(srvA.peerHub.remoteSubs[peerRemoteAttachKey{nodeID: "host:node-b", sessionID: sessB.ID}])
	srvA.peerHub.mu.RUnlock()
	if remaining != 0 {
		t.Fatalf("expected 0 remaining remote subscribers after detach, got %d", remaining)
	}
}

func TestMeshProfileSyncsIrohRelaysAcrossPeersAndNodeConfig(t *testing.T) {
	// 1. MergeMeshProfiles preserves relays even when the other node has a higher unrelated revision.
	localEmpty := DefaultMeshProfile()
	localEmpty.Revision = 9
	incomingWithRelays := DefaultMeshProfile()
	incomingWithRelays.Revision = 2
	incomingWithRelays.Network = MeshNetworkConfig{
		IrohRelays: []CustomIrohRelay{
			{ID: "r1", Name: "Shenzhen", URL: "https://203.0.113.10:7842/", Enabled: true},
		},
		IrohDisableDefaultRelays: true,
		IrohRelaysUpdatedAtUnix:  1795552488,
	}
	merged, changed := MergeMeshProfiles(localEmpty, incomingWithRelays)
	if !changed || len(merged.Network.IrohRelays) != 1 || !merged.Network.IrohDisableDefaultRelays {
		t.Fatalf("expected MergeMeshProfiles to adopt non-empty relays, changed=%v network=%+v", changed, merged.Network)
	}

	// 2. Live 2-node replication: config.mesh.set on Node A replicates IrohRelays to Node B's MeshProfile & NodeConfig.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	srvA, _, dirA := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpB := findTCPListenerEndpoint(t, srvB)

	cliA, err := ConnectControl(ctx, ClientOptions{
		Config: Config{StateDir: dirA, SocketPath: filepath.Join(dirA, "s.sock"), Endpoint: "unix://" + filepath.Join(dirA, "s.sock")},
	})
	if err != nil {
		t.Fatalf("connect A: %v", err)
	}
	t.Cleanup(func() { cliA.Close(context.Background()) })

	cliB, err := ConnectControl(ctx, ClientOptions{
		Config: Config{StateDir: dirB, SocketPath: filepath.Join(dirB, "s.sock"), Endpoint: "unix://" + filepath.Join(dirB, "s.sock")},
	})
	if err != nil {
		t.Fatalf("connect B: %v", err)
	}
	t.Cleanup(func() { cliB.Close(context.Background()) })

	tokBforA, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}
	if _, err := cliA.CallRaw(ctx, "hosts.put", HostsPutInput{
		Host: HostRecord{ID: "host:node-b", Label: "Mac B", Endpoints: []string{tcpB}, Token: tokBforA},
	}); err != nil {
		t.Fatalf("A hosts.put B: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, "host:node-b")

	prof := srvA.MeshProfileSnapshot()
	prof.Network = MeshNetworkConfig{
		IrohRelays: []CustomIrohRelay{
			{ID: "relay-sz", Name: "Shenzhen", URL: "https://203.0.113.10:7842/", Enabled: true},
			{ID: "relay-gz", Name: "Guangzhou", URL: "https://198.51.100.20:7842/", Enabled: true},
		},
		IrohDisableDefaultRelays: false,
		IrohRelaysUpdatedAtUnix:  1795559999,
	}
	if _, err := cliA.Call(ctx, "config.mesh.set", MeshProfileSetInput{Profile: prof}, nil); err != nil {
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

	srvA, _, dirA := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpA := findTCPListenerEndpoint(t, srvA)
	tcpB := findTCPListenerEndpoint(t, srvB)

	cliA, err := ConnectControl(ctx, ClientOptions{
		Config: Config{StateDir: dirA, SocketPath: filepath.Join(dirA, "s.sock"), Endpoint: "unix://" + filepath.Join(dirA, "s.sock")},
	})
	if err != nil {
		t.Fatalf("connect A: %v", err)
	}
	t.Cleanup(func() { cliA.Close(context.Background()) })

	cliB, err := ConnectControl(ctx, ClientOptions{
		Config: Config{StateDir: dirB, SocketPath: filepath.Join(dirB, "s.sock"), Endpoint: "unix://" + filepath.Join(dirB, "s.sock")},
	})
	if err != nil {
		t.Fatalf("connect B: %v", err)
	}
	t.Cleanup(func() { cliB.Close(context.Background()) })

	// 1. hosts.put must refuse saving the server's own HostID.
	if _, err := cliA.CallRaw(ctx, "hosts.put", HostsPutInput{
		Host: HostRecord{ID: "host:self-explicit", HostID: srvA.hostID, Label: "self-explicit", Endpoints: []string{tcpA}},
	}); err == nil {
		t.Fatalf("expected hosts.put with own HostID %q to fail", srvA.hostID)
	}

	// 2. Seed a stale self-loop record (wrong/old HostID pointing back at srvA's TCP listener)
	//    plus a real peer record for srvB.
	tokAforSelf, _, err := cliA.MintPairedClient(ctx, "Stale Self")
	if err != nil {
		t.Fatalf("mint self token on A: %v", err)
	}
	if _, err := cliA.CallRaw(ctx, "hosts.put", HostsPutInput{
		Host: HostRecord{ID: "host:stale-self", HostID: "hostid:stale-old-id", Label: "dev-remote", Endpoints: []string{tcpA}, Token: tokAforSelf},
	}); err != nil {
		t.Fatalf("seed stale self record on A: %v", err)
	}
	tokBforA, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}
	if _, err := cliA.CallRaw(ctx, "hosts.put", HostsPutInput{
		Host: HostRecord{ID: "host:node-b", Label: "Mac B", Endpoints: []string{tcpB}, Token: tokBforA},
	}); err != nil {
		t.Fatalf("A hosts.put B: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliA, "host:node-b")

	// 3. Wait for PeerHub to detect the loopback self-record and prune it from hosts.json & MeshNodes.
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		var list MeshNodesListOutput
		if _, err := cliA.Call(ctx, "mesh.nodes.list", nil, &list); err == nil {
			var hostsOut HostsListOutput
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
	var finalNodes MeshNodesListOutput
	_, _ = cliA.Call(ctx, "mesh.nodes.list", nil, &finalNodes)
	var finalHosts HostsListOutput
	_, _ = cliA.Call(ctx, "hosts.list", nil, &finalHosts)
	t.Fatalf("expected stale self-loop record to be pruned; nodes=%+v hosts=%+v", finalNodes.Nodes, finalHosts.Hosts)
}

//go:build !ios && !android

package kongd

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// linkTestServers saves each server in the other's registry with a token the
// other minted, the way paired devices hold each other.
func linkTestServers(t *testing.T, ctx context.Context, cliA, cliB *kongrpc.Client, cardA, cardB kongproto.NodeCard) {
	t.Helper()
	save := func(local, mintOn *kongrpc.Client, id, label string, card kongproto.NodeCard) {
		tok, _, err := mintOn.MintPairedClient(ctx, "Mesh Peer "+label)
		if err != nil {
			t.Fatalf("mint token for %s: %v", label, err)
		}
		c := card
		if _, err := local.PutHost(ctx, kongproto.HostRecord{
			ID:        id,
			Label:     label,
			HostID:    card.HostID,
			Endpoints: []string{kongproto.FormatIrohP2PEndpoint(card.DeviceKey())},
			Token:     tok,
			Card:      &c,
		}); err != nil {
			t.Fatalf("save %s: %v", label, err)
		}
	}
	save(cliA, cliB, "host:node-b", "Mac B", cardB)
	save(cliB, cliA, "host:node-a", "Mac A", cardA)
}

func dialLocalControl(t *testing.T, ctx context.Context, dir string) *kongrpc.Client {
	t.Helper()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dir,
			SocketPath: filepath.Join(dir, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
		},
	})
	if err != nil {
		t.Fatalf("connect local %s: %v", dir, err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })
	return cli
}

// Two paired servers hold one link each way: A reports B once, with the
// path and traffic of that link, and B's own session to A on the same link
// is not listed again as an app.
func TestCollectMeshLinksStatsReportsOneLinkPerDevice(t *testing.T) {
	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{})
	_, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cliA := dialLocalControl(t, ctx, dirA)
	cliB := dialLocalControl(t, ctx, dirB)
	linkTestServers(t, ctx, cliA, cliB, cardA, cardB)

	var last kongrpc.MeshLinksStatsOutput
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		var out kongrpc.MeshLinksStatsOutput
		if err := cliA.Call(ctx, "mesh.links.stats", struct{}{}, &out); err == nil {
			last = out
			if len(out.Peers) == 1 {
				p := out.Peers[0]
				if p.ID == "host:node-b" && p.Online && p.Link.Connected && p.Link.PathKind == "direct" &&
					p.Link.TxBytes > 0 && p.Link.RxBytes > 0 {
					break
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(last.Peers) != 1 || last.Peers[0].ID != "host:node-b" || !last.Peers[0].Link.Connected || last.Peers[0].Link.PathKind != "direct" {
		t.Fatalf("mesh.links.stats = %+v, want B once on a direct link", last)
	}
	if last.IngressHostID != srvA.hostID {
		t.Fatalf("ingress = %q, want A (%q)", last.IngressHostID, srvA.hostID)
	}
}

// Two sessions from one app installation are one entry, with that
// session's traffic.
func TestCollectMeshLinksStatsMergesAppInstallations(t *testing.T) {
	srv, _, _ := startPhase1TestServer(t, daemonctl.Config{})

	info := &kongproto.ClientSelfInfo{Kind: "app", Label: "My iPhone", Platform: "ios", AppInstanceID: "inst-phone-1"}
	srv.mu.Lock()
	srv.clients["c1"] = newTestConn("c1", kongproto.Principal{Transport: "tsnet", TailnetNode: "studio.ts.net", TailnetLogin: "u@example.com"}, info).cl
	srv.clients["c2"] = newTestConn("c2", kongproto.Principal{Transport: "tsnet", RemoteAddr: "100.64.0.12:5555"}, info).cl
	srv.mu.Unlock()

	out := srv.collectMeshLinksStats(context.Background())
	if len(out.Peers) != 1 {
		t.Fatalf("expected duplicate app_instance_id clients merged into 1 entry, got %d (%+v)", len(out.Peers), out.Peers)
	}
	if out.Peers[0].ID != "client:inst-phone-1" || !strings.Contains(out.Peers[0].Label, "iPhone") || !out.Peers[0].Link.Connected {
		t.Fatalf("unexpected merged client entry: %+v", out.Peers[0])
	}
}

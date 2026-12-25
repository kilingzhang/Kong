package gateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// indexServer answers agent.index.list with what a test prepared.
type indexServer struct {
	gateway.Client
	asked []kongproto.AgentIndexListInput
	reply agentproto.IndexReply
}

func (*indexServer) Connected() bool            { return true }
func (*indexServer) HostID() string             { return "entry" }
func (*indexServer) RawClient() *kongrpc.Client { return nil }

func (s *indexServer) CallNodeRaw(_ context.Context, _, _ string, params any) (json.RawMessage, error) {
	raw, _ := json.Marshal(params)
	var in kongproto.AgentIndexListInput
	_ = json.Unmarshal(raw, &in)
	s.asked = append(s.asked, in)
	return json.Marshal(s.reply)
}

func newIndexTest(t *testing.T) (*gateway.Manager, *gateway.Runtime, *stubGatewayHost, *indexServer) {
	t.Helper()
	srv := &indexServer{}
	rt := gateway.NewRuntime()
	rt.Client = srv
	p := prefs.Default()
	host := &stubGatewayHost{desktop: true}
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Srv: &gateway.ServerRuntime{}, Prefs: &p, Host: host})
	mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{{
		ID: "peer", HostID: "peer", Online: true, InstanceID: "one",
		AgentIndex: agentproto.IndexSnapshot{
			Revision: 10,
			Projects: []agentproto.Project{{ID: "p"}},
			Sessions: []agentproto.Session{{ID: "a", ProjectID: "p", Title: "a"}, {ID: "b", ProjectID: "p", Title: "b"}},
		},
	}})
	return mgr, &rt, host, srv
}

func peerTitles(rt *gateway.Runtime) (titles map[string]string, revision uint64) {
	rt.Mu.RLock()
	defer rt.Mu.RUnlock()
	titles = make(map[string]string)
	for _, s := range rt.Nodes["peer"].AgentIndex.Sessions {
		titles[s.ID] = s.Title
	}
	return titles, rt.Nodes["peer"].AgentIndex.Revision
}

// Asking for a computer's list says what is held of it, and takes over
// whichever answer comes: nothing new, what changed, or the whole list of a
// server that does not know what this device has.
func TestFetchAgentIndexAsksOnlyForWhatIsNew(t *testing.T) {
	mgr, rt, _, srv := newIndexTest(t)
	fetch := func(reply agentproto.IndexReply) func() {
		t.Helper()
		srv.reply = reply
		take, err := mgr.FetchAgentIndex(context.Background(), "peer", mgr.AgentIndexCursor("peer"))
		if err != nil {
			t.Fatal(err)
		}
		return take
	}
	fetch(agentproto.IndexReply{InstanceID: "one", Unchanged: true})()
	if got := srv.asked[0]; !got.OmitArchived || got.Known != (kongproto.PeerIndexCursor{InstanceID: "one", Revision: 10}) {
		t.Fatalf("asked %+v", got)
	}
	if titles, rev := peerTitles(rt); len(titles) != 2 || rev != 10 {
		t.Fatalf("nothing new changed the list: %v at %d", titles, rev)
	}

	fetch(agentproto.IndexReply{InstanceID: "one", Delta: &agentproto.IndexDelta{
		BaseRevision: 10, BaseMaxRevision: 12, Revision: 12,
		UpsertedSessions: []agentproto.Session{{ID: "b", ProjectID: "p", Title: "b2"}}, RemovedSessionIDs: []string{"a"},
	}})()
	if titles, rev := peerTitles(rt); len(titles) != 1 || titles["@peer/b"] != "b2" || rev != 12 {
		t.Fatalf("after a delta: %v at %d", titles, rev)
	}

	// Changes that arrived while the answer was on its way are newer.
	late := fetch(agentproto.IndexReply{InstanceID: "one", Delta: &agentproto.IndexDelta{
		BaseRevision: 12, BaseMaxRevision: 13, Revision: 13,
		UpsertedSessions: []agentproto.Session{{ID: "b", ProjectID: "p", Title: "late"}},
	}})
	mgr.RecordServerAgentIndex("peer", agentproto.IndexSnapshot{Revision: 15, Sessions: []agentproto.Session{{ID: "b", ProjectID: "p", Title: "newest"}}})
	late()
	if titles, rev := peerTitles(rt); titles["@peer/b"] != "newest" || rev != 15 {
		t.Fatalf("a late answer replaced newer changes: %v at %d", titles, rev)
	}

	fetch(agentproto.IndexReply{IndexSnapshot: agentproto.IndexSnapshot{Revision: 20, Sessions: []agentproto.Session{{ID: "c", ProjectID: "p", Title: "c"}}}})()
	if titles, rev := peerTitles(rt); len(titles) != 1 || titles["@peer/c"] != "c" || rev != 20 {
		t.Fatalf("after a whole list: %v at %d", titles, rev)
	}
}

// A change the list already has is no reason to fetch the list again; a
// missing one is.
func TestListChangeAlreadyHeldAsksForNothing(t *testing.T) {
	mgr, rt, host, _ := newIndexTest(t)
	send := func(delta agentproto.IndexDelta) (redrawn bool) {
		t.Helper()
		raw, err := json.Marshal(delta)
		if err != nil {
			t.Fatal(err)
		}
		before := host.invalidateCt
		mgr.HandleMeshNodeEvent("peer", kongrpc.SequencedEvent{Type: "agent_index_delta", Data: raw})
		return host.invalidateCt != before
	}
	row := func(title string) []agentproto.Session {
		return []agentproto.Session{{ID: "a", ProjectID: "p", Title: title}}
	}
	if send(agentproto.IndexDelta{BaseRevision: 8, BaseMaxRevision: 9, Revision: 10, UpsertedSessions: row("old")}) ||
		send(agentproto.IndexDelta{BaseRevision: 7, Revision: 8, UpsertedSessions: row("older")}) {
		t.Fatal("a change from before the held list was taken over")
	}
	if titles, rev := peerTitles(rt); titles["@peer/a"] != "a" || rev != 10 {
		t.Fatalf("the list went back: %v at %d", titles, rev)
	}
	// Contents that changed under the revision held are news.
	if !send(agentproto.IndexDelta{BaseRevision: 10, Revision: 10, UpsertedSessions: row("a, again")}) {
		t.Fatal("a change under the same revision was dropped")
	}
	if titles, rev := peerTitles(rt); titles["@peer/a"] != "a, again" || rev != 10 {
		t.Fatalf("after a change under the same revision: %v at %d", titles, rev)
	}
}

// What a device gets on coming back leaves the archive out, so the archive
// it holds loads again when it is looked at.
func TestArchiveLoadsAgainAfterCatchingUp(t *testing.T) {
	mgr, rt, _, _ := newIndexTest(t)
	at := int64(5)
	mgr.RecordServerAgentIndex("peer", agentproto.IndexSnapshot{
		Revision:         10,
		Projects:         []agentproto.Project{{ID: "p"}},
		Sessions:         []agentproto.Session{{ID: "a", ProjectID: "p"}},
		ArchivedSessions: []agentproto.Session{{ID: "x", ProjectID: "p", ArchivedAt: &at}, {ID: "y", ProjectID: "p", ArchivedAt: &at}},
	})
	if !rt.ArchivedLoaded["peer"] {
		t.Fatal("a list with its archive counts as loaded")
	}
	mgr.ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{{
		ID: "peer", HostID: "peer", Online: true, InstanceID: "one",
		AgentIndexDeltas: []agentproto.IndexDelta{{BaseRevision: 10, BaseMaxRevision: 11, Revision: 11, UpsertedSessions: []agentproto.Session{{ID: "x", ProjectID: "p"}}}},
	}})
	if rt.ArchivedLoaded["peer"] {
		t.Fatal("the archive still counts as loaded")
	}
	rt.Mu.RLock()
	archived := rt.Nodes["peer"].AgentIndex.ArchivedSessions
	rt.Mu.RUnlock()
	if len(archived) != 1 || archived[0].ID != "@peer/y" {
		t.Fatalf("a chat that is active again is still in the archive: %+v", archived)
	}
}

// computersServer answers what the computers are only once it was asked how
// they are as well.
type computersServer struct {
	indexServer
	how chan struct{}
}

func (s *computersServer) CallNode(ctx context.Context, _, method string, _, out any) error {
	switch method {
	case "hosts.list":
		select {
		case <-s.how:
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
			return errors.New("the two questions went out one after the other")
		}
		*out.(*kongproto.HostsListOutput) = kongproto.HostsListOutput{Hosts: []kongproto.HostRecord{{ID: "peer", HostID: "peer", Label: "Studio"}}}
	case "mesh.nodes.list":
		close(s.how)
		*out.(*kongrpc.MeshNodesListOutput) = kongrpc.MeshNodesListOutput{Nodes: []kongrpc.MeshNodeSummary{{ID: "peer", HostID: "peer", Label: "Studio", Online: true}}}
	}
	return nil
}

func TestComputersAndTheirStateAreAskedTogether(t *testing.T) {
	srv := &computersServer{how: make(chan struct{})}
	rt := gateway.NewRuntime()
	rt.Client = srv
	p := prefs.Default()
	host := &stubGatewayHost{desktop: true}
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Srv: &gateway.ServerRuntime{}, Prefs: &p, Host: host})
	mgr.SyncRemoteHostsFromLocalServer()
	deadline := time.Now().Add(8 * time.Second)
	for {
		rt.Mu.RLock()
		peer := rt.Nodes["peer"]
		known := peer != nil && peer.Connected && len(rt.Hosts) == 1
		rt.Mu.RUnlock()
		if known {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the computers never arrived")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

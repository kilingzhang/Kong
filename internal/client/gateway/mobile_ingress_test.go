package gateway_test

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

// The phone opens its session with one stream: the computer's state comes on
// it, and what happened right behind the state changes the lists it brought.
func TestPhoneTakesTheStateAndWhatFollowsIt(t *testing.T) {
	row := func(id, title string) agentproto.Session {
		return agentproto.Session{ID: id, ProjectID: "p", Title: title}
	}
	delta := func(from int64, title string) json.RawMessage {
		raw, _ := json.Marshal(agentproto.IndexDelta{
			BaseRevision: uint64(from), BaseMaxRevision: uint64(from), Revision: uint64(from) + 1,
			UpsertedSessions: []agentproto.Session{row("a", title)},
		})
		return raw
	}
	drop := make(chan struct{})
	asked := make(chan kongrpc.BootstrapInput, 4)
	opens := 0
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != kongproto.EventsPath {
			if strings.HasSuffix(r.URL.Path, "server.bootstrap") {
				t.Error("the phone asked for the state with a request of its own")
			}
			_, _ = io.WriteString(w, "{}")
			return
		}
		var open kongproto.EventsOpen
		_ = json.NewDecoder(r.Body).Decode(&open)
		var in kongrpc.BootstrapInput
		if err := json.Unmarshal(open.Bootstrap, &in); err != nil {
			t.Errorf("the phone asks with %q", open.Bootstrap)
		}
		asked <- in
		opens++
		epoch, revision, title := "one", int64(10), "first"
		if opens > 1 {
			epoch, revision, title = "two", 20, "second"
		}
		send := func(frame any) {
			line, _ := json.Marshal(frame)
			_, _ = w.Write(append(line, '\n'))
		}
		send(kongproto.EventsWelcome{Type: kongproto.EventsFrameWelcome, ClientID: open.ClientID, Epoch: epoch, Seq: 1, Bootstrap: true})
		reply, _ := json.Marshal(kongrpc.BootstrapOutput{
			ClientID:     open.ClientID,
			ServerStatus: kongproto.ServerStatus{HostID: "studio", InstanceID: epoch},
			MeshNodes: []kongrpc.MeshNodeSummary{{
				ID: "peer", HostID: "peer", Online: true, InstanceID: "one",
				AgentIndex: agentproto.IndexSnapshot{
					Revision: uint64(revision), Projects: []agentproto.Project{{ID: "p"}},
					Sessions: []agentproto.Session{row("a", title)},
				},
			}},
		})
		send(kongproto.EventsBootstrap{Type: kongproto.EventsFrameBootstrap, Reply: reply})
		send(kongproto.EventMessage{Type: kongproto.EventsFrameEvent, Seq: 2, Payload: kongproto.ControlEvent{
			Type: "agent_index_delta", NodeID: "peer", Payload: delta(revision, title+", renamed"),
		}})
		w.(http.Flusher).Flush()
		if opens == 1 {
			<-drop
			return
		}
		<-r.Context().Done()
	}))
	dir, err := os.MkdirTemp("/tmp", "kong-ingress-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	if server.Listener, err = net.Listen("unix", sock); err != nil {
		t.Fatal(err)
	}
	server.Start()
	t.Cleanup(server.Close)

	rt := gateway.NewRuntime()
	p := prefs.Default()
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Srv: &gateway.ServerRuntime{}, Prefs: &p, Host: &stubGatewayHost{}})
	store := gateway.NewBootstrapGatewayStore(filepath.Join(dir, gateway.BootstrapGatewaysFileName), &memBootstrapSecrets{})
	gw := gateway.BootstrapGateway{ID: "studio", Endpoints: []string{testDeviceEP("a1")}}
	cli, err := mgr.OpenIngressSession(t.Context(), store, gw, meshconn.LocalLink(sock))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cli.Abandon)

	wait := func(title string, revision uint64) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			titles, rev := peerTitles(&rt)
			if titles["@peer/a"] == title && rev == revision {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the phone shows %v at %d, want %q at %d", titles, rev, title, revision)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	wait("first, renamed", 11)
	if in := <-asked; in.KnownPeerRevisions["peer"].Revision != 0 {
		t.Fatalf("a phone that knows nothing asked with %+v", in)
	}

	// The computer restarted meanwhile: the phone says what it has.
	close(drop)
	wait("second, renamed", 21)
	if in := <-asked; in.KnownPeerRevisions["peer"].Revision != 11 {
		t.Fatalf("a phone that comes back asked with %+v", in)
	}
}

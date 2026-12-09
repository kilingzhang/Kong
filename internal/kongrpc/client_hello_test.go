package kongrpc

import (
	"context"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/testrpc"
)

// helloTestServer answers every request and records it as node/method. Its
// welcome states serverHello; node-b answers server.hello with nodeHello.
func helloTestServer(serverHello, nodeHello kongproto.Hello) (*testrpc.Server, func() []string) {
	var mu sync.Mutex
	var seen []string
	fake := &testrpc.Server{Hello: &serverHello, Handle: func(req testrpc.Request) (any, *kongproto.APIError) {
		mu.Lock()
		seen = append(seen, req.NodeID+"/"+req.Method)
		mu.Unlock()
		if req.Method == "server.hello" && req.NodeID == "node-b" {
			return nodeHello, nil
		}
		return map[string]any{}, nil
	}}
	return fake, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
}

func TestCallToUnservedMethodNeverReachesTheWire(t *testing.T) {
	serverHello := kongproto.NewHello("srv", kongproto.DeviceKindComputer, []string{"server.hello", "server.status", guardSharedMethod})
	fake, seen := helloTestServer(serverHello, kongproto.Hello{})
	ts := httptest.NewServer(fake)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := ConnectControl(ctx, ClientOptions{Endpoint: ts.URL})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(ctx)

	if err := cli.Call(ctx, guardSharedMethod, nil, nil); err != nil {
		t.Fatalf("served method: %v", err)
	}
	if err := cli.Call(ctx, guardBackgroundMethod, nil, nil); !kongproto.IsUnsupportedByPeer(err) {
		t.Fatalf("unserved method: %v, want unsupported_by_peer", err)
	}
	if _, err := cli.Forward(ctx, guardBackgroundMethod, []byte("{}"), false, "", false); !kongproto.IsUnsupportedByPeer(err) {
		t.Fatalf("forwarded unserved method: %v, want unsupported_by_peer", err)
	}
	// What another node serves is for the server that reaches it to judge.
	if err := cli.CallNode(ctx, "node-c", guardBackgroundMethod, nil, nil); err != nil {
		t.Fatalf("request for another node: %v", err)
	}
	want := []string{"/" + guardSharedMethod, "node-c/" + guardBackgroundMethod}
	if got := seen(); !slices.Equal(got, want) {
		t.Fatalf("requests on the wire = %v, want %v", got, want)
	}
}

func TestCallsGoOutBeforeAnyHello(t *testing.T) {
	fake, seen := helloTestServer(kongproto.Hello{}, kongproto.Hello{})
	fake.Hello = nil
	c := newGuardTestClient(t, fake, ClientOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Call(ctx, guardBackgroundMethod, nil, nil); err != nil {
		t.Fatalf("call before a hello: %v", err)
	}
	if got := seen(); len(got) != 1 {
		t.Fatalf("requests on the wire = %v, want the one call", got)
	}
}

func TestNodeClientKnowsWhatItsNodeServes(t *testing.T) {
	serverHello := kongproto.NewHello("srv", kongproto.DeviceKindComputer, []string{"server.hello", "mesh.link.status", guardSharedMethod})
	nodeHello := kongproto.NewHello("node", kongproto.DeviceKindComputer, []string{"server.hello", "server.status", "remotehost.windows"})
	fake, seen := helloTestServer(serverHello, nodeHello)
	c := newGuardTestClient(t, fake, ClientOptions{Node: "node-b"})
	c.hello = &serverHello // as the welcome would
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.joinNode(ctx); err != nil {
		t.Fatalf("joinNode: %v", err)
	}
	if err := c.Call(ctx, "remotehost.windows", nil, nil); err != nil {
		t.Fatalf("method the node serves: %v", err)
	}
	// The server serves it, the node does not.
	if err := c.Call(ctx, guardSharedMethod, nil, nil); !kongproto.IsUnsupportedByPeer(err) {
		t.Fatalf("method the node lacks: %v, want unsupported_by_peer", err)
	}
	// The client's own session goes to its server.
	if _, err := c.call(ctx, callOptions{local: true}, guardSharedMethod, nil, nil); err != nil {
		t.Fatalf("local call the server serves: %v", err)
	}
	want := []string{
		"node-b/server.hello", "node-b/server.status", "/mesh.link.status",
		"node-b/remotehost.windows", "/" + guardSharedMethod,
	}
	if got := seen(); !slices.Equal(got, want) {
		t.Fatalf("requests on the wire = %v, want %v", got, want)
	}
}

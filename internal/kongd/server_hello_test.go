package kongd

import (
	"context"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestServerHelloStatesWhatItServes(t *testing.T) {
	resolved := startTestDaemon(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: resolved, ClientLabel: "hello-client", AutoStart: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)

	var hello kongproto.Hello
	if err := c.Call(ctx, "server.hello", nil, &hello); err != nil {
		t.Fatalf("server.hello: %v", err)
	}
	if hello.Protocol != kongproto.MeshProtocol || hello.Build != kongproto.Version || hello.Kind != kongproto.DeviceKindComputer {
		t.Fatalf("hello = protocol %d, build %q, kind %q", hello.Protocol, hello.Build, hello.Kind)
	}
	for _, m := range []string{"server.hello", "server.status", "help.all", "agent.session.create", "management.status"} {
		if !hello.Serves(m) {
			t.Errorf("hello does not list %s", m)
		}
	}
	// A declared method this server does not serve fails in the client,
	// which learned the list from the welcome.
	for _, m := range kongproto.Methods() {
		if hello.Serves(m.Name) {
			continue
		}
		if _, err := c.CallRaw(ctx, m.Name, nil); !kongproto.IsUnsupportedByPeer(err) {
			t.Fatalf("%s, not served: %v, want unsupported_by_peer", m.Name, err)
		}
		return
	}
	t.Log("this server serves every declared method")
}

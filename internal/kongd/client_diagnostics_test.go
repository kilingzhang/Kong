//go:build !ios && !android

package kongd

import (
	"context"
	"kong/internal/kongrpc"
	"reflect"
	"testing"
	"time"
)

func TestControlRPCClientDiagnostics(t *testing.T) {
	cfg := startTestDaemon(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	failures := make(chan kongrpc.ClientFailure, 8)
	c, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: cfg, AutoStart: true,
		OnFailure: func(f kongrpc.ClientFailure) { failures <- f },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(context.Background()) })
	clientID, _, _, _ := c.Info()

	if err := c.Call(ctx, "server.status", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, "agent.sidechat.create", nil, nil); err == nil {
		t.Fatal("missing parent ID should be rejected")
	}
	var target int
	if err := c.Call(ctx, "server.status", nil, &target); err == nil {
		t.Fatal("status object should not decode as an integer")
	}
	c.Close(ctx)
	if err := c.Call(ctx, "server.status", nil, nil); err == nil {
		t.Fatal("closed client should reject a request")
	}

	var got [][3]string
	for len(failures) > 0 {
		f := <-failures
		if f.ClientID != clientID || f.Duration <= 0 || f.Err == nil {
			t.Fatalf("missing failure metadata: %+v", f)
		}
		got = append(got, [3]string{f.Stage, f.Method, f.RequestID})
	}
	want := [][3]string{
		{"response_error", "agent.sidechat.create", "2"},
		{"response_decode", "server.status", "3"},
		// Request 4 is the close itself.
		{"closed", "server.status", "5"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("client failure stages = %v, want %v", got, want)
	}
}

func TestClientCloseNilSafe(t *testing.T) {
	var c *kongrpc.Client
	c.Close(context.Background())
}

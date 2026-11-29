package kongrpc

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func TestClientKeepAliveDefaultsRemoteVsUnix(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		opts     ClientOptions
		wantInt  time.Duration
		wantTO   time.Duration
	}{
		{
			name:     "unix socket off by default",
			endpoint: "unix:///tmp/kong.sock",
			wantInt:  0,
			wantTO:   0,
		},
		{
			name:     "custom dial off by default",
			endpoint: "wss://example.com",
			opts: ClientOptions{
				CustomDial: func(context.Context) (net.Conn, error) { return nil, io.EOF },
			},
			wantInt: 0,
			wantTO:  0,
		},
		{
			name:     "remote wss auto-enabled",
			endpoint: "wss://mac.local:7777",
			wantInt:  DefaultRemoteKeepAliveInterval,
			wantTO:   DefaultRemoteKeepAliveTimeout,
		},
		{
			name:     "remote p2p auto-enabled",
			endpoint: "p2p://0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			wantInt:  DefaultRemoteKeepAliveInterval,
			wantTO:   DefaultRemoteKeepAliveTimeout,
		},
		{
			name:     "remote relay auto-enabled",
			endpoint: "relay://host-1",
			wantInt:  DefaultRemoteKeepAliveInterval,
			wantTO:   DefaultRemoteKeepAliveTimeout,
		},
		{
			name:     "explicitly disabled",
			endpoint: "wss://mac.local:7777",
			opts:     ClientOptions{KeepAliveInterval: -1},
			wantInt:  0,
			wantTO:   0,
		},
		{
			name:     "explicit custom interval and timeout",
			endpoint: "unix:///tmp/kong.sock",
			opts: ClientOptions{
				KeepAliveInterval: 5 * time.Second,
				KeepAliveTimeout:  3 * time.Second,
			},
			wantInt: 5 * time.Second,
			wantTO:  3 * time.Second,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{endpoint: tc.endpoint, opts: tc.opts}
			gotInt, gotTO := c.effectiveKeepAlive()
			if gotInt != tc.wantInt || gotTO != tc.wantTO {
				t.Fatalf("effectiveKeepAlive() = (%v, %v), want (%v, %v)", gotInt, gotTO, tc.wantInt, tc.wantTO)
			}
		})
	}
}

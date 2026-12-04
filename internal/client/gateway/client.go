package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"

	"kong/internal/kongrpc"
)

// LocalServerID identifies the active local macOS server entity in client UI state.
const LocalServerID = "local"

// Client is the single transport boundary between Kong's stateless pure-UI
// client and its active ingress Kong Server (macOS local unix socket or remote/mobile
// paired gateway). Every RPC, stream, and mesh-routed event passes through this
// interface; pure UI tests inject an in-memory FakeGateway with zero processes or disk.
type Client interface {
	CallNode(ctx context.Context, nodeID, method string, params any, out any) (uint64, error)
	CallNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, uint64, error)
	Bootstrap(ctx context.Context) (kongrpc.BootstrapOutput, error)
	DialRaw(ctx context.Context) (net.Conn, error)
	PrepareExtensionHTTPRequest(req *http.Request)
	RawClient() *kongrpc.Client
	HostID() string
	Endpoint() string
	Connected() bool
	SupportsFeature(name string) bool
	Close(ctx context.Context) error
}

type realGatewayClient struct {
	cli *kongrpc.Client
}

// WrapKongdClient adapts a live *kongd.Client to Client.
func WrapKongdClient(cli *kongrpc.Client) Client {
	if cli == nil {
		return nil
	}
	return &realGatewayClient{cli: cli}
}

// SetNeedLegacyDevicePreferences stops later bootstraps from requesting the
// one-time per-device settings snapshot once this installation adopts it.
func (g *realGatewayClient) SetNeedLegacyDevicePreferences(need bool) {
	if g == nil || g.cli == nil {
		return
	}
	g.cli.SetNeedLegacyDevicePreferences(need)
}

func (g *realGatewayClient) normalizeTargetNode(nodeID string) string {
	n := strings.TrimSpace(nodeID)
	if n == "" || strings.EqualFold(n, LocalServerID) || strings.EqualFold(n, "self") {
		return ""
	}
	if hid := g.HostID(); hid != "" && strings.EqualFold(hid, n) {
		return ""
	}
	return n
}

func (g *realGatewayClient) CallNode(ctx context.Context, nodeID, method string, params any, out any) (uint64, error) {
	if g == nil || g.cli == nil {
		return 0, errors.New("gateway is not connected")
	}
	return g.cli.CallNode(ctx, g.normalizeTargetNode(nodeID), method, params, out)
}

func (g *realGatewayClient) CallNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, uint64, error) {
	if g == nil || g.cli == nil {
		return nil, 0, errors.New("gateway is not connected")
	}
	return g.cli.CallNodeRaw(ctx, g.normalizeTargetNode(nodeID), method, params)
}

func (g *realGatewayClient) Bootstrap(ctx context.Context) (kongrpc.BootstrapOutput, error) {
	if g == nil || g.cli == nil {
		return kongrpc.BootstrapOutput{}, errors.New("gateway is not connected")
	}
	out, _, err := g.cli.Bootstrap(ctx)
	if err != nil {
		return kongrpc.BootstrapOutput{}, err
	}
	return out, nil
}

func (g *realGatewayClient) DialRaw(ctx context.Context) (net.Conn, error) {
	if g == nil || g.cli == nil {
		return nil, errors.New("gateway is not connected")
	}
	return g.cli.DialRaw(ctx)
}

func (g *realGatewayClient) PrepareExtensionHTTPRequest(req *http.Request) {
	if g == nil || g.cli == nil || req == nil {
		return
	}
	g.cli.PrepareExtensionHTTPRequest(req)
}

func (g *realGatewayClient) RawClient() *kongrpc.Client {
	if g == nil {
		return nil
	}
	return g.cli
}

func (g *realGatewayClient) HostID() string {
	if g == nil || g.cli == nil {
		return ""
	}
	return g.cli.ServerHostID()
}

func (g *realGatewayClient) Endpoint() string {
	if g == nil || g.cli == nil {
		return ""
	}
	return g.cli.Endpoint()
}

func (g *realGatewayClient) Connected() bool {
	if g == nil || g.cli == nil {
		return false
	}
	return g.cli.Connected()
}

func (g *realGatewayClient) SupportsFeature(name string) bool {
	if g == nil || g.cli == nil {
		return false
	}
	return g.cli.SupportsFeature(name)
}

func (g *realGatewayClient) Close(ctx context.Context) error {
	if g == nil || g.cli == nil {
		return nil
	}
	g.cli.Close(ctx)
	return nil
}

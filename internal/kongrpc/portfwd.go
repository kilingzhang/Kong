package kongrpc

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/portfwd"
)

// PortForwardTicket requests a short-lived single-use tunnel authorization ticket
// from nodeID (empty or local targets the connected server itself).
func (c *Client) PortForwardTicket(ctx context.Context, nodeID, targetHost string, targetPort int) (kongproto.PortForwardTicket, error) {
	if c == nil {
		return kongproto.PortForwardTicket{}, ErrNotConnected
	}
	host := portfwd.NormalizeHost(targetHost)
	if host == "" {
		host = "127.0.0.1"
	}
	if err := portfwd.ValidateTarget(host, targetPort, true); err != nil {
		return kongproto.PortForwardTicket{}, err
	}
	var out kongproto.PortForwardTicket
	_, err := c.CallNode(ctx, strings.TrimSpace(nodeID), "portfwd.ticket", map[string]any{
		"target_host": host,
		"target_port": targetPort,
	}, &out)
	return out, err
}

// PortForwardList returns active TCP port forwarding rules on nodeID.
func (c *Client) PortForwardList(ctx context.Context, nodeID string) ([]kongproto.PortForwardRuleStatus, error) {
	if c == nil {
		return nil, ErrNotConnected
	}
	var out []kongproto.PortForwardRuleStatus
	_, err := c.CallNode(ctx, strings.TrimSpace(nodeID), "portfwd.list", nil, &out)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []kongproto.PortForwardRuleStatus{}
	}
	return out, nil
}

// PortForwardOpen opens a local-to-remote port forwarding listener rule on the connected daemon.
func (c *Client) PortForwardOpen(ctx context.Context, spec kongproto.PortForwardSpec) (kongproto.PortForwardRuleStatus, error) {
	if c == nil {
		return kongproto.PortForwardRuleStatus{}, ErrNotConnected
	}
	var out kongproto.PortForwardRuleStatus
	_, err := c.Call(ctx, "portfwd.open", spec, &out)
	return out, err
}

// PortForwardClose closes one active port forwarding listener rule by ruleID.
func (c *Client) PortForwardClose(ctx context.Context, ruleID string) error {
	if c == nil {
		return ErrNotConnected
	}
	_, err := c.Call(ctx, "portfwd.close", map[string]string{"rule_id": strings.TrimSpace(ruleID)}, nil)
	return err
}

// OpenPortForwardTunnel dials a raw full-duplex stream over client (direct or via
// /api/mesh/node/<nodeID>) and upgrades it to kong.portfwd.v1 with interactive QUIC priority.
func OpenPortForwardTunnel(
	ctx context.Context,
	client *Client,
	nodeID string,
	targetHost string,
	targetPort int,
	ticket string,
) (net.Conn, error) {
	if client == nil {
		return nil, ErrNotConnected
	}
	host := portfwd.NormalizeHost(targetHost)
	if host == "" {
		host = "127.0.0.1"
	}
	if err := portfwd.ValidateTarget(host, targetPort, true); err != nil {
		return nil, err
	}
	tok := strings.TrimSpace(ticket)
	if tok == "" {
		return nil, errors.New("portfwd: ticket is required")
	}

	q := url.Values{}
	q.Set("ticket", tok)
	q.Set("target_host", host)
	q.Set("target_port", strconv.Itoa(targetPort))

	reqPath := "/api/portfwd/tunnel?" + q.Encode()
	trimmedNode := strings.TrimSpace(nodeID)
	if trimmedNode != "" &&
		!strings.EqualFold(trimmedNode, "local") &&
		!strings.EqualFold(trimmedNode, "self") &&
		(client.ServerHostID() == "" || !strings.EqualFold(trimmedNode, client.ServerHostID())) {
		reqPath = "/api/mesh/node/" + url.PathEscape(trimmedNode) + reqPath
	}

	conn, err := client.dialTransportWithPriority(ctx, meshconn.IrohStreamPriorityInteractive)
	if err != nil {
		return nil, err
	}
	opts := client.buildWSDialOptions("")
	return portfwd.ClientUpgrade(ctx, conn, reqPath, opts.Host, opts.Headers)
}

// PortForwardDialFunc returns a portfwd.TunnelDialFunc backed by client, minting
// a single-use 15s portfwd.ticket per accepted connection before upgrading the tunnel.
func PortForwardDialFunc(client *Client) portfwd.TunnelDialFunc {
	return func(ctx context.Context, spec kongproto.PortForwardSpec) (net.Conn, error) {
		if client == nil {
			return nil, ErrNotConnected
		}
		tkt, err := client.PortForwardTicket(ctx, spec.NodeID, spec.TargetHost, spec.TargetPort)
		if err != nil {
			return nil, err
		}
		host := tkt.TargetHost
		if host == "" {
			host = spec.TargetHost
		}
		port := tkt.TargetPort
		if port == 0 {
			port = spec.TargetPort
		}
		return OpenPortForwardTunnel(ctx, client, spec.NodeID, host, port, tkt.Ticket)
	}
}

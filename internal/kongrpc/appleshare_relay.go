package kongrpc

import (
	"context"
	"net"

	"kong/internal/kongproto"
	"kong/internal/transport/portfwd"
)

// OpenAppleShareRelay opens a stream to Kong on the client's Mac (a node
// client's node, through its server), which carries an Apple Screen Sharing
// session to that Mac's own Screen Sharing (appleshare.ServeRelay). The client
// must stay open while the stream is used.
func (c *Client) OpenAppleShareRelay(ctx context.Context) (net.Conn, error) {
	if c == nil {
		return nil, ErrNotConnected
	}
	conn, err := c.dialLane(ctx, kongproto.LaneInteractive)
	if err != nil {
		return nil, err
	}
	opts := c.buildWSDialOptions("")
	return portfwd.ClientUpgrade(ctx, conn, c.nodePathPrefix("")+kongproto.AppleShareRelayPath, opts.Host, opts.Headers, nil)
}

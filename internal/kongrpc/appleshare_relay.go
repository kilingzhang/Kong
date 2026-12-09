package kongrpc

import (
	"context"
	"net"

	"kong/internal/transport/meshconn"
	"kong/internal/transport/portfwd"
)

// OpenAppleShareRelay opens a stream to Kong on the connected Mac, which
// carries an Apple Screen Sharing session to that Mac's own Screen Sharing
// (appleshare.ServeRelay). The client must stay open while the stream is used.
func (c *Client) OpenAppleShareRelay(ctx context.Context) (net.Conn, error) {
	if c == nil {
		return nil, ErrNotConnected
	}
	conn, err := c.dialTransportWithPriority(ctx, meshconn.IrohStreamPriorityInteractive)
	if err != nil {
		return nil, err
	}
	opts := c.buildWSDialOptions("")
	return portfwd.ClientUpgrade(ctx, conn, "/api/appleshare/relay", opts.Host, opts.Headers)
}

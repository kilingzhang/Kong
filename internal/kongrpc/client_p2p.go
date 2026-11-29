package kongrpc

import (
	"context"

	"kong/internal/transport/p2p"
)

// ProbeP2P triggers an on-demand Iroh P2P status probe on the local Kong daemon.
func (c *Client) ProbeP2P(ctx context.Context, force bool) (p2p.ProbeResult, error) {
	var out p2p.ProbeResult
	_, err := c.Call(ctx, "p2p.probe", map[string]any{"force": force}, &out)
	return out, err
}

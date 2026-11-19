package kongd

import (
	"context"

	"kong/internal/kongd/p2p"
)

// ProbeP2P triggers an on-demand NAT/UPnP/IPv6 probe on the local Kong daemon.
func (c *Client) ProbeP2P(ctx context.Context, force bool) (p2p.ProbeResult, error) {
	var out p2p.ProbeResult
	_, err := c.Call(ctx, "p2p.probe", map[string]any{"force": force}, &out)
	return out, err
}

// AcceptP2POffer forwards an incoming iCloud PunchOffer to the local Kong daemon,
// which validates the HMAC, starts outbound UDP hole punching, and returns a signed PunchAnswer.
func (c *Client) AcceptP2POffer(ctx context.Context, offer p2p.PunchOffer, punchToken string) (p2p.PunchAnswer, error) {
	var out p2p.PunchAnswer
	_, err := c.Call(ctx, "p2p.accept_offer", map[string]any{
		"offer":       offer,
		"punch_token": punchToken,
	}, &out)
	return out, err
}

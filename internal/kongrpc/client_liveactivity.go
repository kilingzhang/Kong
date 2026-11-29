package kongrpc

import "context"

// RegisterLiveActivity registers or updates an iOS device's ActivityKit push
// tokens on this kongd server over the active authenticated connection.
func (c *Client) RegisterLiveActivity(ctx context.Context, in LiveActivityRegisterInput) error {
	_, err := c.Call(ctx, "liveactivity.register", in, nil)
	return err
}

// UnregisterLiveActivity clears an ended Live Activity push token (or removes
// the device's push-to-start token) from this kongd server.
func (c *Client) UnregisterLiveActivity(ctx context.Context, in LiveActivityUnregisterInput) error {
	_, err := c.Call(ctx, "liveactivity.unregister", in, nil)
	return err
}

// LiveActivityStatus returns the server's Live Activity push registration and
// relay delivery status.
func (c *Client) LiveActivityStatus(ctx context.Context) (LiveActivityStatusOutput, error) {
	var out LiveActivityStatusOutput
	_, err := c.Call(ctx, "liveactivity.status", nil, &out)
	return out, err
}

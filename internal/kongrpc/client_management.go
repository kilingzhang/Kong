package kongrpc

import (
	"context"
	"encoding/json"
	"kong/internal/kongproto"
)

func (c *Client) management(ctx context.Context, method string, body, out any) error {
	raw, err := c.CallRaw(ctx, "management."+method, body)
	if err != nil {
		return err
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (c *Client) rememberStatus(st kongproto.ServerStatus) { c.mu.Lock(); c.status = st; c.mu.Unlock() }

func (c *Client) GetStatus(ctx context.Context) (kongproto.ServerStatus, error) {
	var st kongproto.ServerStatus
	err := c.management(ctx, "status", nil, &st)
	if err == nil {
		c.rememberStatus(st)
	}
	return st, err
}

func (c *Client) ServerStatus(ctx context.Context) (kongproto.ServerStatus, error) {
	var st kongproto.ServerStatus
	err := c.Call(ctx, "server.status", nil, &st)
	if err == nil {
		c.rememberStatus(st)
	}
	return st, err
}

func (c *Client) UpdateSettings(ctx context.Context, v kongproto.ServerSettings) (kongproto.ServerStatus, error) {
	var st kongproto.ServerStatus
	err := c.management(ctx, "settings.update", v, &st)
	if err == nil {
		c.rememberStatus(st)
	}
	return st, err
}

func (c *Client) Login(ctx context.Context) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	err := c.management(ctx, "network.login", nil, &out)
	return out.URL, err
}

func (c *Client) Logout(ctx context.Context) error {
	return c.management(ctx, "network.logout", nil, nil)
}

// Devices returns the user's devices list as this device holds it.
func (c *Client) Devices(ctx context.Context) (kongproto.DevicesListOutput, error) {
	var out kongproto.DevicesListOutput
	err := c.Call(ctx, kongproto.DevicesListMethod, nil, &out)
	return out, err
}

// DevicesLink makes a one-time link for another device to join with.
func (c *Client) DevicesLink(ctx context.Context) (kongproto.DevicesLink, error) {
	var out kongproto.DevicesLink
	err := c.Call(ctx, kongproto.DevicesLinkMethod, nil, &out)
	return out, err
}

// DevicesLinkCancel closes the open link.
func (c *Client) DevicesLinkCancel(ctx context.Context) error {
	return c.Call(ctx, kongproto.DevicesLinkCancelMethod, nil, nil)
}

// DevicesAskStart asks a nearby device to add this one; it returns once the
// number is known.
func (c *Client) DevicesAskStart(ctx context.Context, card kongproto.NodeCard) (kongproto.DevicesAskOutgoing, error) {
	var out kongproto.DevicesAskOutgoing
	err := c.Call(ctx, kongproto.DevicesAskStartMethod, kongproto.DevicesAskStartInput{Card: card}, &out)
	return out, err
}

// DevicesAskWait waits a while for the answer to an ask.
func (c *Client) DevicesAskWait(ctx context.Context, id string) (kongproto.DevicesAskOutgoing, error) {
	var out kongproto.DevicesAskOutgoing
	err := c.Call(ctx, kongproto.DevicesAskWaitMethod, kongproto.DevicesAskIDInput{ID: id}, &out)
	return out, err
}

// DevicesAskCancel stops asking.
func (c *Client) DevicesAskCancel(ctx context.Context, id string) error {
	return c.Call(ctx, kongproto.DevicesAskCancelMethod, kongproto.DevicesAskIDInput{ID: id}, nil)
}

// DevicesAsks returns the questions on this device and the asks it sent.
func (c *Client) DevicesAsks(ctx context.Context) (kongproto.DevicesAsks, error) {
	var out kongproto.DevicesAsks
	err := c.Call(ctx, kongproto.DevicesAskListMethod, nil, &out)
	return out, err
}

// DevicesAskAnswer adds the device that asks, or turns it away.
func (c *Client) DevicesAskAnswer(ctx context.Context, in kongproto.DevicesAskAnswerInput) (kongproto.DevicesAsks, error) {
	var out kongproto.DevicesAsks
	err := c.Call(ctx, kongproto.DevicesAskAnswerMethod, in, &out)
	return out, err
}

// DevicesJoin makes the server join the user's devices of another device.
func (c *Client) DevicesJoin(ctx context.Context, in kongproto.DevicesJoinInput) (kongproto.DevicesListOutput, error) {
	var out kongproto.DevicesListOutput
	err := c.Call(ctx, kongproto.DevicesJoinMethod, in, &out)
	return out, err
}

// DevicesRemove removes a device from the user's devices.
func (c *Client) DevicesRemove(ctx context.Context, device string) (kongproto.DevicesChangeOutput, error) {
	var out kongproto.DevicesChangeOutput
	err := c.Call(ctx, kongproto.DevicesRemoveMethod, kongproto.DevicesRemoveInput{Device: device}, &out)
	return out, err
}

// DevicesAdd adds back a device the user's account vouches for.
func (c *Client) DevicesAdd(ctx context.Context, device string) (kongproto.DevicesChangeOutput, error) {
	var out kongproto.DevicesChangeOutput
	err := c.Call(ctx, kongproto.DevicesAddMethod, kongproto.DevicesAddInput{Device: device}, &out)
	return out, err
}

// DevicesRename renames a device of the user's devices.
func (c *Client) DevicesRename(ctx context.Context, device, name string) (kongproto.DevicesChangeOutput, error) {
	var out kongproto.DevicesChangeOutput
	err := c.Call(ctx, kongproto.DevicesRenameMethod, kongproto.DevicesRenameInput{Device: device, Name: name}, &out)
	return out, err
}

func (c *Client) UpdateClientPreferences(ctx context.Context, label string, remoteControl bool) (kongproto.ServerStatus, error) {
	id := c.id
	var st kongproto.ServerStatus
	err := c.management(ctx, "client.preferences", kongproto.ClientPreferences{ClientID: id, Label: label, RemoteControl: remoteControl}, &st)
	if err == nil {
		c.mu.Lock()
		c.opts.RemoteControl = remoteControl
		c.opts.ClientLabel = label
		c.status = st
		c.mu.Unlock()
	}
	return st, err
}

func (c *Client) AckCommand(ctx context.Context, id string, commandErr error) error {
	clientID := c.id
	message := ""
	if commandErr != nil {
		message = commandErr.Error()
	}
	return c.management(ctx, "command.ack", map[string]string{"id": id, "client_id": clientID, "error": message}, nil)
}

func (c *Client) ListHosts(ctx context.Context) (kongproto.HostsListOutput, error) {
	var out kongproto.HostsListOutput
	err := c.Call(ctx, "hosts.list", nil, &out)
	return out, err
}

func (c *Client) PutHost(ctx context.Context, host kongproto.HostRecord) (kongproto.HostsPutOutput, error) {
	var out kongproto.HostsPutOutput
	err := c.Call(ctx, "hosts.put", kongproto.HostsPutInput{Host: host}, &out)
	return out, err
}

func (c *Client) RemoveHost(ctx context.Context, id, label string) (kongproto.HostsRemoveOutput, error) {
	var out kongproto.HostsRemoveOutput
	err := c.Call(ctx, "hosts.remove", kongproto.HostsRemoveInput{ID: id, Label: label}, &out)
	return out, err
}

func (c *Client) DiscoverHosts(ctx context.Context) (kongproto.HostsDiscoverOutput, error) {
	var out kongproto.HostsDiscoverOutput
	err := c.Call(ctx, "hosts.discover", nil, &out)
	if out.Hosts == nil {
		out.Hosts = []kongproto.DiscoveredHost{}
	}
	return out, err
}

// SyncICloudMesh asks kongd to republish this host's iCloud card now and
// read the account's devices.
func (c *Client) SyncICloudMesh(ctx context.Context) error {
	return c.management(ctx, "icloud.sync", nil, nil)
}

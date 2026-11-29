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
	_, err := c.Call(ctx, "server.status", nil, &st)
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

func (c *Client) CreatePairing(ctx context.Context) (kongproto.PairingInfo, error) {
	var out kongproto.PairingInfo
	err := c.management(ctx, "pairing.create", nil, &out)
	return out, err
}

func (c *Client) CancelPairing(ctx context.Context) error {
	return c.management(ctx, "pairing.cancel", nil, nil)
}

func (c *Client) ListPairedClients(ctx context.Context) ([]kongproto.PairedClientSummary, error) {
	var out struct {
		Clients []kongproto.PairedClientSummary `json:"clients"`
	}
	err := c.management(ctx, "pairing.list", nil, &out)
	return out.Clients, err
}

func (c *Client) RevokePairedClient(ctx context.Context, id string) ([]kongproto.PairedClientSummary, error) {
	var out struct {
		Revoked bool                            `json:"revoked"`
		Clients []kongproto.PairedClientSummary `json:"clients"`
	}
	err := c.management(ctx, "pairing.revoke", map[string]string{"id": id}, &out)
	return out.Clients, err
}

func (c *Client) MintPairedClient(ctx context.Context, label string) (string, kongproto.PairedClientSummary, error) {
	var out struct {
		Token  string                        `json:"token"`
		Client kongproto.PairedClientSummary `json:"client"`
	}
	err := c.management(ctx, "pairing.mint", map[string]string{"label": label}, &out)
	return out.Token, out.Client, err
}

func (c *Client) UpdateClientPreferences(ctx context.Context, label string, remoteControl bool) (kongproto.ServerStatus, error) {
	c.mu.Lock()
	id := c.clientID
	c.mu.Unlock()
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
	c.mu.Lock()
	clientID := c.clientID
	c.mu.Unlock()
	message := ""
	if commandErr != nil {
		message = commandErr.Error()
	}
	return c.management(ctx, "command.ack", map[string]string{"id": id, "client_id": clientID, "error": message}, nil)
}

func (c *Client) ListHosts(ctx context.Context) (kongproto.HostsListOutput, error) {
	var out kongproto.HostsListOutput
	_, err := c.Call(ctx, "hosts.list", nil, &out)
	return out, err
}

func (c *Client) PutHost(ctx context.Context, host kongproto.HostRecord) (kongproto.HostsPutOutput, error) {
	var out kongproto.HostsPutOutput
	_, err := c.Call(ctx, "hosts.put", kongproto.HostsPutInput{Host: host}, &out)
	return out, err
}

func (c *Client) RemoveHost(ctx context.Context, id, label string) (kongproto.HostsRemoveOutput, error) {
	var out kongproto.HostsRemoveOutput
	_, err := c.Call(ctx, "hosts.remove", kongproto.HostsRemoveInput{ID: id, Label: label}, &out)
	return out, err
}

func (c *Client) PairHost(ctx context.Context, in kongproto.HostsPairInput) (kongproto.HostsPutOutput, error) {
	var out kongproto.HostsPutOutput
	_, err := c.Call(ctx, "hosts.pair", in, &out)
	return out, err
}

func (c *Client) DiscoverHosts(ctx context.Context) (kongproto.HostsDiscoverOutput, error) {
	var out kongproto.HostsDiscoverOutput
	_, err := c.Call(ctx, "hosts.discover", nil, &out)
	if out.Hosts == nil {
		out.Hosts = []kongproto.DiscoveredHost{}
	}
	return out, err
}

// SyncICloudMesh asks kongd to immediately republish this host's iCloud mesh
// card and re-evaluate pending peer credential grants.
func (c *Client) SyncICloudMesh(ctx context.Context) error {
	return c.management(ctx, "icloud.sync", nil, nil)
}

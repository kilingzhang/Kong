package kongd

import (
	"context"
	"encoding/json"
	"strings"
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

func (c *Client) rememberStatus(st ServerStatus) { c.mu.Lock(); c.status = st; c.mu.Unlock() }

func (c *Client) GetStatus(ctx context.Context) (ServerStatus, error) {
	var st ServerStatus
	err := c.management(ctx, "status", nil, &st)
	if err == nil {
		c.rememberStatus(st)
	}
	return st, err
}

func (c *Client) ServerStatus(ctx context.Context) (ServerStatus, error) {
	var st ServerStatus
	_, err := c.Call(ctx, "server.status", nil, &st)
	if err == nil {
		c.rememberStatus(st)
	}
	return st, err
}

func (c *Client) UpdateSettings(ctx context.Context, v ServerSettings) (ServerStatus, error) {
	var st ServerStatus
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

func (c *Client) RenameTailnet(ctx context.Context, hostname string) (ServerStatus, error) {
	var st ServerStatus
	err := c.management(ctx, "network.rename", map[string]string{"hostname": hostname}, &st)
	if err == nil {
		c.rememberStatus(st)
	}
	return st, err
}

func (c *Client) CreatePairing(ctx context.Context) (PairingInfo, error) {
	var out PairingInfo
	err := c.management(ctx, "pairing.create", nil, &out)
	return out, err
}

func (c *Client) CancelPairing(ctx context.Context) error {
	return c.management(ctx, "pairing.cancel", nil, nil)
}

func (c *Client) ListPairedClients(ctx context.Context) ([]PairedClientSummary, error) {
	var out struct {
		Clients []PairedClientSummary `json:"clients"`
	}
	err := c.management(ctx, "pairing.list", nil, &out)
	return out.Clients, err
}

func (c *Client) RevokePairedClient(ctx context.Context, id string) ([]PairedClientSummary, error) {
	var out struct {
		Revoked bool                  `json:"revoked"`
		Clients []PairedClientSummary `json:"clients"`
	}
	err := c.management(ctx, "pairing.revoke", map[string]string{"id": id}, &out)
	return out.Clients, err
}

func (c *Client) MintPairedClient(ctx context.Context, label string) (string, PairedClientSummary, error) {
	var out struct {
		Token  string              `json:"token"`
		Client PairedClientSummary `json:"client"`
	}
	err := c.management(ctx, "pairing.mint", map[string]string{"label": label}, &out)
	return out.Token, out.Client, err
}

// EnsureICloudMeshClient returns the connectivity-only iCloud Mesh credential.
// Desktop viewing and control use a separate explicit desktop pairing flow.
func (c *Client) EnsureICloudMeshClient(ctx context.Context, existingID string) (string, PairedClientSummary, error) {
	return c.EnsureICloudMeshClientForAccount(ctx, existingID, "")
}

// EnsureICloudMeshClientForAccount requests the connectivity-only credential
// for an observed Apple Account. Kongd resolves the authoritative current
// account and uses this value only to reject a stale caller.
func (c *Client) EnsureICloudMeshClientForAccount(
	ctx context.Context,
	existingID string,
	accountScope string,
) (string, PairedClientSummary, error) {
	var out struct {
		Token  string              `json:"token"`
		Client PairedClientSummary `json:"client"`
	}
	body := map[string]string{
		"label":   "iCloud Mesh",
		"purpose": PairingPurposeICloud,
	}
	if existingID != "" {
		body["existing_id"] = existingID
	}
	body["account_scope"] = strings.TrimSpace(accountScope)
	err := c.management(ctx, "pairing.mint", body, &out)
	return out.Token, out.Client, err
}

func (c *Client) UpdateClientPreferences(ctx context.Context, label string, remoteControl bool) (ServerStatus, error) {
	c.mu.Lock()
	id := c.clientID
	c.mu.Unlock()
	var st ServerStatus
	err := c.management(ctx, "client.preferences", ClientPreferences{ClientID: id, Label: label, RemoteControl: remoteControl}, &st)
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

func (c *Client) ListHosts(ctx context.Context) (HostsListOutput, error) {
	var out HostsListOutput
	_, err := c.Call(ctx, "hosts.list", nil, &out)
	return out, err
}

func (c *Client) PutHost(ctx context.Context, host HostRecord) (HostsPutOutput, error) {
	var out HostsPutOutput
	_, err := c.Call(ctx, "hosts.put", HostsPutInput{Host: host}, &out)
	return out, err
}

func (c *Client) ApplyRegistryHost(ctx context.Context, host HostRecord, supportsRelay bool) (HostsPutOutput, error) {
	var out HostsPutOutput
	_, err := c.Call(ctx, "hosts.apply_registry", HostsApplyRegistryInput{
		Host:          host,
		SupportsRelay: supportsRelay,
	}, &out)
	return out, err
}

func (c *Client) RemoveHost(ctx context.Context, id, label string) (HostsRemoveOutput, error) {
	var out HostsRemoveOutput
	_, err := c.Call(ctx, "hosts.remove", HostsRemoveInput{ID: id, Label: label}, &out)
	return out, err
}

func (c *Client) PairHost(ctx context.Context, in HostsPairInput) (HostsPutOutput, error) {
	var out HostsPutOutput
	_, err := c.Call(ctx, "hosts.pair", in, &out)
	return out, err
}

func (c *Client) DiscoverHosts(ctx context.Context) (HostsDiscoverOutput, error) {
	var out HostsDiscoverOutput
	_, err := c.Call(ctx, "hosts.discover", nil, &out)
	if out.Hosts == nil {
		out.Hosts = []DiscoveredHost{}
	}
	return out, err
}

// SyncICloudMesh asks kongd to immediately republish this host's iCloud mesh
// card and re-evaluate pending peer credential grants.
func (c *Client) SyncICloudMesh(ctx context.Context) error {
	return c.management(ctx, "icloud.sync", nil, nil)
}

// SyncICloudMeshSecrets wakes kongd to re-evaluate pending peer credential
// requests and seal any missing HPKE grants without republishing this host's
// own CloudKit card (preventing silent-push bounce loops).
func (c *Client) SyncICloudMeshSecrets(ctx context.Context) error {
	return c.management(ctx, "icloud.sync", map[string]bool{"secrets_only": true}, nil)
}

package kongd

import (
	"context"
	"kong/internal/kongd/sshagent"
	"kong/internal/kongd/sshconfig"
)

type SSHAgentsListInput struct {
	CustomPaths []string `json:"custom_paths,omitempty"`
}

type SSHAgentsListOutput struct {
	Agents []sshagent.AgentInfo `json:"agents"`
}

type SSHConfigHostsInput struct {
	ConfigPath string `json:"config_path,omitempty"`
}

type SSHConfigHostsOutput struct {
	Hosts []sshconfig.DiscoveredHost `json:"hosts"`
}

type SSHConfigCapabilitiesInput struct {
	ConfigPath string `json:"config_path,omitempty"`
}

type SSHSetTermGuardInput struct {
	ConfigPath string `json:"config_path,omitempty"`
	Enabled    bool   `json:"enabled"`
}

func (c *Client) ListSSHAgents(ctx context.Context, customPaths ...string) ([]sshagent.AgentInfo, error) {
	var out SSHAgentsListOutput
	_, err := c.Call(ctx, "ssh.agents.list", SSHAgentsListInput{CustomPaths: customPaths}, &out)
	return out.Agents, err
}

func (c *Client) DiscoverSSHConfigHosts(ctx context.Context, configPath string) ([]sshconfig.DiscoveredHost, error) {
	var out SSHConfigHostsOutput
	_, err := c.Call(ctx, "ssh.config.hosts", SSHConfigHostsInput{ConfigPath: configPath}, &out)
	return out.Hosts, err
}

func (c *Client) SSHClientCapabilities(ctx context.Context, configPath string) (sshconfig.ClientCapabilities, error) {
	var out sshconfig.ClientCapabilities
	_, err := c.Call(ctx, "ssh.config.capabilities", SSHConfigCapabilitiesInput{ConfigPath: configPath}, &out)
	return out, err
}

func (c *Client) SetSSHTermGuard(ctx context.Context, enabled bool, configPath string) (sshconfig.ClientCapabilities, error) {
	var out sshconfig.ClientCapabilities
	_, err := c.Call(ctx, "ssh.config.set_term_guard", SSHSetTermGuardInput{
		ConfigPath: configPath,
		Enabled:    enabled,
	}, &out)
	return out, err
}

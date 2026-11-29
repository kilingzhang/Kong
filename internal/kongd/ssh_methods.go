//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/sshagent"
	"kong/internal/transport/sshconfig"
)

func (s *Server) registerSSHMethods() {
	s.RegisterMethod("ssh.agents.list", "Probe local and third-party SSH agent sockets on demand.", false, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Inspecting SSH agents requires an authenticated device.")
		}
		var in kongrpc.SSHAgentsListInput
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		agents := sshagent.Discover(ctx, in.CustomPaths...)
		if agents == nil {
			agents = []sshagent.AgentInfo{}
		}
		return kongrpc.SSHAgentsListOutput{Agents: agents}, nil
	})

	s.RegisterMethod("ssh.config.hosts", "Discover concrete SSH host aliases from ~/.ssh/config and Include files.", false, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Inspecting ~/.ssh/config requires an authenticated device.")
		}
		var in kongrpc.SSHConfigHostsInput
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		hosts, err := sshconfig.DiscoverHosts(ctx, in.ConfigPath)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		if hosts == nil {
			hosts = []sshconfig.DiscoveredHost{}
		}
		return kongrpc.SSHConfigHostsOutput{Hosts: hosts}, nil
	})

	s.RegisterMethod("ssh.config.capabilities", "Detect local OpenSSH client version, SetEnv support, and TERM guard state.", false, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Inspecting OpenSSH capabilities requires an authenticated device.")
		}
		var in kongrpc.SSHConfigCapabilitiesInput
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		caps := sshconfig.DetectClientCapabilities(ctx, in.ConfigPath)
		return caps, nil
	})

	s.RegisterMethod("ssh.config.set_term_guard", "Enable or disable the opt-in TERM=xterm-256color guard in ~/.ssh/config.", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Modifying ~/.ssh/config requires an authenticated device.")
		}
		var in kongrpc.SSHSetTermGuardInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid ssh.config.set_term_guard payload")
		}
		caps := sshconfig.DetectClientCapabilities(ctx, in.ConfigPath)
		if in.Enabled && caps.Available && !caps.SupportsSetEnv {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 400, "Local OpenSSH client is older than 7.8 and does not support SetEnv.")
		}
		if err := sshconfig.SetTermFallbackGuard(in.ConfigPath, in.Enabled); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		return sshconfig.DetectClientCapabilities(ctx, in.ConfigPath), nil
	})
}

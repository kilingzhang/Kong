//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"

	"kong/internal/kongd/sshagent"
	"kong/internal/kongd/sshconfig"
)

func (s *Server) registerSSHMethods() {
	s.RegisterMethod("ssh.agents.list", "Probe local and third-party SSH agent sockets on demand.", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !sameUserManagement(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Inspecting local SSH agents requires same-user local privileges.")
		}
		var in SSHAgentsListInput
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		agents := sshagent.Discover(ctx, in.CustomPaths...)
		if agents == nil {
			agents = []sshagent.AgentInfo{}
		}
		return SSHAgentsListOutput{Agents: agents}, nil
	})

	s.RegisterMethod("ssh.config.hosts", "Discover concrete SSH host aliases from ~/.ssh/config and Include files.", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !sameUserManagement(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Inspecting local ~/.ssh/config requires same-user local privileges.")
		}
		var in SSHConfigHostsInput
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		hosts, err := sshconfig.DiscoverHosts(ctx, in.ConfigPath)
		if err != nil {
			return nil, NewAPIError(ErrCodeInternal, 500, err.Error())
		}
		if hosts == nil {
			hosts = []sshconfig.DiscoveredHost{}
		}
		return SSHConfigHostsOutput{Hosts: hosts}, nil
	})

	s.RegisterMethod("ssh.config.capabilities", "Detect local OpenSSH client version, SetEnv support, and TERM guard state.", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !sameUserManagement(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Inspecting local OpenSSH capabilities requires same-user local privileges.")
		}
		var in SSHConfigCapabilitiesInput
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		caps := sshconfig.DetectClientCapabilities(ctx, in.ConfigPath)
		return caps, nil
	})

	s.RegisterMethod("ssh.config.set_term_guard", "Enable or disable the opt-in TERM=xterm-256color guard in ~/.ssh/config.", true, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !sameUserManagement(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Modifying ~/.ssh/config requires same-user local privileges.")
		}
		var in SSHSetTermGuardInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid ssh.config.set_term_guard payload")
		}
		caps := sshconfig.DetectClientCapabilities(ctx, in.ConfigPath)
		if in.Enabled && caps.Available && !caps.SupportsSetEnv {
			return nil, NewAPIError(ErrCodeRefused, 400, "Local OpenSSH client is older than 7.8 and does not support SetEnv.")
		}
		if err := sshconfig.SetTermFallbackGuard(in.ConfigPath, in.Enabled); err != nil {
			return nil, NewAPIError(ErrCodeInternal, 500, err.Error())
		}
		return sshconfig.DetectClientCapabilities(ctx, in.ConfigPath), nil
	})
}

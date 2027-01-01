//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/steplock"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

// remoteExecPeerGrace is added to the command timeout before the calling side
// gives up on the peer, so the target's own timeout result wins the race.
const remoteExecPeerGrace = 15 * time.Second

// remoteExecPrincipalKey carries the RPC principal into the remote_exec tool
// handler, which the gateway calls without one.
type remoteExecPrincipalKey struct{}

// remoteExecArgs is the remote_exec tool input plus the target device.
type remoteExecArgs struct {
	kongproto.RemoteExecInput
	Host string `json:"host,omitempty"`
}

// remoteExecPlanner decides where a remote_exec call runs. It is a plain value
// so tests can supply their own device list and peer lookup.
type remoteExecPlanner struct {
	selfID  string
	devices func() []remoteExecDevice
	peerFor func(nodeID string) (*kongrpc.Client, bool)
}

// resolve returns the target device and whether it is this server itself.
func (p remoteExecPlanner) resolve(host string) (remoteExecDevice, bool, error) {
	want := normalizeRemoteExecHost(host)
	selfID := normalizeRemoteExecHost(p.selfID)
	if want == "" || want == "self" || want == "local" || want == selfID {
		return remoteExecDevice{ID: p.selfID, HostID: p.selfID, Self: true}, true, nil
	}
	if p.devices == nil {
		return remoteExecDevice{}, false, errRemoteExecDeviceNotFound
	}
	device, err := resolveRemoteExecDevice(p.devices(), host)
	if err != nil {
		return remoteExecDevice{}, false, err
	}
	return device, device.Self, nil
}

// peer returns the live Kong connection to the device, trying its record ID
// first and then its host ID.
func (p remoteExecPlanner) peer(device remoteExecDevice) (*kongrpc.Client, bool) {
	if p.peerFor == nil {
		return nil, false
	}
	if cli, ok := p.peerFor(device.ID); ok && cli != nil {
		return cli, true
	}
	cli, ok := p.peerFor(device.HostID)
	return cli, ok && cli != nil
}

func (s *Server) remoteExecPlanner() remoteExecPlanner {
	s.mu.Lock()
	selfID := s.hostID
	s.mu.Unlock()
	var peerFor func(string) (*kongrpc.Client, bool)
	if s.transports.peerHub != nil {
		peerFor = s.transports.peerHub.PeerClient
	}
	return remoteExecPlanner{selfID: selfID, devices: s.remoteExecDevices, peerFor: peerFor}
}

// isRemoteExecInvoke reports whether a capability.invoke request names the
// remote_exec tool, by name or by domain and action.
func isRemoteExecInvoke(req agentproto.CapabilityInvokeRequest) bool {
	if req.Name == ctrlmcp.ToolRemoteExec {
		return true
	}
	return normalizeRemoteExecHost(req.Domain) == "remote" && normalizeRemoteExecHost(req.Action) == "exec"
}

// handleRemoteExecCapability is the remote_exec tool for both the kong CLI and
// agent sessions. A session gets a smaller default output cap than the CLI.
func (s *Server) handleRemoteExecCapability(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
	var in remoteExecArgs
	if len(args) > 0 {
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, err
		}
	}
	defaultMax := kongproto.RemoteExecCLIDefaultOutputBytes
	if caller.SessionID != "" {
		defaultMax = kongproto.RemoteExecSessionDefaultOutputBytes
		if err := s.remoteExecSessionCheck(caller.SessionID, args); err != nil {
			s.auditRemoteExecSessionDenied(caller.SessionID, err)
			return nil, err
		}
	}
	resolved, err := in.RemoteExecInput.Resolve(defaultMax)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	plan := s.remoteExecPlanner()
	device, local, err := plan.resolve(in.Host)
	if err != nil {
		return nil, remoteExecDeviceError(err, in.Host)
	}
	method, lock := remoteExecMethod, (*steplock.Lock)(nil)
	if s.takesOwnStep(caller.SessionID) {
		method = remoteLookMethod
		if lock = s.agent.StepLock(caller.SessionID); lock == nil {
			lock = onlyLook()
		}
	}
	if local {
		out, apiErr := s.runRemoteExecHere(ctx, remoteExecCallerFromContext(ctx, caller.SessionID), resolved, lock)
		if apiErr != nil {
			return nil, apiErr
		}
		return json.Marshal(out)
	}
	return s.runRemoteExecOnPeer(ctx, plan, device, method, in.RemoteExecInput, resolved)
}

// takesOwnStep reports a session that takes a step of its bot's own work.
// Nobody asked for that work, so its commands on other devices only look.
func (s *Server) takesOwnStep(sessionID string) bool {
	if s.agent == nil || sessionID == "" {
		return false
	}
	sess, _, ok := s.agent.FindSessionAny(sessionID)
	return ok && sess.IsOwnStep()
}

// remoteExecCallerFromContext names the caller of the remote_exec tool. The
// RPC path attaches its principal to the context. A call made directly by an
// agent session of this device has no principal there and is a local caller.
func remoteExecCallerFromContext(ctx context.Context, sessionID string) remoteExecCaller {
	principal, _ := ctx.Value(remoteExecPrincipalKey{}).(kongproto.Principal)
	if strings.TrimSpace(principal.Kind) == "" {
		principal = kongproto.Principal{Kind: kongproto.PrincipalKindLocal, Transport: "internal"}
	}
	return newRemoteExecCaller(principal, sessionID)
}

// remoteExecSessionCheck applies the session write policy inside the handler
// too, because a session-bound InvokeCapability call from the stdio MCP bridge
// reaches tool handlers without the gateway's target check.
func (s *Server) remoteExecSessionCheck(sessionID string, args json.RawMessage) error {
	if s.agent == nil {
		return kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "caller session not found")
	}
	sess, _, ok := s.agent.FindSessionAny(sessionID)
	if !ok {
		return kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "caller session not found")
	}
	return ctrlmcp.CheckSessionCapabilityAccess(ctrlmcp.ToolRemoteExec, agentproto.CapabilityRiskWrite, &sess, args)
}

func (s *Server) runRemoteExecOnPeer(ctx context.Context, plan remoteExecPlanner, device remoteExecDevice, method string, in kongproto.RemoteExecInput, resolved kongproto.ResolvedRemoteExec) (json.RawMessage, error) {
	name := firstNonEmptyTrimmed(pathfmt.DisplayHostLabel(device.Label), device.ID)
	if device.Removed {
		return nil, removedDeviceError(name)
	}
	cli, ok := plan.peer(device)
	if !ok {
		if s.devicesList().selfRemoved() {
			return nil, peerUnreachableError(true, false, false, name)
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, fmt.Sprintf("device %q is not connected right now", device.name()))
	}
	// Send the resolved limits so the peer applies this caller's output cap
	// instead of its own default.
	in.MaxOutputBytes = resolved.MaxOutputBytes
	in.TimeoutMs = int(resolved.Timeout / time.Millisecond)
	var out kongproto.RemoteExecOutput
	if err := cli.Call(ctx, method, in, &out); err != nil {
		return nil, remoteExecPeerError(device.name(), err)
	}
	return json.Marshal(out)
}

func remoteExecPeerError(device string, err error) error {
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) {
		if apiErr.Code == kongproto.ErrCodeUnsupportedByPeer {
			return kongproto.NewAPIError(kongproto.ErrCodeNotSupported, 501,
				fmt.Sprintf("device %q runs a Kong version without remote command execution; update Kong on that device", device))
		}
		return kongproto.NewAPIError(apiErr.Code, apiErr.Status, fmt.Sprintf("device %q: %s", device, apiErr.Message))
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return kongproto.NewAPIError(kongproto.ErrCodeTimeout, 408, fmt.Sprintf("device %q did not answer in time", device))
	}
	return kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, fmt.Sprintf("device %q: %v", device, err))
}

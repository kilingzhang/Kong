//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"kong/internal/agentsvc/steplock"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
)

const (
	remoteExecMethod = "remote.exec"
	// remoteLookMethod is remote.exec for a command that may only look. It is a
	// method of its own, so a computer that does not know the lock refuses the
	// command and does not run it without.
	remoteLookMethod        = "remote.look"
	remoteExecLogCommandMax = 300
)

// Results of a remote.exec entry in the remote access audit log.
const (
	remoteExecAuditEvent   = "remote.exec"
	remoteExecAuditOK      = "ok"
	remoteExecAuditError   = "error"
	remoteExecAuditTimeout = "timeout"
	remoteExecAuditDenied  = "denied"
)

var (
	errRemoteExecDeviceRequired  = errors.New("device is required")
	errRemoteExecDeviceNotFound  = errors.New("device is not a known Kong device")
	errRemoteExecDeviceAmbiguous = errors.New("device name matches more than one Kong device")
)

func normalizeRemoteExecHost(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func (s *Server) registerRemoteExecMethods() {
	s.RegisterMethod(remoteExecMethod, s.handleRemoteExec)
	s.RegisterMethod(remoteLookMethod, s.handleRemoteLook)
}

func (s *Server) handleRemoteExec(ctx context.Context, principal kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	return s.remoteExecCall(ctx, principal, payload, nil)
}

// handleRemoteLook runs a command that changes nothing on this device.
func (s *Server) handleRemoteLook(ctx context.Context, principal kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	return s.remoteExecCall(ctx, principal, payload, onlyLook())
}

// onlyLook is a lock without a folder to write in.
func onlyLook() *steplock.Lock {
	home, _ := os.UserHomeDir()
	lock := steplock.New(home)
	return &lock
}

func (s *Server) remoteExecCall(ctx context.Context, principal kongproto.Principal, payload json.RawMessage, lock *steplock.Lock) (any, *kongproto.APIError) {
	if apiErr := yourDeviceRequired(principal); apiErr != nil {
		return nil, apiErr
	}
	var in kongproto.RemoteExecInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid remote.exec input: "+err.Error())
	}
	resolved, err := in.Resolve(kongproto.RemoteExecCLIDefaultOutputBytes)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	out, apiErr := s.runRemoteExecHere(ctx, newRemoteExecCaller(principal, ""), resolved, lock)
	if apiErr != nil {
		return nil, apiErr
	}
	return out, nil
}

// runRemoteExecHere executes an already authorized command on this device and
// attaches the device identity and the audit log line. lock holds the command
// to its folders, nil for one that may do what the user may.
func (s *Server) runRemoteExecHere(ctx context.Context, caller remoteExecCaller, resolved kongproto.ResolvedRemoteExec, lock *steplock.Lock) (kongproto.RemoteExecOutput, *kongproto.APIError) {
	if err := ctx.Err(); err != nil {
		return kongproto.RemoteExecOutput{ExitCode: -1}, remoteExecCallError(ctx, err)
	}
	out, err := runRemoteExec(ctx, resolved, s.remoteExecBaseEnv(ctx), lock)
	if err != nil {
		apiErr := remoteExecCallError(ctx, err)
		s.recordRemoteExec(caller, resolved, out, remoteExecAuditError, apiErr.Message)
		return out, apiErr
	}
	s.mu.Lock()
	out.HostID = s.hostID
	out.HostLabel = s.currentHostLabelLocked()
	s.mu.Unlock()
	s.recordRemoteExec(caller, resolved, out, remoteExecAuditResult(out), "")
	return out, nil
}

// remoteExecCaller identifies who asked this device to run a command. It is
// what the daemon log and the remote access audit record about a run.
type remoteExecCaller struct {
	Principal kongproto.Principal
	SessionID string
}

func newRemoteExecCaller(principal kongproto.Principal, sessionID string) remoteExecCaller {
	return remoteExecCaller{Principal: principal, SessionID: strings.TrimSpace(sessionID)}
}

// label names the caller in the daemon log.
func (c remoteExecCaller) label() string {
	if c.SessionID != "" {
		return "session:" + c.SessionID
	}
	if isPrincipalLocal(c.Principal) {
		return "local"
	}
	if label := strings.TrimSpace(c.Principal.Display); label != "" {
		return label
	}
	if key := principalDeviceKey(c.Principal); key != "" {
		return shortDeviceKey(key)
	}
	if kind := strings.TrimSpace(c.Principal.Kind); kind != "" {
		return kind
	}
	return "unknown"
}

func remoteExecCallError(ctx context.Context, err error) *kongproto.APIError {
	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return kongproto.NewAPIError(kongproto.ErrCodeTimeout, 408, "remote command deadline exceeded")
		}
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "remote command was cancelled")
	}
	return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
}

// remoteExecBaseEnv gives the command the same environment Kong gives the
// agent runtimes it starts, including the PATH of a login shell.
func (s *Server) remoteExecBaseEnv(ctx context.Context) []string {
	if s.agent == nil {
		return os.Environ()
	}
	env, _ := s.agent.BuildBaseEnvironment(ctx)
	if len(env) == 0 {
		return os.Environ()
	}
	return env
}

func remoteExecAuditResult(out kongproto.RemoteExecOutput) string {
	switch {
	case out.TimedOut:
		return remoteExecAuditTimeout
	case out.ExitCode == 0:
		return remoteExecAuditOK
	default:
		return remoteExecAuditError
	}
}

// remoteExecCommandText is the command as one line, with the shell in front
// when the script ran through one, cut to the audit length limit.
func remoteExecCommandText(resolved kongproto.ResolvedRemoteExec) string {
	command := strings.Join(resolved.Command, " ")
	if resolved.Shell != "" {
		command = remoteExecProgramLabel(resolved) + " " + remoteExecShellFlag(resolved.Shell) + " " + command
	}
	if len(command) > remoteExecLogCommandMax {
		return command[:remoteExecLogCommandMax] + "..."
	}
	return command
}

// remoteExecProgramLabel names what the request asked this device to start:
// the shell in script mode, otherwise the program itself.
func remoteExecProgramLabel(resolved kongproto.ResolvedRemoteExec) string {
	if resolved.Shell != "" && resolved.Shell != kongproto.RemoteExecDefaultShell {
		return resolved.Shell
	}
	if resolved.Shell != "" {
		return remoteExecDefaultShell()
	}
	return resolved.Command[0]
}

// recordRemoteExec writes one daemon log line and one record to this device's
// remote access audit log, next to the port forward and screen sharing
// records. Both name the caller and carry the command line, because that is
// what the owner of this device reviews later. Environment values and stdin
// are never written.
func (s *Server) recordRemoteExec(caller remoteExecCaller, resolved kongproto.ResolvedRemoteExec, out kongproto.RemoteExecOutput, result, failure string) {
	command := remoteExecCommandText(resolved)
	if s.logger != nil {
		s.logger.Printf("remote.exec caller=%q exit=%d timed_out=%t duration_ms=%d command=%q",
			caller.label(), out.ExitCode, out.TimedOut, out.DurationMs, command)
	}
	if s.remoteHost == nil {
		return
	}
	detail := fmt.Sprintf("exit=%d duration_ms=%d truncated=%t command=%q", out.ExitCode, out.DurationMs, out.Truncated, command)
	if failure != "" {
		detail = fmt.Sprintf("error=%q %s", failure, detail)
	}
	s.remoteHost.Audit(kongproto.RemoteHostAuditRecord{
		Event:         remoteExecAuditEvent,
		PrincipalKind: caller.Principal.Kind,
		DeviceKey:     principalDeviceKey(caller.Principal),
		SessionID:     caller.SessionID,
		Target:        remoteExecProgramLabel(resolved),
		Result:        result,
		Detail:        detail,
	})
}

// auditRemoteExecSessionDenied records an agent session that asked for a
// command its runtime mode does not allow.
func (s *Server) auditRemoteExecSessionDenied(sessionID string, err error) {
	if s.remoteHost == nil {
		return
	}
	detail := "session_policy"
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) && apiErr != nil {
		detail += ": " + apiErr.Message
	} else if err != nil {
		detail += ": " + err.Error()
	}
	s.remoteHost.Audit(kongproto.RemoteHostAuditRecord{
		Event:         remoteExecAuditEvent,
		PrincipalKind: kongproto.PrincipalKindLocal,
		SessionID:     strings.TrimSpace(sessionID),
		Result:        remoteExecAuditDenied,
		Detail:        detail,
	})
}

// remoteExecDevice is one addressable Kong device as seen from this server.
type remoteExecDevice struct {
	ID     string
	HostID string
	Label  string
	Self   bool
	// Removed is set for a device this server keeps a record for that was
	// removed from the user's devices.
	Removed bool
}

func (d remoteExecDevice) name() string {
	if label := pathfmt.DisplayHostLabel(d.Label); label != "" && label != d.ID {
		return label + " (" + d.ID + ")"
	}
	return d.ID
}

// resolveRemoteExecDevice finds a device by record ID, host ID or exact
// case-insensitive label. Several entries for the same device are fine, but a
// name shared by different devices is an error so a command can never land on
// a device the caller did not mean.
func resolveRemoteExecDevice(devices []remoteExecDevice, host string) (remoteExecDevice, error) {
	want := normalizeRemoteExecHost(host)
	if want == "" {
		return remoteExecDevice{}, errRemoteExecDeviceRequired
	}
	byID, byHostID, byLabel := []remoteExecDevice{}, []remoteExecDevice{}, []remoteExecDevice{}
	for _, device := range devices {
		switch want {
		case normalizeRemoteExecHost(device.ID):
			byID = append(byID, device)
		case normalizeRemoteExecHost(device.HostID):
			byHostID = append(byHostID, device)
		case normalizeRemoteExecHost(device.Label):
			byLabel = append(byLabel, device)
		}
	}
	for _, matches := range [][]remoteExecDevice{byID, byHostID, byLabel} {
		if len(matches) == 0 {
			continue
		}
		first := normalizeRemoteExecHost(matches[0].HostID)
		for _, match := range matches[1:] {
			if normalizeRemoteExecHost(match.HostID) != first {
				return remoteExecDevice{}, errRemoteExecDeviceAmbiguous
			}
		}
		return matches[0], nil
	}
	return remoteExecDevice{}, errRemoteExecDeviceNotFound
}

func remoteExecDeviceError(err error, host string) *kongproto.APIError {
	switch {
	case errors.Is(err, errRemoteExecDeviceAmbiguous):
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, fmt.Sprintf("device %q matches more than one device; use its host id", host))
	case errors.Is(err, errRemoteExecDeviceRequired):
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, errRemoteExecDeviceRequired.Error())
	default:
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("device %q is not a known Kong device", host))
	}
}

// remoteExecDevices lists every device this server can address: itself, the
// configured host records and the current mesh nodes.
func (s *Server) remoteExecDevices() []remoteExecDevice {
	s.mu.Lock()
	hostID := s.hostID
	label := s.currentHostLabelLocked()
	s.mu.Unlock()
	devices := []remoteExecDevice{{ID: hostID, HostID: hostID, Label: label, Self: true}}
	if s.transports.hosts != nil {
		if listed, err := s.transports.hosts.list(); err == nil {
			for _, host := range listed.Hosts {
				if host.HostID == "" {
					host.HostID = host.ID
				}
				devices = append(devices, remoteExecDevice{ID: host.ID, HostID: host.HostID, Label: host.Label, Removed: s.removedFromDevices(host)})
			}
		}
	}
	if s.transports.peerHub != nil {
		for _, node := range s.transports.peerHub.meshNodesSnapshot(true, false, false, nil, true) {
			if node.IsLocalMachine || node.HostID == "" || node.HostID == hostID {
				continue
			}
			devices = append(devices, remoteExecDevice{ID: node.ID, HostID: node.HostID, Label: node.Label})
		}
	}
	return devices
}

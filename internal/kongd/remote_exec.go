//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
)

const (
	remoteExecMethod          = "remote.exec"
	remoteTrustMethod         = "remote.trust"
	remoteExecTrustedHostsKey = "remote_exec_trusted_hosts"
	remoteExecMeshKeyPrefix   = "ts-mesh:"
	remoteExecLogCommandMax   = 300
	remoteExecPairedKind      = "paired"
	remoteExecICloudKind      = "icloud"
	remoteExecTailscaleKind   = "tailscale"
	remoteExecRefusedMessage  = "Remote command execution from this device is not allowed. " +
		"Pair it with this device (same iCloud account or manual pairing), or on this device run: kong remote trust <device>"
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

// remoteExecModule holds the list of Tailscale mesh peers allowed to run
// commands on this device. Peers paired through iCloud or manually never need
// an entry here.
type remoteExecModule struct {
	owner *Server

	mu      sync.Mutex
	loaded  bool
	trusted map[string]bool
}

func newRemoteExecModule(owner *Server) *remoteExecModule {
	return &remoteExecModule{owner: owner}
}

func (m *remoteExecModule) Name() string { return "remote_exec" }

func (m *remoteExecModule) Register(s *Server) error {
	s.registerRemoteExecMethods()
	return nil
}

func (m *remoteExecModule) Close() error { return nil }

// remoteExecState returns this server's trust state, creating it on first use
// so a Server built without the full module list still works.
func (s *Server) remoteExecState() *remoteExecModule {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, mod := range s.modules {
		if state, ok := mod.(*remoteExecModule); ok {
			return state
		}
	}
	state := newRemoteExecModule(s)
	s.modules = append(s.modules, state)
	return state
}

func normalizeRemoteExecHost(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func (m *remoteExecModule) ensureLoadedLocked() {
	if m.loaded {
		return
	}
	m.loaded = true
	if m.trusted == nil {
		m.trusted = make(map[string]bool)
	}
	if m.owner == nil || m.owner.db == nil {
		return
	}
	var ids []string
	if _, ok, err := m.owner.db.GetConfigJSON(remoteExecTrustedHostsKey, &ids); err == nil && ok {
		for _, id := range ids {
			if norm := normalizeRemoteExecHost(id); norm != "" {
				m.trusted[norm] = true
			}
		}
	}
}

func (m *remoteExecModule) persistLocked() {
	if m.owner == nil || m.owner.db == nil {
		return
	}
	if len(m.trusted) == 0 {
		_ = m.owner.db.DeleteConfig(remoteExecTrustedHostsKey)
		return
	}
	_ = m.owner.db.PutConfigJSON(remoteExecTrustedHostsKey, 1, m.owner.hostID, time.Now().UnixMilli(), m.idsLocked())
}

func (m *remoteExecModule) idsLocked() []string {
	ids := make([]string, 0, len(m.trusted))
	for id := range m.trusted {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (m *remoteExecModule) isTrusted(hostID string) bool {
	key := normalizeRemoteExecHost(hostID)
	if key == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoadedLocked()
	return m.trusted[key]
}

func (m *remoteExecModule) setTrusted(hostID string, trusted bool) {
	key := normalizeRemoteExecHost(hostID)
	if key == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoadedLocked()
	if trusted {
		m.trusted[key] = true
	} else {
		delete(m.trusted, key)
	}
	m.persistLocked()
}

func (m *remoteExecModule) trustedHosts() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoadedLocked()
	return m.idsLocked()
}

// remoteExecCallerFacts is the plain input of the remote execution access rule.
type remoteExecCallerFacts struct {
	Local          bool
	HasCredential  bool
	CredentialKind string
	PeerTrusted    bool
}

// decideRemoteExecAccess returns nil when the caller may run commands on this
// device. The local user and devices paired through iCloud or manually follow
// the permission mode of the calling session. A device known only from the
// Tailscale mesh has to be trusted on this device first.
func decideRemoteExecAccess(facts remoteExecCallerFacts) *kongproto.APIError {
	if facts.Local {
		return nil
	}
	if facts.HasCredential {
		switch facts.CredentialKind {
		case remoteExecPairedKind, remoteExecICloudKind:
			return nil
		case remoteExecTailscaleKind:
			if facts.PeerTrusted {
				return nil
			}
		}
	}
	return kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, remoteExecRefusedMessage)
}

// authorizeRemoteExec applies the device-side rule to an RPC caller. A
// forwarded request without a stored credential never counts as paired.
func (s *Server) authorizeRemoteExec(principal kongproto.Principal) *kongproto.APIError {
	facts := remoteExecCallerFacts{Local: isPrincipalLocal(principal)}
	if !facts.Local && principal.PairedClientID != "" && s.transports.pairing != nil {
		kind, peerHostID, ok := s.transports.pairing.remoteExecCredential(principal.PairedClientID)
		if ok {
			facts.HasCredential = true
			facts.CredentialKind = kind
			facts.PeerTrusted = kind == remoteExecTailscaleKind && s.remoteExecState().isTrusted(peerHostID)
		}
	}
	return decideRemoteExecAccess(facts)
}

func (s *Server) registerRemoteExecMethods() {
	// Both methods stay outside the per-connection ordered queue so a long
	// command never blocks the caller's other requests on that connection.
	s.RegisterMethod(remoteExecMethod, "Run a non-interactive command on this device and capture its output.", false, s.handleRemoteExec)
	s.RegisterMethod(remoteTrustMethod, "Allow or revoke command execution for a Tailscale mesh peer on this device, or list trusted peers.", false, s.handleRemoteTrust)
}

func (s *Server) handleRemoteExec(ctx context.Context, principal kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if apiErr := s.authorizeRemoteExec(principal); apiErr != nil {
		s.auditRemoteExecDenied(principal)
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
	out, apiErr := s.runRemoteExecHere(ctx, newRemoteExecCaller(principal, ""), resolved)
	if apiErr != nil {
		return nil, apiErr
	}
	return out, nil
}

// runRemoteExecHere executes an already authorized command on this device and
// attaches the device identity and the audit log line.
func (s *Server) runRemoteExecHere(ctx context.Context, caller remoteExecCaller, resolved kongproto.ResolvedRemoteExec) (kongproto.RemoteExecOutput, *kongproto.APIError) {
	if err := ctx.Err(); err != nil {
		return kongproto.RemoteExecOutput{ExitCode: -1}, remoteExecCallError(ctx, err)
	}
	out, err := runRemoteExec(ctx, resolved, s.remoteExecBaseEnv(ctx))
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
	if id := strings.TrimSpace(c.Principal.PairedClientID); id != "" {
		return id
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
		Event:           remoteExecAuditEvent,
		PrincipalKind:   caller.Principal.Kind,
		DesktopDeviceID: caller.Principal.PairedClientID,
		SessionID:       caller.SessionID,
		Target:          remoteExecProgramLabel(resolved),
		Result:          result,
		Detail:          detail,
	})
}

// auditRemoteExecDenied records a refused run. The request is not parsed
// before authorization, so the record names the caller and the reason only.
func (s *Server) auditRemoteExecDenied(principal kongproto.Principal) {
	if s.remoteHost == nil {
		return
	}
	reason := "no_pairing_credential"
	if strings.TrimSpace(principal.PairedClientID) != "" {
		reason = "device_not_trusted_for_remote_exec"
	}
	s.remoteHost.Audit(kongproto.RemoteHostAuditRecord{
		Event:           remoteExecAuditEvent,
		PrincipalKind:   principal.Kind,
		DesktopDeviceID: principal.PairedClientID,
		Result:          remoteExecAuditDenied,
		Detail:          reason,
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
// configured host records, the current mesh nodes and the Tailscale mesh peers
// that already hold a credential for this device.
func (s *Server) remoteExecDevices() []remoteExecDevice {
	s.mu.Lock()
	hostID := s.hostID
	label := s.currentHostLabelLocked()
	s.mu.Unlock()
	devices := []remoteExecDevice{{ID: hostID, HostID: hostID, Label: label, Self: true}}
	if s.transports.hosts != nil {
		if listed, err := s.transports.hosts.list(false); err == nil {
			for _, host := range listed.Hosts {
				if host.HostID == "" {
					host.HostID = host.ID
				}
				devices = append(devices, remoteExecDevice{ID: host.ID, HostID: host.HostID, Label: host.Label})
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
	if s.transports.pairing != nil {
		for _, peer := range s.transports.pairing.tailscaleMeshPeers() {
			devices = append(devices, remoteExecDevice{ID: peer.CredentialID, HostID: peer.PeerHostID, Label: peer.Label})
		}
	}
	return devices
}

// tailscaleMeshPeer is one Tailscale auto-mesh credential minted for a peer device.
type tailscaleMeshPeer struct {
	CredentialID string
	Label        string
	PeerHostID   string
}

// remoteExecCredential returns the kind of a stored credential by ID or legacy
// desktop device ID, and for Tailscale mesh credentials the host ID of the
// device it was minted for.
func (p *pairingService) remoteExecCredential(id string) (kind, peerHostID string, ok bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", "", false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, cred := range p.credentials {
		if cred.ID != id && (cred.DesktopDeviceID == "" || cred.DesktopDeviceID != id) {
			continue
		}
		if cred.Kind == remoteExecTailscaleKind {
			peerHostID = normalizeRemoteExecHost(strings.TrimPrefix(cred.PairingDeviceKey, remoteExecMeshKeyPrefix))
		}
		return cred.Kind, peerHostID, true
	}
	return "", "", false
}

func (p *pairingService) tailscaleMeshPeers() []tailscaleMeshPeer {
	p.mu.Lock()
	defer p.mu.Unlock()
	peers := make([]tailscaleMeshPeer, 0, len(p.credentials))
	for _, cred := range p.credentials {
		if cred.Kind != remoteExecTailscaleKind || !strings.HasPrefix(cred.PairingDeviceKey, remoteExecMeshKeyPrefix) {
			continue
		}
		peerHostID := normalizeRemoteExecHost(strings.TrimPrefix(cred.PairingDeviceKey, remoteExecMeshKeyPrefix))
		if peerHostID == "" {
			continue
		}
		peers = append(peers, tailscaleMeshPeer{CredentialID: cred.ID, Label: cred.Label, PeerHostID: peerHostID})
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].PeerHostID < peers[j].PeerHostID })
	return peers
}

type remoteTrustInput struct {
	Host    string `json:"host,omitempty"`
	Trusted *bool  `json:"trusted,omitempty"`
	List    bool   `json:"list,omitempty"`
}

type remoteTrustOutput struct {
	Host         string   `json:"host,omitempty"`
	HostID       string   `json:"host_id,omitempty"`
	Label        string   `json:"label,omitempty"`
	Trusted      bool     `json:"trusted"`
	TrustedHosts []string `json:"trusted_hosts"`
}

// handleRemoteTrust is local-user only: allowing a device to run commands here
// is a decision made on the device that will run them.
func (s *Server) handleRemoteTrust(_ context.Context, principal kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if !isPrincipalLocal(principal) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Trusting a device for command execution is only allowed from the device itself.")
	}
	var in remoteTrustInput
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
	}
	state := s.remoteExecState()
	if in.List || strings.TrimSpace(in.Host) == "" {
		return remoteTrustOutput{TrustedHosts: state.trustedHosts()}, nil
	}
	trusted := in.Trusted == nil || *in.Trusted
	device, err := resolveRemoteExecDevice(s.remoteExecDevices(), in.Host)
	if err != nil {
		// Revoking must also work after the device disappeared from the mesh.
		if trusted || !errors.Is(err, errRemoteExecDeviceNotFound) {
			return nil, remoteExecDeviceError(err, in.Host)
		}
		state.setTrusted(in.Host, false)
		return remoteTrustOutput{Host: in.Host, TrustedHosts: state.trustedHosts()}, nil
	}
	if device.Self {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "this device always allows its local user; name another device")
	}
	state.setTrusted(device.HostID, trusted)
	return remoteTrustOutput{
		Host:         device.name(),
		HostID:       device.HostID,
		Label:        pathfmt.DisplayHostLabel(device.Label),
		Trusted:      trusted,
		TrustedHosts: state.trustedHosts(),
	}, nil
}

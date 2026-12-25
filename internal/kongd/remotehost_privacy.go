//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/kongproto"
	"runtime"
	"strings"
	"sync"
	"time"
	"weak"
)

// PrivacyRecoveryRecord captures the active OS display/audio privacy mutations
// persisted to <StateDir>/privacy-recovery.json before mutating host state.
type PrivacyRecoveryRecord struct {
	PID           int                             `json:"pid"`
	StateDir      string                          `json:"state_dir"`
	Mode          kongproto.RemoteHostPrivacyMode `json:"mode"`
	HostMuted     bool                            `json:"host_muted"`
	PrevHostMuted bool                            `json:"prev_host_muted,omitempty"`
	UpdatedAt     time.Time                       `json:"updated_at"`
}

// PrivacyGuardHandle manages the external crash-recovery child process holding
// an anonymous pipe to kongd.
type PrivacyGuardHandle interface {
	EnsureArmed(rec PrivacyRecoveryRecord) (guardPID int, err error)
	Disarm() error
	GuardPID() int
}

// PrivacyGuardProvider supplies crash-recovery guard creation and startup
// stale-state cleanup to kongd without introducing a reverse package edge.
type PrivacyGuardProvider struct {
	NewManager   func(stateDir string, backend kongproto.RemoteHostPrivacyBackend) PrivacyGuardHandle
	RecoverStale func(ctx context.Context, stateDir string, backend kongproto.RemoteHostPrivacyBackend) error
}

var (
	privacyProviderMu sync.RWMutex
	privacyProvider   PrivacyGuardProvider

	privacyStatesMu sync.Mutex
	//archlint:allow ARCH-GLOBAL-MAP per-manager privacy state bound to RemoteHostManager lifetime with weak.Pointer cleanup
	privacyStateByMgr = make(map[weak.Pointer[RemoteHostManager]]*remoteHostPrivacyState)
)

// RegisterPrivacyGuardProvider installs the host crash-recovery guard factory.
func RegisterPrivacyGuardProvider(p PrivacyGuardProvider) {
	privacyProviderMu.Lock()
	privacyProvider = p
	privacyProviderMu.Unlock()
}

func currentPrivacyGuardProvider() PrivacyGuardProvider {
	privacyProviderMu.RLock()
	p := privacyProvider
	privacyProviderMu.RUnlock()
	return p
}

type remoteHostPrivacyState struct {
	opMu            sync.Mutex
	guard           PrivacyGuardHandle
	mode            kongproto.RemoteHostPrivacyMode
	hostMuted       bool
	manualModeSet   bool
	manualMuteSet   bool
	lastViewerCount int
	guardActive     bool
	guardPID        int
	supportedModes  []kongproto.RemoteHostPrivacyMode
	escapeWatched   bool
}

// privacyEscapePoll is how often the host is asked whether the person at the
// computer ended the privacy screen with the escape keys.
const privacyEscapePoll = 500 * time.Millisecond

func privacyStateFor(m *RemoteHostManager) *remoteHostPrivacyState {
	if m == nil {
		return nil
	}
	wp := weak.Make(m)
	privacyStatesMu.Lock()
	ps := privacyStateByMgr[wp]
	if ps == nil {
		ps = &remoteHostPrivacyState{mode: kongproto.RemoteHostPrivacyOff}
		privacyStateByMgr[wp] = ps
		runtime.AddCleanup(m, evictRemoteHostPrivacyState, wp)
	}
	privacyStatesMu.Unlock()
	return ps
}

func evictRemoteHostPrivacyState(wp weak.Pointer[RemoteHostManager]) {
	privacyStatesMu.Lock()
	delete(privacyStateByMgr, wp)
	privacyStatesMu.Unlock()
}

func privacyBackendOf(b kongproto.RemoteHostBackend) kongproto.RemoteHostPrivacyBackend {
	if b == nil {
		return nil
	}
	pb, _ := b.(kongproto.RemoteHostPrivacyBackend)
	return pb
}

func normalizePrivacyMode(mode kongproto.RemoteHostPrivacyMode) (kongproto.RemoteHostPrivacyMode, bool) {
	switch kongproto.RemoteHostPrivacyMode(strings.ToLower(strings.TrimSpace(string(mode)))) {
	case "", kongproto.RemoteHostPrivacyOff:
		return kongproto.RemoteHostPrivacyOff, true
	case kongproto.RemoteHostPrivacyCurtain:
		return kongproto.RemoteHostPrivacyCurtain, true
	case kongproto.RemoteHostPrivacyScreenOff:
		return kongproto.RemoteHostPrivacyScreenOff, true
	default:
		return "", false
	}
}

func defaultSupportedPrivacyModes(pb kongproto.RemoteHostPrivacyBackend) []kongproto.RemoteHostPrivacyMode {
	if pb == nil {
		return []kongproto.RemoteHostPrivacyMode{kongproto.RemoteHostPrivacyOff}
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return []kongproto.RemoteHostPrivacyMode{
			kongproto.RemoteHostPrivacyOff,
			kongproto.RemoteHostPrivacyCurtain,
			kongproto.RemoteHostPrivacyScreenOff,
		}
	}
	return []kongproto.RemoteHostPrivacyMode{kongproto.RemoteHostPrivacyOff}
}

func (m *RemoteHostManager) countLivePrivacyViewersLocked() int {
	count := 0
	for _, s := range m.sessions {
		if s.state == remoteHostStateConnected && s.viewer != nil && s.mode != kongproto.RemoteHostCaptureSnapshot {
			count++
		}
	}
	return count
}

func (m *RemoteHostManager) initPrivacyGuard() {
	if m == nil {
		return
	}
	ps := privacyStateFor(m)
	prov := currentPrivacyGuardProvider()
	ps.opMu.Lock()
	defer ps.opMu.Unlock()

	m.mu.Lock()
	stateDir := m.stateDir
	pb := privacyBackendOf(m.env.Backend)
	m.mu.Unlock()

	if prov.RecoverStale != nil && strings.TrimSpace(stateDir) != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = prov.RecoverStale(ctx, stateDir, pb)
		cancel()
	}
	ps.ensureGuardLocked(stateDir, pb, prov)
}

func (ps *remoteHostPrivacyState) ensureGuardLocked(stateDir string, pb kongproto.RemoteHostPrivacyBackend, prov PrivacyGuardProvider) PrivacyGuardHandle {
	if ps.guard == nil && prov.NewManager != nil && strings.TrimSpace(stateDir) != "" {
		ps.guard = prov.NewManager(stateDir, pb)
	}
	return ps.guard
}

func (ps *remoteHostPrivacyState) snapshotLocked(pb kongproto.RemoteHostPrivacyBackend) kongproto.RemoteHostPrivacyState {
	modes := ps.supportedModes
	if len(modes) == 0 {
		modes = defaultSupportedPrivacyModes(pb)
	} else {
		cp := make([]kongproto.RemoteHostPrivacyMode, len(modes))
		copy(cp, modes)
		modes = cp
	}
	return kongproto.RemoteHostPrivacyState{
		Mode:           ps.mode,
		HostMuted:      ps.hostMuted,
		GuardActive:    ps.guardActive,
		GuardPID:       ps.guardPID,
		SupportedModes: modes,
	}
}

func (ps *remoteHostPrivacyState) applyLocked(
	ctx context.Context,
	stateDir string,
	pb kongproto.RemoteHostPrivacyBackend,
	prov PrivacyGuardProvider,
	targetMode kongproto.RemoteHostPrivacyMode,
	targetMuted bool,
) (kongproto.RemoteHostPrivacyState, error) {
	if pb == nil {
		return ps.snapshotLocked(nil), kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "privacy mode is not supported on this host")
	}
	needsGuard := targetMode != kongproto.RemoteHostPrivacyOff || targetMuted
	prevMode := ps.mode
	prevMuted := ps.hostMuted
	guard := ps.ensureGuardLocked(stateDir, pb, prov)

	if needsGuard {
		if guard == nil {
			return ps.snapshotLocked(pb), kongproto.RemoteHostAPIError(kongproto.ErrCodeInternal, "privacy crash-recovery guard is unavailable")
		}
		rec := PrivacyRecoveryRecord{
			StateDir:  stateDir,
			Mode:      targetMode,
			HostMuted: targetMuted,
		}
		pid, err := guard.EnsureArmed(rec)
		if err != nil {
			// Recovery-first invariant: never mutate OS display or audio when recovery guard fails.
			return ps.snapshotLocked(pb), kongproto.RemoteHostAPIError(kongproto.ErrCodeInternal, "privacy guard failed to arm: "+err.Error())
		}
		ps.guardActive = true
		ps.guardPID = pid

		if targetMode != prevMode {
			st, err := pb.SetPrivacyMode(ctx, targetMode)
			if err != nil {
				ps.rollbackFailedTransitionLocked(ctx, pb, prevMode, prevMuted)
				return ps.snapshotLocked(pb), asAPIError(err)
			}
			ps.mode = st.Mode
			if len(st.SupportedModes) > 0 {
				ps.supportedModes = append([]kongproto.RemoteHostPrivacyMode(nil), st.SupportedModes...)
			}
		}
		if targetMuted != prevMuted {
			if err := pb.SetHostAudioMute(ctx, targetMuted); err != nil {
				ps.rollbackFailedTransitionLocked(ctx, pb, prevMode, prevMuted)
				return ps.snapshotLocked(pb), asAPIError(err)
			}
			ps.hostMuted = targetMuted
		}
		return ps.snapshotLocked(pb), nil
	}

	var firstErr error
	if prevMode != kongproto.RemoteHostPrivacyOff {
		st, err := pb.SetPrivacyMode(ctx, kongproto.RemoteHostPrivacyOff)
		if err != nil {
			firstErr = err
		} else {
			ps.mode = st.Mode
			if len(st.SupportedModes) > 0 {
				ps.supportedModes = append([]kongproto.RemoteHostPrivacyMode(nil), st.SupportedModes...)
			}
		}
	} else {
		ps.mode = kongproto.RemoteHostPrivacyOff
	}
	if prevMuted {
		if err := pb.SetHostAudioMute(ctx, false); err != nil && firstErr == nil {
			firstErr = err
		} else if err == nil {
			ps.hostMuted = false
		}
	} else {
		ps.hostMuted = false
	}
	if firstErr != nil {
		return ps.snapshotLocked(pb), asAPIError(firstErr)
	}
	if guard != nil && ps.guardActive {
		if err := guard.Disarm(); err != nil {
			return ps.snapshotLocked(pb), kongproto.RemoteHostAPIError(kongproto.ErrCodeInternal, "privacy guard failed to disarm: "+err.Error())
		}
	}
	ps.guardActive = false
	ps.guardPID = 0
	return ps.snapshotLocked(pb), nil
}

func (ps *remoteHostPrivacyState) rollbackFailedTransitionLocked(
	ctx context.Context,
	pb kongproto.RemoteHostPrivacyBackend,
	prevMode kongproto.RemoteHostPrivacyMode,
	prevMuted bool,
) {
	if pb != nil {
		if ps.mode != prevMode {
			if st, err := pb.SetPrivacyMode(ctx, prevMode); err == nil {
				ps.mode = st.Mode
			}
		}
		if ps.hostMuted != prevMuted {
			if err := pb.SetHostAudioMute(ctx, prevMuted); err == nil {
				ps.hostMuted = prevMuted
			}
		}
	}
	if prevMode == kongproto.RemoteHostPrivacyOff && !prevMuted && ps.guard != nil && ps.guardActive {
		if err := ps.guard.Disarm(); err == nil {
			ps.guardActive = false
			ps.guardPID = 0
		}
	} else if ps.guard != nil && ps.guardActive {
		pid, err := ps.guard.EnsureArmed(PrivacyRecoveryRecord{Mode: prevMode, HostMuted: prevMuted})
		if err == nil {
			ps.guardPID = pid
		}
	}
}

// reconcilePrivacyOnSessionChange enforces multi-viewer refcounting, auto privacy
// on first connected viewer, and automatic full restoration when the last live
// viewer disconnects or the manager shuts down.
func (m *RemoteHostManager) reconcilePrivacyOnSessionChange() {
	if m == nil {
		return
	}
	ps := privacyStateFor(m)
	prov := currentPrivacyGuardProvider()
	ps.opMu.Lock()
	defer ps.opMu.Unlock()

	m.mu.Lock()
	closed := m.closed
	vc := m.countLivePrivacyViewersLocked()
	settings := m.settings
	stateDir := m.stateDir
	pb := privacyBackendOf(m.env.Backend)
	m.mu.Unlock()

	prevVC := ps.lastViewerCount
	ps.lastViewerCount = vc

	if closed || (prevVC > 0 && vc == 0) {
		ps.manualModeSet = false
		ps.manualMuteSet = false
		if ps.mode != kongproto.RemoteHostPrivacyOff || ps.hostMuted || ps.guardActive {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, err := ps.applyLocked(ctx, stateDir, pb, prov, kongproto.RemoteHostPrivacyOff, false)
			cancel()
			res := "ok"
			detail := "last_viewer_disconnected"
			if closed {
				detail = "manager_closed"
			}
			if err != nil {
				res = "error"
				detail = err.Error()
			}
			m.audit.Write(kongproto.RemoteHostAuditRecord{
				Event: "privacy.auto", PrincipalKind: "system", Target: string(kongproto.RemoteHostPrivacyOff),
				Result: res, Detail: detail,
			})
		}
		return
	}

	if prevVC == 0 && vc > 0 {
		targetMode := ps.mode
		targetMuted := ps.hostMuted
		if autoMode, ok := normalizePrivacyMode(settings.PrivacyAutoMode); ok && !ps.manualModeSet && autoMode != kongproto.RemoteHostPrivacyOff {
			targetMode = autoMode
		}
		if !ps.manualMuteSet && settings.MuteHostOnRemote {
			targetMuted = true
		}
		if targetMode != ps.mode || targetMuted != ps.hostMuted {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, err := ps.applyLocked(ctx, stateDir, pb, prov, targetMode, targetMuted)
			cancel()
			m.watchPrivacyEscapeLocked(ps)
			res := "ok"
			detail := "first_viewer_connected"
			if err != nil {
				res = "error"
				detail = err.Error()
			}
			m.audit.Write(kongproto.RemoteHostAuditRecord{
				Event: "privacy.auto", PrincipalKind: "system", Target: string(targetMode),
				Result: res, Detail: detail,
			})
		}
	}
}

func (m *RemoteHostManager) restorePrivacyBeforeLock() {
	if m == nil {
		return
	}
	ps := privacyStateFor(m)
	prov := currentPrivacyGuardProvider()
	ps.opMu.Lock()
	defer ps.opMu.Unlock()

	if ps.mode == kongproto.RemoteHostPrivacyOff && !ps.hostMuted && !ps.guardActive {
		return
	}
	m.mu.Lock()
	stateDir := m.stateDir
	pb := privacyBackendOf(m.env.Backend)
	m.mu.Unlock()

	ps.manualModeSet = false
	ps.manualMuteSet = false
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, _ = ps.applyLocked(ctx, stateDir, pb, prov, kongproto.RemoteHostPrivacyOff, false)
	cancel()
}

// watchPrivacyEscapeLocked follows the privacy screen while it is on. The
// native side ends it by itself on the escape keys and tells nobody. The caller
// holds ps.opMu.
func (m *RemoteHostManager) watchPrivacyEscapeLocked(ps *remoteHostPrivacyState) {
	if ps.escapeWatched || ps.mode == kongproto.RemoteHostPrivacyOff {
		return
	}
	ps.escapeWatched = true
	go func() {
		ticker := time.NewTicker(privacyEscapePoll)
		defer ticker.Stop()
		for range ticker.C {
			if !m.checkPrivacyEscape(ps) {
				return
			}
		}
	}()
}

// checkPrivacyEscape reports whether the privacy screen still needs watching.
// When the person at the computer ended it, control ends too.
func (m *RemoteHostManager) checkPrivacyEscape(ps *remoteHostPrivacyState) bool {
	ps.opMu.Lock()
	defer ps.opMu.Unlock()

	m.mu.Lock()
	closed := m.closed
	pb := privacyBackendOf(m.env.Backend)
	m.mu.Unlock()
	if closed || pb == nil || ps.mode == kongproto.RemoteHostPrivacyOff {
		ps.escapeWatched = false
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// An empty mode changes nothing and answers with the mode in force.
	st, err := pb.SetPrivacyMode(ctx, "")
	if err != nil || st.Mode != kongproto.RemoteHostPrivacyOff {
		return true
	}
	ps.escapeWatched = false
	m.privacyEscapedLocked(ps, pb)
	return false
}

// privacyEscapedLocked ends remote control and clears what is left of the
// privacy state. The caller holds ps.opMu.
func (m *RemoteHostManager) privacyEscapedLocked(ps *remoteHostPrivacyState, pb kongproto.RemoteHostPrivacyBackend) {
	m.mu.Lock()
	stateDir := m.stateDir
	for _, l := range m.leases {
		m.releaseLeaseLocked(l, kongproto.RemoteHostReleasePrivacyEscape)
	}
	m.mu.Unlock()
	m.postStateChange()

	ps.manualModeSet = false
	ps.manualMuteSet = false
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, detail := "ok", ""
	if _, err := ps.applyLocked(ctx, stateDir, pb, currentPrivacyGuardProvider(), kongproto.RemoteHostPrivacyOff, false); err != nil {
		res, detail = "error", err.Error()
	}
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "privacy.escape", PrincipalKind: "local_user", Result: res, Detail: detail,
	})
}

func (m *RemoteHostManager) authorizePrivacyMutationLocked(subj remoteHostSubject) *kongproto.APIError {
	if subj.isLocal() {
		return nil
	}
	if len(m.leases) == 0 {
		return nil
	}
	for _, l := range m.leases {
		if l.subject.key == subj.key {
			return nil
		}
	}
	return kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseConflict, "Another device holds desktop control.")
}

// PrivacyStatus returns the current privacy mode, host speaker mute, and guard state.
func (m *RemoteHostManager) PrivacyStatus(subj remoteHostSubject) (kongproto.RemoteHostPrivacyState, error) {
	if m == nil {
		return kongproto.RemoteHostPrivacyState{Mode: kongproto.RemoteHostPrivacyOff}, errors.New("remote host unavailable")
	}
	if err := m.authz.Authorize(subj, remoteHostActionEnumerate); err != nil {
		return kongproto.RemoteHostPrivacyState{}, err
	}
	ps := privacyStateFor(m)
	ps.opMu.Lock()
	defer ps.opMu.Unlock()

	m.mu.Lock()
	pb := privacyBackendOf(m.env.Backend)
	m.mu.Unlock()
	return ps.snapshotLocked(pb), nil
}

// SetPrivacyMode toggles the host privacy screen / monitor-off mode with recovery-first guarding.
func (m *RemoteHostManager) SetPrivacyMode(
	ctx context.Context,
	subj remoteHostSubject,
	mode kongproto.RemoteHostPrivacyMode,
	persistAuto *bool,
) (kongproto.RemoteHostPrivacyState, error) {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return kongproto.RemoteHostPrivacyState{}, err
	}
	normMode, ok := normalizePrivacyMode(mode)
	if !ok {
		return kongproto.RemoteHostPrivacyState{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "privacy mode must be off, curtain, or screen_off")
	}
	if persistAuto != nil && *persistAuto && !subj.isLocal() {
		return kongproto.RemoteHostPrivacyState{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeLocalActionRequired, "Only the local UI can persist default privacy settings.")
	}

	ps := privacyStateFor(m)
	prov := currentPrivacyGuardProvider()
	ps.opMu.Lock()
	defer ps.opMu.Unlock()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return kongproto.RemoteHostPrivacyState{}, errRemoteHostClosed
	}
	if err := m.authorizePrivacyMutationLocked(subj); err != nil {
		m.mu.Unlock()
		return kongproto.RemoteHostPrivacyState{}, err
	}
	stateDir := m.stateDir
	pb := privacyBackendOf(m.env.Backend)
	m.mu.Unlock()

	state, err := ps.applyLocked(ctx, stateDir, pb, prov, normMode, ps.hostMuted)
	if err != nil {
		m.audit.Write(kongproto.RemoteHostAuditRecord{
			Event: "privacy.set", PrincipalKind: subj.kind, DeviceKey: subj.deviceKey,
			Target: string(normMode), Result: "error", Detail: err.Error(),
		})
		return state, err
	}
	ps.manualModeSet = normMode != kongproto.RemoteHostPrivacyOff
	m.watchPrivacyEscapeLocked(ps)

	if persistAuto != nil && *persistAuto {
		m.mu.Lock()
		m.settings.PrivacyAutoMode = normMode
		_ = m.saveSettingsLocked()
		m.mu.Unlock()
	}
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "privacy.set", PrincipalKind: subj.kind, DeviceKey: subj.deviceKey,
		Target: string(normMode), Result: "ok",
	})
	return state, nil
}

// SetHostAudioMute mutes or unmutes physical host audio speakers while remote streaming continues.
func (m *RemoteHostManager) SetHostAudioMute(
	ctx context.Context,
	subj remoteHostSubject,
	muted bool,
	persistAuto *bool,
) (kongproto.RemoteHostPrivacyState, error) {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return kongproto.RemoteHostPrivacyState{}, err
	}
	if persistAuto != nil && *persistAuto && !subj.isLocal() {
		return kongproto.RemoteHostPrivacyState{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeLocalActionRequired, "Only the local UI can persist default host audio mute settings.")
	}

	ps := privacyStateFor(m)
	prov := currentPrivacyGuardProvider()
	ps.opMu.Lock()
	defer ps.opMu.Unlock()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return kongproto.RemoteHostPrivacyState{}, errRemoteHostClosed
	}
	if err := m.authorizePrivacyMutationLocked(subj); err != nil {
		m.mu.Unlock()
		return kongproto.RemoteHostPrivacyState{}, err
	}
	stateDir := m.stateDir
	pb := privacyBackendOf(m.env.Backend)
	m.mu.Unlock()

	state, err := ps.applyLocked(ctx, stateDir, pb, prov, ps.mode, muted)
	target := "unmuted"
	if muted {
		target = "muted"
	}
	if err != nil {
		m.audit.Write(kongproto.RemoteHostAuditRecord{
			Event: "audio.host_mute", PrincipalKind: subj.kind, DeviceKey: subj.deviceKey,
			Target: target, Result: "error", Detail: err.Error(),
		})
		return state, err
	}
	ps.manualMuteSet = muted

	if persistAuto != nil && *persistAuto {
		m.mu.Lock()
		m.settings.MuteHostOnRemote = muted
		_ = m.saveSettingsLocked()
		m.mu.Unlock()
	}
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "audio.host_mute", PrincipalKind: subj.kind, DeviceKey: subj.deviceKey,
		Target: target, Result: "ok",
	})
	return state, nil
}

type remoteHostPrivacySetInput struct {
	Mode        kongproto.RemoteHostPrivacyMode `json:"mode"`
	PersistAuto *bool                           `json:"persist_auto,omitempty"`
}

type remoteHostAudioHostMuteInput struct {
	Muted       bool  `json:"muted"`
	PersistAuto *bool `json:"persist_auto,omitempty"`
}

func (s *Server) remoteHostPrivacyStatus(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	if s.remoteHost == nil {
		return nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Remote host is unavailable.")
	}
	state, err := s.remoteHost.PrivacyStatus(s.remoteHostSubjectOf(p))
	if err != nil {
		return nil, asAPIError(err)
	}
	return state, nil
}

func (s *Server) remoteHostPrivacySet(ctx context.Context, p kongproto.Principal, raw json.RawMessage) (any, *kongproto.APIError) {
	if s.remoteHost == nil {
		return nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Remote host is unavailable.")
	}
	var in remoteHostPrivacySetInput
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid params")
		}
	}
	state, err := s.remoteHost.SetPrivacyMode(ctx, s.remoteHostSubjectOf(p), in.Mode, in.PersistAuto)
	if err != nil {
		return nil, asAPIError(err)
	}
	return state, nil
}

func (s *Server) remoteHostAudioHostMute(ctx context.Context, p kongproto.Principal, raw json.RawMessage) (any, *kongproto.APIError) {
	if s.remoteHost == nil {
		return nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Remote host is unavailable.")
	}
	var in remoteHostAudioHostMuteInput
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid params")
		}
	}
	state, err := s.remoteHost.SetHostAudioMute(ctx, s.remoteHostSubjectOf(p), in.Muted, in.PersistAuto)
	if err != nil {
		return nil, asAPIError(err)
	}
	return state, nil
}

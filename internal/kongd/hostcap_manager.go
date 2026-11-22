//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Session states (spec §15.1).
const (
	hostCapStatePending      = "pending"
	hostCapStateConnected    = "connected"
	hostCapStateReconnecting = "reconnecting"
	hostCapStateClosed       = "closed"
)

const (
	hostCapPendingTTL     = 15 * time.Second
	hostCapReconnectGrace = 5 * time.Second
	hostCapLeaseIdle      = 30 * time.Second
	hostCapMaxPerSubject  = 4
	hostCapMaxSessions    = 16
	hostCapDefaultMinute  = 60
)

// hostCapSession is one viewer session. The underlying capture source and
// encoder are shared through the encoder key; the session owns the ticket, the
// queue and the stop operation.
type hostCapSession struct {
	id         string
	owner      hostCapSubject
	target     HostCapTarget
	mode       HostCapCaptureMode
	codec      HostCapCodec
	opts       HostCapCaptureOptions
	encoderKey string
	width      int
	height     int
	fps        int

	createdAt    time.Time
	lastActivity time.Time
	state        string
	expiresAt    time.Time
	leaseID      string

	viewer *hostCapViewer
}

// hostCapEncoder is a shared native capture/encode resource.
type hostCapEncoder struct {
	key            string
	opts           HostCapCaptureOptions
	refs           int
	avcc           []byte
	width          int
	height         int
	subs           map[*hostCapViewer]struct{}
	viewerBitrates map[*hostCapViewer]int
	lastBitrate    int
	cancel         context.CancelFunc
	started        bool
	lastDrop       int64
}

type hostCapBitrateSetter interface {
	SetBitrate(ctx context.Context, encoderID string, bps int) error
}

type hostCapClipboardBackend interface {
	GetClipboard(ctx context.Context, lastChangeCount int64) (HostCapClipboardSnapshot, error)
	SetClipboard(ctx context.Context, text string) error
}

type hostCapClipboardImageBackend interface {
	SetClipboardImage(ctx context.Context, png []byte) error
}

type hostCapCursorBackend interface {
	CursorShape(ctx context.Context) (string, error)
}

type hostCapCursorStateBackend interface {
	CursorState(ctx context.Context, displayID uint32) (HostCapCursorState, error)
}

type hostCapDisplayModeBackend interface {
	DisplayModes(ctx context.Context, displayID uint32) ([]HostCapDisplayMode, error)
	SetDisplayMode(ctx context.Context, displayID uint32, width, height int, hidpi bool) error
	RestoreDisplayModes(ctx context.Context) error
}

type hostCapVirtualDisplayBackend interface {
	EnsureVirtualDisplay(ctx context.Context, width, height int, hidpi bool) (HostCapDisplay, error)
	DestroyVirtualDisplay(ctx context.Context) error
}

// hostCapLease is the single input lease for the logged-in graphical session.
type hostCapLease struct {
	id        string
	subject   hostCapSubject
	sessionID string
	displayID uint32
	createdAt time.Time
	idleAt    time.Time

	pressedKeys    map[string]struct{}
	pressedButtons map[string]struct{}
}

// HostCapManager owns host-capability state for one server instance.
func NewHostCapManager(opts HostCapManagerOptions) (*HostCapManager, error) {
	if strings.TrimSpace(opts.StateDir) == "" {
		return nil, errors.New("hostcap: state dir is required")
	}
	env := opts.Env
	if env.Clock == nil {
		env.Clock = time.Now
	}
	if env.Backend == nil {
		env.Backend = hostCapUnsupportedBackend{}
	}
	if env.Permissions == nil {
		env.Permissions = hostCapUnsupportedPermissions{}
	}
	logger := opts.Logger
	if logger == nil {
		logger = log.New(os.Stderr, "hostcap: ", log.LstdFlags)
	}
	m := &HostCapManager{
		stateDir:     opts.StateDir,
		serverDir:    opts.ServerDir,
		serverUI:     opts.ServerUI,
		env:          env,
		logger:       logger,
		sessions:     make(map[string]*hostCapSession),
		encoders:     make(map[string]*hostCapEncoder),
		leases:       make(map[string]*hostCapLease),
		tickets:      newHostStreamTicketStore(),
		deviceLookup: opts.DeviceLookup,

		permFlowing: make(map[HostCapPermission]bool),
	}
	m.audit = newHostCapAuditLog(opts.StateDir, env.Clock)
	m.loadSettings()
	m.authz = newHostCapAuthorizer(m, opts.LocalUIVerifier)
	return m, nil
}

func (m *HostCapManager) now() time.Time { return m.env.now() }

// NativeAvailable reports whether this process carries a real ScreenCaptureKit,
// AX and CGEvent implementation. It is a cheap check with no native call.
func (m *HostCapManager) NativeAvailable() bool {
	if m == nil || m.env.Backend == nil {
		return false
	}
	_, unsupported := m.env.Backend.(hostCapUnsupportedBackend)
	if unsupported {
		return false
	}
	return m.trustedHelper()
}

// hostCapTrustMessage is the single explanation a caller sees whenever the
// helper cannot offer desktop sharing because its code identity is not the
// signed Kong Server bundle (spec §18.6).
const hostCapTrustMessage = "Desktop sharing requires the signed Kong Server helper."

// hostCapRuntimeTrust is the cached verdict about the running helper bundle.
type hostCapRuntimeTrust struct {
	trusted bool
	mode    string
	reason  string
}

// trustedHelper reports whether the backend may expose desktop capabilities.
func (m *HostCapManager) trustedHelper() bool {
	return m.runtimeTrust().trusted
}

// requireTrustedHelper rejects a desktop capability call when the running
// helper is not the signed Kong Server bundle. hostcap.status stays available
// so the caller can read the reported reason.
func (m *HostCapManager) requireTrustedHelper() *APIError {
	if m == nil || m.env.Backend == nil {
		return HostCapAPIError(ErrCodeHostCapUnsupported, hostCapTrustMessage)
	}
	if !m.runtimeTrust().trusted {
		return HostCapAPIError(ErrCodeHostCapUnsupported, hostCapTrustMessage)
	}
	return nil
}

// runtimeTrust decides, once per helper identity, whether this process may
// share the desktop. A real server verifies its own bundle signature; a fake
// backend used by tests reports another PID and is trusted when it presents
// the production bundle id and a team.
func (m *HostCapManager) runtimeTrust() hostCapRuntimeTrust {
	if m == nil || m.env.Backend == nil {
		return hostCapRuntimeTrust{mode: "unsigned", reason: hostCapTrustMessage}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	info, err := m.env.Backend.Info(ctx)
	if err != nil {
		// A bare or ad-hoc executable cannot describe itself as a bundle, but
		// its signature still decides how the status document reports it.
		return hostCapRuntimeTrust{mode: hostCapExecutableSignatureMode(), reason: hostCapTrustMessage}
	}
	key := fmt.Sprintf("%s|%s|%d|%s|%s|%t", info.BundlePath, info.CDHash, info.ProcessID, info.TeamID, info.BundleID, info.HardenedTrusted)
	m.trustMu.Lock()
	if m.trustKey == key {
		verdict := m.trustVerdict
		m.trustMu.Unlock()
		return verdict
	}
	m.trustMu.Unlock()

	verdict := hostCapRuntimeTrust{mode: "unsigned", reason: hostCapTrustMessage}
	if strings.TrimSpace(info.CDHash) != "" {
		verdict.mode = "adhoc"
	}
	if info.BundleID == ServerBundleID && strings.TrimSpace(info.TeamID) != "" {
		trusted := true
		if runtime.GOOS == "darwin" && info.ProcessID == os.Getpid() {
			trusted = info.HardenedTrusted && strings.TrimSpace(info.TeamID) == expectedKongTeamID()
		}
		if trusted {
			verdict = hostCapRuntimeTrust{trusted: true, mode: "developer_id"}
		} else {
			verdict.mode = "adhoc"
			verdict.reason = hostCapTrustMessage
		}
	}

	m.trustMu.Lock()
	m.trustKey = key
	m.trustVerdict = verdict
	m.trustMu.Unlock()
	return verdict
}

func (m *HostCapManager) loadSettings() {
	m.settings = HostCapSettings{
		AllowLocalScreenView: true,
		MaxSessionMinutes:    hostCapDefaultMinute,
		AuditRetentionDays:   hostCapDefaultKeepDay,
	}
	data, err := os.ReadFile(filepath.Join(m.stateDir, "hostcap.json"))
	if err != nil {
		return
	}
	var loaded HostCapSettings
	if json.Unmarshal(data, &loaded) == nil {
		if !loaded.AllowLocalScreenView {
			// Default remains on; an explicit false is preserved.
		}
		if loaded.MaxSessionMinutes <= 0 {
			loaded.MaxSessionMinutes = hostCapDefaultMinute
		}
		if loaded.AuditRetentionDays <= 0 {
			loaded.AuditRetentionDays = hostCapDefaultKeepDay
		}
		m.settings = loaded
	}
	m.audit.setRetentionDays(m.settings.AuditRetentionDays)
}

func (m *HostCapManager) saveSettingsLocked() error {
	data, err := json.MarshalIndent(m.settings, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(m.stateDir, "hostcap.json"), data, 0600)
}

// deviceCredential resolves the current desktop credential for a device.
func (m *HostCapManager) deviceCredential(deviceID string) (PairedClientSummary, bool) {
	if m.deviceLookup == nil {
		return PairedClientSummary{}, false
	}
	return m.deviceLookup(deviceID)
}

// RevokePairedClient closes every session and ticket that belonged to a paired
// client record. It runs after the credential is removed from disk.
func (m *HostCapManager) RevokePairedClient(pairedID string) {
	pairedID = strings.TrimSpace(pairedID)
	if pairedID == "" {
		return
	}
	m.mu.Lock()
	for _, s := range m.sessions {
		if s.owner.pairedClientID == pairedID {
			m.closeSessionLocked(s, "revoked")
		}
	}
	m.mu.Unlock()
	m.postStateChange()
}

// ApplyDeviceChange enforces an authorization change immediately. Losing view
// closes streams; losing control alone releases the lease and keeps viewing.
func (m *HostCapManager) ApplyDeviceChange(deviceID string, screenView, desktopControl bool) {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return
	}
	m.tickets.invalidateDevice(deviceID)
	m.mu.Lock()
	for _, s := range m.sessions {
		if s.owner.pairedClientID != deviceID {
			continue
		}
		if !screenView {
			m.closeSessionLocked(s, "revoked")
			continue
		}
		if !desktopControl {
			m.releaseLeaseForSessionLocked(s, "revoked")
		}
	}
	m.mu.Unlock()
	m.postStateChange()
}

// Subject classifies one admission-checked principal.
func (m *HostCapManager) Subject(p Principal) hostCapSubject {
	return m.authz.Subject(p, m.now())
}

// Status reports passive host state for one subject.
func (m *HostCapManager) Status(subj hostCapSubject) HostCapStatus {
	st := HostCapStatus{Platform: "darwin", ServerUI: m.serverUI}
	if m.env.Backend != nil {
		trust := m.runtimeTrust()
		st.Available = trust.trusted
		st.SignatureMode = trust.mode
		if !trust.trusted {
			st.Detail = trust.reason
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		info, err := m.env.Backend.Info(ctx)
		cancel()
		if err == nil {
			st.Platform = info.Platform
			st.ServerBundleID = info.BundleID
			st.ServerPID = info.ProcessID
			st.TeamID = info.TeamID
			st.CDHash = info.CDHash
			if subj.isLocal() {
				st.ServerPath = info.BundlePath
			}
		} else if st.Detail == "" {
			// Without bundle information the trust verdict still explains why
			// desktop sharing is unavailable.
			st.Detail = trust.reason
		}
	}
	if m.env.Permissions != nil {
		st.ScreenRecording = m.permissionState(HostCapPermissionScreenRecording)
		st.Accessibility = m.permissionState(HostCapPermissionAccessibility)
	}
	st.ScreenCaptureReady = st.ScreenRecording == HostCapPermissionGranted
	st.AccessibilityReady = st.Accessibility == HostCapPermissionGranted
	st.SecureInput = m.env.secureInput()
	st.ScreenLocked = m.env.screenLocked()
	st.GuideAvailable = subj.kind == hostCapSubjectLocalUI && m.serverUI
	if !st.Available {
		st.ScreenCaptureReady = false
		st.AccessibilityReady = false
		st.GuideAvailable = false
	}

	if subj.isPairedDevice() {
		if cred, ok := m.deviceCredential(subj.pairedClientID); ok {
			st.DesktopDeviceID = cred.ID
			st.RemoteScreenView = cred.HostScreenView
			st.RemoteDesktopControl = cred.HostDesktopControl
		}
	}
	m.mu.Lock()
	m.pruneSessionsLocked()
	st.IndicatorReady = m.indicatorReady
	for _, s := range m.sessions {
		if s.state != hostCapStateClosed && (subj.kind == hostCapSubjectLocalUI || s.owner.key == subj.key) {
			st.ActiveSessions++
		}
	}
	m.mu.Unlock()
	m.postStateChange()
	return st
}

func (m *HostCapManager) permissionState(p HostCapPermission) HostCapPermissionState {
	if m.env.Permissions == nil {
		return HostCapPermissionUnsupported
	}
	state, err := m.env.Permissions.Check(p)
	if err != nil {
		return HostCapPermissionUnknown
	}
	return state
}

// PermissionState reports the passive permission state without asking macOS
// or opening any system surface.
func (m *HostCapManager) PermissionState(p HostCapPermission) HostCapPermissionState {
	return m.permissionState(p)
}

// BeginPermissionFlow reserves the single local interaction for p. It spans
// the local confirmation, the system prompt, the passive recheck and the drag
// card, so a second click observes the running flow instead of stacking a
// second prompt or card.
func (m *HostCapManager) BeginPermissionFlow(p HostCapPermission) bool {
	m.permFlowMu.Lock()
	defer m.permFlowMu.Unlock()
	if m.permFlowing[p] {
		return false
	}
	m.permFlowing[p] = true
	return true
}

// EndPermissionFlow releases the reservation taken by BeginPermissionFlow.
func (m *HostCapManager) EndPermissionFlow(p HostCapPermission) {
	m.permFlowMu.Lock()
	delete(m.permFlowing, p)
	m.permFlowMu.Unlock()
}

// AuthorizePermission is the local authorize flow for direct callers. It
// claims the flow itself; the RPC path confirms locally first and calls
// AuthorizePermissionConfirmed, so the claim can cover the confirmation too.
func (m *HostCapManager) AuthorizePermission(_ context.Context, subj hostCapSubject, p HostCapPermission) (HostCapPermissionState, error) {
	return m.authorizePermission(subj, p, false)
}

// AuthorizePermissionConfirmed continues a flow the caller has already
// claimed with BeginPermissionFlow after the local confirmation.
func (m *HostCapManager) AuthorizePermissionConfirmed(_ context.Context, subj hostCapSubject, p HostCapPermission) (HostCapPermissionState, error) {
	return m.authorizePermission(subj, p, true)
}

// authorizePermission answers with the passive state immediately. macOS shows
// its system prompt at most once per code identity, so the first attempt asks
// in the background and then rechecks passively; the drag card appears only
// while the permission is still missing.
func (m *HostCapManager) authorizePermission(subj hostCapSubject, p HostCapPermission, claimed bool) (HostCapPermissionState, error) {
	release := func() {
		if claimed {
			m.EndPermissionFlow(p)
		}
	}
	if err := m.authz.Authorize(subj, hostCapActionAdmin); err != nil {
		release()
		return HostCapPermissionUnknown, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		release()
		return HostCapPermissionUnknown, apiErr
	}
	if m.env.Permissions == nil {
		release()
		return HostCapPermissionUnsupported, nil
	}
	state := m.permissionState(p)
	if state == HostCapPermissionGranted {
		release()
		return state, nil
	}
	if !claimed {
		if !m.BeginPermissionFlow(p) {
			return state, nil
		}
	}
	m.startPermissionRequest(p)
	return state, nil
}

// startPermissionRequest asks macOS once per signed identity, then rechecks
// passively before handing over to the guide. permissionflow.Request waits for
// the user, so it owns a background goroutine and the flow reservation until
// the request and any card have finished.
func (m *HostCapManager) startPermissionRequest(p HostCapPermission) {
	identity := m.identityLabel()
	requested := m.promptedIdentity(identity, p)
	go func() {
		defer m.EndPermissionFlow(p)
		if !requested {
			requestCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			_, err := m.env.Permissions.Request(requestCtx, p)
			cancel()
			if err != nil {
				// A cancelled or failed system prompt ends the flow. Reopening
				// the guide here would ignore the user's dismissal.
				return
			}
			m.RecordPrompt(identity, p)
		}
		if m.permissionState(p) == HostCapPermissionGranted {
			return
		}
		if !m.serverUI || m.env.Permissions == nil {
			return
		}
		guideCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_, _ = m.env.Permissions.Guide(guideCtx, p)
	}()
}

// GuidePermission is the drag-card flow for direct callers.
func (m *HostCapManager) GuidePermission(ctx context.Context, subj hostCapSubject, p HostCapPermission) (HostCapPermissionState, error) {
	return m.guidePermission(ctx, subj, p, false)
}

// GuidePermissionConfirmed continues a flow the caller already claimed.
func (m *HostCapManager) GuidePermissionConfirmed(ctx context.Context, subj hostCapSubject, p HostCapPermission) (HostCapPermissionState, error) {
	return m.guidePermission(ctx, subj, p, true)
}

// guidePermission opens the drag card for a permission that is still missing.
func (m *HostCapManager) guidePermission(_ context.Context, subj hostCapSubject, p HostCapPermission, claimed bool) (HostCapPermissionState, error) {
	release := func() {
		if claimed {
			m.EndPermissionFlow(p)
		}
	}
	if err := m.authz.Authorize(subj, hostCapActionAdmin); err != nil {
		release()
		return HostCapPermissionUnknown, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		release()
		return HostCapPermissionUnknown, apiErr
	}
	if !m.serverUI {
		release()
		return HostCapPermissionUnknown, HostCapAPIError(ErrCodePermissionNeedsRestart, "Kong Server must run with --ui to guide permissions.")
	}
	if m.env.Permissions == nil {
		release()
		return HostCapPermissionUnsupported, nil
	}
	if !claimed {
		if !m.BeginPermissionFlow(p) {
			return m.permissionState(p), nil
		}
	}
	m.startPermissionGuide(p)
	return m.permissionState(p), nil
}

// OpenSettingsOrGuide opens the privacy pane for an already granted
// permission and the drag card otherwise, so both local entries land on the
// same surface.
func (m *HostCapManager) OpenSettingsOrGuide(ctx context.Context, subj hostCapSubject, p HostCapPermission) (HostCapPermissionState, error) {
	return m.openSettingsOrGuide(ctx, subj, p, false)
}

// OpenSettingsOrGuideConfirmed continues a flow the caller already claimed.
func (m *HostCapManager) OpenSettingsOrGuideConfirmed(ctx context.Context, subj hostCapSubject, p HostCapPermission) (HostCapPermissionState, error) {
	return m.openSettingsOrGuide(ctx, subj, p, true)
}

func (m *HostCapManager) openSettingsOrGuide(ctx context.Context, subj hostCapSubject, p HostCapPermission, claimed bool) (HostCapPermissionState, error) {
	if m.permissionState(p) != HostCapPermissionGranted {
		return m.guidePermission(ctx, subj, p, claimed)
	}
	if claimed {
		m.EndPermissionFlow(p)
	}
	if err := m.OpenPermissionSettings(subj, p); err != nil {
		return HostCapPermissionUnknown, err
	}
	return HostCapPermissionGranted, nil
}

// startPermissionGuide shows the drag card off the RPC goroutine and keeps
// the flow claimed until the user closes it. permissionflow.Guide waits for
// the user, and a closed card is never reopened automatically.
func (m *HostCapManager) startPermissionGuide(p HostCapPermission) {
	go func() {
		defer m.EndPermissionFlow(p)
		guideCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_, _ = m.env.Permissions.Guide(guideCtx, p)
	}()
}

// promptedIdentity reports whether this signed identity was already asked for
// one permission. It selects between the one system prompt and the guide card.
func (m *HostCapManager) promptedIdentity(identity string, p HostCapPermission) bool {
	identity = strings.TrimSpace(identity)
	if identity == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	info := m.settings.PromptedIdentities[identity]
	if p == HostCapPermissionScreenRecording {
		return info.ScreenRecording
	}
	return info.Accessibility
}

// OpenPermissionSettings opens the relevant pane of System Settings.
func (m *HostCapManager) OpenPermissionSettings(subj hostCapSubject, p HostCapPermission) error {
	if err := m.authz.Authorize(subj, hostCapActionAdmin); err != nil {
		return err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return apiErr
	}
	if m.env.Permissions == nil {
		return HostCapAPIError(ErrCodeHostCapUnsupported, "Permissions are not available on this platform.")
	}
	return m.env.Permissions.OpenSettings(p)
}

// Displays enumerates shareable displays after view authorization.
func (m *HostCapManager) Displays(ctx context.Context, subj hostCapSubject) ([]HostCapDisplay, error) {
	if err := m.authz.Authorize(subj, hostCapActionEnumerate); err != nil {
		return nil, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return nil, apiErr
	}
	if err := m.requireViewPolicy(subj); err != nil {
		return nil, err
	}
	if st := m.permissionState(HostCapPermissionScreenRecording); st != HostCapPermissionGranted {
		return nil, HostCapAPIError(ErrCodePermissionRequired, "Screen recording is not granted to Kong Server.")
	}
	return m.env.Backend.Displays(ctx)
}

// Windows enumerates shareable windows, excluding Kong's own windows.
func (m *HostCapManager) Windows(ctx context.Context, subj hostCapSubject) ([]HostCapWindow, error) {
	if err := m.authz.Authorize(subj, hostCapActionEnumerate); err != nil {
		return nil, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return nil, apiErr
	}
	if err := m.requireViewPolicy(subj); err != nil {
		return nil, err
	}
	if st := m.permissionState(HostCapPermissionScreenRecording); st != HostCapPermissionGranted {
		return nil, HostCapAPIError(ErrCodePermissionRequired, "Screen recording is not granted to Kong Server.")
	}
	all, err := m.env.Backend.Windows(ctx)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, w := range all {
		if hostCapProtectedTarget(w.BundleID, w.AppName) {
			continue
		}
		out = append(out, w)
	}
	return out, nil
}

func (m *HostCapManager) requireViewPolicy(subj hostCapSubject) error {
	if subj.isLocal() && !m.settings.AllowLocalScreenView {
		return HostCapAPIError(ErrCodeRemoteDisabled, "Local screen viewing is turned off in Kong Server.")
	}
	return nil
}

// StartCapture creates one viewer session. Resources are attached only when a
// media connection passes its second authentication.
func (m *HostCapManager) StartCapture(ctx context.Context, subj hostCapSubject, req HostCapCaptureOptions) (HostCapStartResult, error) {
	if err := m.authz.Authorize(subj, hostCapActionCapture); err != nil {
		return HostCapStartResult{}, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return HostCapStartResult{}, apiErr
	}
	if err := m.requireViewPolicy(subj); err != nil {
		return HostCapStartResult{}, err
	}
	if st := m.permissionState(HostCapPermissionScreenRecording); st != HostCapPermissionGranted {
		return HostCapStartResult{}, HostCapAPIError(ErrCodePermissionRequired, "Screen recording is not granted to Kong Server.")
	}
	if err := m.env.securityBlock(); err != nil {
		return HostCapStartResult{}, err
	}
	req.Target.Kind = strings.ToLower(strings.TrimSpace(req.Target.Kind))
	if req.Target.Kind != "display" && req.Target.Kind != "window" {
		return HostCapStartResult{}, NewAPIError(ErrCodeBadRequest, 400, "target.kind must be display or window")
	}
	if req.Target.Kind == "display" && req.Target.DisplayID == 0 {
		return HostCapStartResult{}, NewAPIError(ErrCodeBadRequest, 400, "target.display_id is required")
	}
	if req.Target.Kind == "window" && req.Target.WindowID == 0 {
		return HostCapStartResult{}, NewAPIError(ErrCodeBadRequest, 400, "target.window_id is required")
	}
	preset := hostCapResolvePreset(req.Preset, req.Mode, req.Codec)
	req = hostCapClampCapture(preset, req)
	key := hostCapEncoderKey(req)

	m.mu.Lock()
	m.pruneSessionsLocked()
	total := 0
	owned := 0
	for _, s := range m.sessions {
		if s.state == hostCapStateClosed {
			continue
		}
		total++
		if s.owner.key == subj.key {
			owned++
		}
	}
	if owned >= hostCapMaxPerSubject || total >= hostCapMaxSessions {
		m.mu.Unlock()
		m.postStateChange()
		return HostCapStartResult{}, HostCapAPIError(ErrCodeSessionLimit, "Too many active host sessions.")
	}
	reused := false
	for _, existing := range m.sessions {
		if existing.state != hostCapStateClosed && existing.encoderKey == key {
			reused = true
			break
		}
	}
	now := m.now()
	session := &hostCapSession{
		id:           "hcs_" + randomHex(12),
		owner:        subj,
		target:       req.Target,
		mode:         req.Mode,
		codec:        req.Codec,
		opts:         req,
		encoderKey:   key,
		width:        req.MaxWidth,
		height:       req.MaxHeight,
		fps:          req.FPS,
		createdAt:    now,
		lastActivity: now,
		state:        hostCapStatePending,
		expiresAt:    now.Add(hostCapPendingTTL),
	}
	m.sessions[session.id] = session
	m.audit.Write(HostCapAuditRecord{
		Event: "capture.start", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
		SessionID: session.id, Target: req.Target.Key(), Result: "pending",
	})
	out := HostCapStartResult{
		SessionID: session.id,
		Ticket:    m.tickets.issue(session.id, subj.key, subj.pairedClientID, subj.authzVersion, now, hostCapPendingTTL),
		TTLSec:    int(hostCapPendingTTL / time.Second),
		StreamURL: "/api/host/stream?session_id=" + session.id,
		Codec:     req.Codec,
		Width:     req.MaxWidth,
		Height:    req.MaxHeight,
		FPS:       req.FPS,
		Reused:    reused,
		Mode:      req.Mode,
	}
	m.mu.Unlock()
	m.postStateChange()
	return out, nil
}

// StopCapture stops one session owned by the subject.
func (m *HostCapManager) StopCapture(subj hostCapSubject, sessionID string) error {
	m.mu.Lock()
	s := m.sessions[sessionID]
	if s == nil || s.state == hostCapStateClosed {
		m.mu.Unlock()
		return HostCapAPIError(ErrCodeSessionExpired, "This session has ended.")
	}
	if subj.kind != hostCapSubjectLocalUI && s.owner.key != subj.key {
		m.mu.Unlock()
		return HostCapAPIError(ErrCodeInvalidTicket, "This session belongs to another device.")
	}
	m.closeSessionLocked(s, "stopped")
	m.audit.Write(HostCapAuditRecord{
		Event: "capture.stop", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
		SessionID: sessionID, Result: "ok",
	})
	m.mu.Unlock()
	m.postStateChange()
	return nil
}

// CaptureList lists sessions visible to the subject.
func (m *HostCapManager) CaptureList(subj hostCapSubject) ([]HostCapSessionSummary, error) {
	if err := m.authz.Authorize(subj, hostCapActionEnumerate); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.pruneSessionsLocked()
	out := make([]HostCapSessionSummary, 0, len(m.sessions))
	for _, s := range m.sessions {
		if subj.kind != hostCapSubjectLocalUI && s.owner.key != subj.key {
			continue
		}
		if s.state == hostCapStateClosed {
			continue
		}
		out = append(out, hostCapSessionSummary(s))
	}
	m.mu.Unlock()
	m.postStateChange()
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out, nil
}

func hostCapSessionSummary(s *hostCapSession) HostCapSessionSummary {
	viewers := 0
	if s.viewer != nil {
		viewers = 1
	}
	return HostCapSessionSummary{
		ID: s.id, Mode: s.mode, Target: s.target, Owner: s.owner.label, Viewers: viewers,
		Codec: s.codec, Width: s.width, Height: s.height, FPS: s.fps,
		StartedAt: s.createdAt, LastActivity: s.lastActivity,
	}
}

// IssueTicket reissues the media ticket inside the reconnect grace window.
func (m *HostCapManager) IssueTicket(subj hostCapSubject, sessionID string) (string, int, error) {
	if err := m.authz.Authorize(subj, hostCapActionCapture); err != nil {
		return "", 0, err
	}
	now := m.now()
	m.mu.Lock()
	s := m.sessions[sessionID]
	if s == nil || s.state == hostCapStateClosed {
		m.mu.Unlock()
		return "", 0, HostCapAPIError(ErrCodeSessionExpired, "This session has ended.")
	}
	if s.owner.key != subj.key {
		m.mu.Unlock()
		return "", 0, HostCapAPIError(ErrCodeInvalidTicket, "This session belongs to another device.")
	}
	if s.state == hostCapStateConnected {
		m.mu.Unlock()
		return "", 0, HostCapAPIError(ErrCodeControlLeaseConflict, "This session already has a media connection.")
	}
	if !now.Before(s.expiresAt) {
		m.closeSessionLocked(s, "expired")
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, HostCapAPIError(ErrCodeSessionExpired, "This session has ended.")
	}
	tok := m.tickets.issue(s.id, subj.key, subj.pairedClientID, subj.authzVersion, now, hostCapPendingTTL)
	m.mu.Unlock()
	return tok, int(hostCapPendingTTL / time.Second), nil
}

// ConsumeTicket validates and consumes one media ticket for a session.
func (m *HostCapManager) ConsumeTicket(sessionID, ticket string, subj hostCapSubject) error {
	if !m.tickets.consume(ticket, sessionID, subj.key, subj.pairedClientID, subj.authzVersion, m.now()) {
		return HostCapAPIError(ErrCodeInvalidTicket, "The media ticket is invalid or expired.")
	}
	return nil
}

// AttachViewer connects one authenticated viewer to a session. It starts the
// shared capture pipeline when this is the first viewer for that encoder.
func (m *HostCapManager) AttachViewer(s *hostCapViewer) error {
	now := m.now()
	m.mu.Lock()
	sess := m.sessions[s.sessionID]
	if sess == nil || sess.state == hostCapStateClosed {
		m.mu.Unlock()
		return HostCapAPIError(ErrCodeSessionExpired, "This session has ended.")
	}
	if sess.viewer != nil {
		m.mu.Unlock()
		return HostCapAPIError(ErrCodeControlLeaseConflict, "This session already has a media connection.")
	}
	if !now.Before(sess.expiresAt) {
		m.closeSessionLocked(sess, "expired")
		m.mu.Unlock()
		m.postStateChange()
		return HostCapAPIError(ErrCodeSessionExpired, "This session has ended.")
	}
	if err := m.env.securityBlock(); err != nil {
		m.closeSessionLocked(sess, "security")
		m.mu.Unlock()
		m.postStateChange()
		return err
	}
	if sess.owner.isPairedDevice() && !m.indicatorShown {
		ownerLabel := sess.owner.label
		m.mu.Unlock()
		if err := m.ensureIndicatorShown(HostCapIndicatorSummary{Viewers: []string{ownerLabel}}); err != nil {
			m.mu.Lock()
			if cur := m.sessions[s.sessionID]; cur != nil && cur.state != hostCapStateClosed {
				m.closeSessionLocked(cur, "indicator")
			}
			m.mu.Unlock()
			m.postStateChange()
			return err
		}
		m.mu.Lock()
		sess = m.sessions[s.sessionID]
		if sess == nil || sess.state == hostCapStateClosed {
			m.mu.Unlock()
			m.syncIndicator()
			return HostCapAPIError(ErrCodeSessionExpired, "This session has ended.")
		}
		if sess.viewer != nil {
			m.mu.Unlock()
			return HostCapAPIError(ErrCodeControlLeaseConflict, "This session already has a media connection.")
		}
		if !m.now().Before(sess.expiresAt) {
			m.closeSessionLocked(sess, "expired")
			m.mu.Unlock()
			m.postStateChange()
			return HostCapAPIError(ErrCodeSessionExpired, "This session has ended.")
		}
		if err := m.env.securityBlock(); err != nil {
			m.closeSessionLocked(sess, "security")
			m.mu.Unlock()
			m.postStateChange()
			return err
		}
	}
	sess.viewer = s
	sess.state = hostCapStateConnected
	sess.lastActivity = now
	limit := time.Duration(m.settings.MaxSessionMinutes) * time.Minute
	if limit > 0 {
		sess.expiresAt = now.Add(limit)
	}
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		enc = &hostCapEncoder{
			key:            sess.encoderKey,
			opts:           sess.opts,
			width:          sess.width,
			height:         sess.height,
			subs:           make(map[*hostCapViewer]struct{}),
			viewerBitrates: make(map[*hostCapViewer]int),
		}
		m.encoders[sess.encoderKey] = enc
	}
	enc.refs++
	enc.subs[s] = struct{}{}
	needKeyframe := false
	if !enc.started {
		enc.started = true
		ctx, cancel := context.WithCancel(context.Background())
		enc.cancel = cancel
		go m.runCapture(ctx, enc)
	} else if sess.codec.IsVideo() {
		needKeyframe = true
	}
	m.audit.Write(HostCapAuditRecord{
		Event: "stream.attach", PrincipalKind: sess.owner.kind, DesktopDeviceID: sess.owner.pairedClientID,
		SessionID: sess.id, Target: sess.target.Key(), Result: "ok",
	})
	m.mu.Unlock()
	m.syncIndicator()
	if needKeyframe {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = m.RequestKeyframe(ctx, s.sessionID)
		}()
	}
	return nil
}

// DetachViewer removes one viewer and enters the reconnect grace window for a
// live session.
func (m *HostCapManager) DetachViewer(s *hostCapViewer) {
	m.mu.Lock()
	sess := m.sessions[s.sessionID]
	if sess == nil || sess.viewer != s {
		m.mu.Unlock()
		return
	}
	viewer := sess.viewer
	sess.viewer = nil
	m.releaseLeaseForSessionLocked(sess, "disconnected")
	m.dropViewerEncoderLocked(sess, viewer)
	if sess.mode == HostCapCaptureSnapshot {
		sess.state = hostCapStateClosed
		delete(m.sessions, sess.id)
	} else {
		sess.state = hostCapStateReconnecting
		sess.expiresAt = m.now().Add(hostCapReconnectGrace)
	}
	m.mu.Unlock()
	m.postStateChange()
}

func (m *HostCapManager) dropViewerEncoderLocked(sess *hostCapSession, viewer *hostCapViewer) {
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		return
	}
	if viewer != nil {
		delete(enc.subs, viewer)
		delete(enc.viewerBitrates, viewer)
	}
	enc.refs--
	if enc.refs <= 0 {
		if enc.cancel != nil {
			enc.cancel()
		}
		delete(m.encoders, sess.encoderKey)
	}
}

func (m *HostCapManager) closeSessionLocked(sess *hostCapSession, reason string) {
	if sess.state == hostCapStateClosed {
		return
	}
	viewer := sess.viewer
	if viewer != nil {
		viewer.Close(reason)
	}
	sess.viewer = nil
	m.releaseLeaseForSessionLocked(sess, reason)
	if viewer != nil {
		m.dropViewerEncoderLocked(sess, viewer)
	}
	sess.state = hostCapStateClosed
	delete(m.sessions, sess.id)
	m.tickets.invalidateSession(sess.id)
}

func (m *HostCapManager) pruneSessionsLocked() {
	now := m.now()
	for _, s := range m.sessions {
		if s.state == hostCapStateClosed {
			delete(m.sessions, s.id)
			continue
		}
		if !now.Before(s.expiresAt) {
			m.closeSessionLocked(s, "expired")
		}
	}
	// An idle lease outlives its use: the controlling client can go away
	// without releasing it. Reclaim it here so it cannot keep faking an active
	// share and block `server stop` with a conflict.
	for _, lease := range m.leases {
		if !now.Before(lease.idleAt.Add(hostCapLeaseIdle)) {
			m.releaseLeaseLocked(lease, "idle")
		}
	}
}

// Reap drops expired sessions and idle leases. The server's periodic tick uses
// it so state converges even when no hostcap call arrives.
func (m *HostCapManager) Reap() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.pruneSessionsLocked()
	m.mu.Unlock()
	m.postStateChange()
}

// runCapture consumes the native backend and fans frames out to viewers.
func (m *HostCapManager) runCapture(ctx context.Context, enc *hostCapEncoder) {
	for frame, err := range m.env.Backend.Capture(ctx, enc.key, enc.opts) {
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			m.mu.Lock()
			for v := range enc.subs {
				v.SendError(HostCapAPIError(ErrCodeTargetNotFound, err.Error()))
			}
			m.mu.Unlock()
			return
		}
		m.mu.Lock()
		if !enc.started {
			m.mu.Unlock()
			return
		}
		if len(frame.AVCC) > 0 {
			enc.avcc = append([]byte(nil), frame.AVCC...)
		} else if frame.Codec.IsVideo() && frame.Keyframe && len(enc.avcc) > 0 {
			frame.AVCC = append([]byte(nil), enc.avcc...)
		}
		if frame.Width > 0 && frame.Height > 0 {
			enc.width, enc.height = frame.Width, frame.Height
		}
		subs := make([]*hostCapViewer, 0, len(enc.subs))
		for v := range enc.subs {
			subs = append(subs, v)
		}
		m.mu.Unlock()
		for _, v := range subs {
			v.SendFrame(frame)
		}
	}
}

// EncoderConfig returns the current codec configuration for a session.
func (m *HostCapManager) EncoderConfig(sessionID string) (HostCapStreamConfigMessage, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sessionID]
	if sess == nil {
		return HostCapStreamConfigMessage{}, false
	}
	width, height := sess.width, sess.height
	var avcc []byte
	if enc := m.encoders[sess.encoderKey]; enc != nil {
		if enc.width > 0 && enc.height > 0 {
			width, height = enc.width, enc.height
		}
		if len(enc.avcc) > 0 {
			avcc = enc.avcc
		}
	}
	cfg := NewHostCapStreamConfig(sessionID, sess.codec, width, height, sess.fps, avcc, "")
	return cfg, true
}

// RequestKeyframe asks the shared encoder for an IDR.
func (m *HostCapManager) RequestKeyframe(ctx context.Context, sessionID string) error {
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil {
		m.mu.Unlock()
		return HostCapAPIError(ErrCodeSessionExpired, "This session has ended.")
	}
	key := sess.encoderKey
	m.mu.Unlock()
	return m.env.Backend.RequestKeyframe(ctx, key)
}

// SetBitrate adapts the shared encoder's target bitrate in response to GCC
// bandwidth estimation. When multiple viewers share an encoder, the lowest
// active viewer budget wins so slower links are never overwhelmed.
func (m *HostCapManager) SetBitrate(ctx context.Context, sessionID string, bps int) error {
	if bps < hostCapBitrateMinBps {
		bps = hostCapBitrateMinBps
	}
	if bps > hostCapBitrateMaxBps {
		bps = hostCapBitrateMaxBps
	}
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.viewer == nil {
		m.mu.Unlock()
		return nil
	}
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		m.mu.Unlock()
		return nil
	}
	if enc.viewerBitrates == nil {
		enc.viewerBitrates = make(map[*hostCapViewer]int)
	}
	enc.viewerBitrates[sess.viewer] = bps
	target := bps
	for _, vBps := range enc.viewerBitrates {
		if vBps > 0 && vBps < target {
			target = vBps
		}
	}
	// Avoid thrashing VideoToolbox for tiny GCC fluctuations (<8%).
	if enc.lastBitrate > 0 {
		diff := target - enc.lastBitrate
		if diff < 0 {
			diff = -diff
		}
		if diff*100 < enc.lastBitrate*8 {
			m.mu.Unlock()
			return nil
		}
	}
	enc.lastBitrate = target
	key := sess.encoderKey
	backend := m.env.Backend
	m.mu.Unlock()

	if setter, ok := backend.(hostCapBitrateSetter); ok {
		return setter.SetBitrate(ctx, key, target)
	}
	return nil
}

// GetClipboard reads the host pasteboard text for an authenticated viewer
// session when the host pasteboard changeCount has advanced.
func (m *HostCapManager) GetClipboard(ctx context.Context, subj hostCapSubject, sessionID string, lastChangeCount int64) (HostCapClipboardSnapshot, error) {
	if err := m.env.securityBlock(); err != nil {
		return HostCapClipboardSnapshot{}, err
	}
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != hostCapStateConnected || sess.viewer == nil || sess.owner.key != subj.key {
		m.mu.Unlock()
		return HostCapClipboardSnapshot{}, HostCapAPIError(ErrCodeSessionExpired, "This session is not connected.")
	}
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(hostCapClipboardBackend)
	if !ok {
		return HostCapClipboardSnapshot{}, nil
	}
	return cb.GetClipboard(ctx, lastChangeCount)
}

// SetClipboard writes UTF-8 text to the host pasteboard. It requires an active
// control lease on the session and never logs the clipboard contents.
func (m *HostCapManager) SetClipboard(ctx context.Context, subj hostCapSubject, sessionID, leaseID, text string) error {
	if err := m.authz.Authorize(subj, hostCapActionControl); err != nil {
		return err
	}
	if err := m.env.securityBlock(); err != nil {
		return err
	}
	m.mu.Lock()
	lease := m.activeLeaseLocked(sessionID, leaseID)
	if lease == nil || lease.subject.key != subj.key {
		m.mu.Unlock()
		return HostCapAPIError(ErrCodeControlLeaseRequired, "Take control before sending clipboard text.")
	}
	lease.idleAt = m.now()
	backend := m.env.Backend
	m.audit.Write(HostCapAuditRecord{
		Event: "clipboard.set", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
		SessionID: sessionID, Result: "ok",
	})
	m.mu.Unlock()
	cb, ok := backend.(hostCapClipboardBackend)
	if !ok {
		return nil
	}
	if len(text) > 262_144 {
		text = text[:262_144]
	}
	return cb.SetClipboard(ctx, text)
}

// SetClipboardImage writes a PNG image (<= 4 MiB) to the host pasteboard under
// an active control lease.
func (m *HostCapManager) SetClipboardImage(ctx context.Context, subj hostCapSubject, sessionID, leaseID string, png []byte) error {
	if err := m.authz.Authorize(subj, hostCapActionControl); err != nil {
		return err
	}
	if err := m.env.securityBlock(); err != nil {
		return err
	}
	if len(png) == 0 || len(png) > 4<<20 {
		return NewAPIError(ErrCodeBadRequest, 400, "Clipboard image must be between 1 byte and 4 MiB.")
	}
	m.mu.Lock()
	lease := m.activeLeaseLocked(sessionID, leaseID)
	if lease == nil || lease.subject.key != subj.key {
		m.mu.Unlock()
		return HostCapAPIError(ErrCodeControlLeaseRequired, "Take control before sending clipboard image.")
	}
	lease.idleAt = m.now()
	backend := m.env.Backend
	m.audit.Write(HostCapAuditRecord{
		Event: "clipboard.set_image", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
		SessionID: sessionID, Result: "ok",
	})
	m.mu.Unlock()
	cb, ok := backend.(hostCapClipboardImageBackend)
	if !ok {
		return nil
	}
	return cb.SetClipboardImage(ctx, png)
}

// CursorShape returns the normalized host cursor shape for an active viewer.
func (m *HostCapManager) CursorShape(ctx context.Context, sessionID string) (string, error) {
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != hostCapStateConnected || sess.viewer == nil {
		m.mu.Unlock()
		return "", nil
	}
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(hostCapCursorBackend)
	if !ok {
		return "", nil
	}
	return cb.CursorShape(ctx)
}

// CursorState returns the normalized host cursor shape and 0..1 coordinates on
// the session's display.
func (m *HostCapManager) CursorState(ctx context.Context, sessionID string) (HostCapCursorState, error) {
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != hostCapStateConnected || sess.viewer == nil {
		m.mu.Unlock()
		return HostCapCursorState{}, nil
	}
	displayID := sess.target.DisplayID
	backend := m.env.Backend
	m.mu.Unlock()
	if cb, ok := backend.(hostCapCursorStateBackend); ok {
		return cb.CursorState(ctx, displayID)
	}
	if cb, ok := backend.(hostCapCursorBackend); ok {
		shape, err := cb.CursorShape(ctx)
		return HostCapCursorState{Shape: shape}, err
	}
	return HostCapCursorState{}, nil
}

// DisplayModes lists selectable display modes for one host display.
func (m *HostCapManager) DisplayModes(ctx context.Context, subj hostCapSubject, displayID uint32) ([]HostCapDisplayMode, error) {
	if err := m.authz.Authorize(subj, hostCapActionEnumerate); err != nil {
		return nil, err
	}
	if err := m.env.securityBlock(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(hostCapDisplayModeBackend)
	if !ok {
		return []HostCapDisplayMode{}, nil
	}
	return cb.DisplayModes(ctx, displayID)
}

// SetDisplayMode switches one host display to a requested resolution while the
// caller holds control. The original mode is restored automatically when all
// sessions close.
func (m *HostCapManager) SetDisplayMode(ctx context.Context, subj hostCapSubject, displayID uint32, width, height int, hidpi bool) error {
	if err := m.authz.Authorize(subj, hostCapActionControl); err != nil {
		return err
	}
	if err := m.env.securityBlock(); err != nil {
		return err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(hostCapDisplayModeBackend)
	if !ok {
		return HostCapAPIError(ErrCodeHostCapUnsupported, "Display mode switching is unavailable.")
	}
	return cb.SetDisplayMode(ctx, displayID, width, height, hidpi)
}

// RestoreDisplayModes restores any display resolutions changed during remote
// control sessions.
func (m *HostCapManager) RestoreDisplayModes(ctx context.Context, subj hostCapSubject) error {
	if err := m.authz.Authorize(subj, hostCapActionControl); err != nil {
		return err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(hostCapDisplayModeBackend)
	if !ok {
		return nil
	}
	return cb.RestoreDisplayModes(ctx)
}

// EnsureVirtualDisplay creates or resizes Kong's session-scoped virtual display
// to match the viewer's viewport aspect ratio and HiDPI density.
func (m *HostCapManager) EnsureVirtualDisplay(ctx context.Context, subj hostCapSubject, width, height int, hidpi bool) (HostCapDisplay, error) {
	if err := m.authz.Authorize(subj, hostCapActionControl); err != nil {
		return HostCapDisplay{}, err
	}
	if err := m.env.securityBlock(); err != nil {
		return HostCapDisplay{}, err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	vb, ok := backend.(hostCapVirtualDisplayBackend)
	if !ok {
		return HostCapDisplay{}, HostCapAPIError(ErrCodeHostCapUnsupported, "Virtual displays are unavailable on this host.")
	}
	disp, err := vb.EnsureVirtualDisplay(ctx, width, height, hidpi)
	if err != nil {
		return HostCapDisplay{}, err
	}
	m.mu.Lock()
	m.virtualDisplayID = disp.ID
	m.virtualDisplayOwner = subj.key
	m.virtualDisplayCreatedAt = m.now()
	m.mu.Unlock()
	return disp, nil
}

// DestroyVirtualDisplay tears down Kong's session-scoped virtual display.
func (m *HostCapManager) DestroyVirtualDisplay(ctx context.Context, subj hostCapSubject) error {
	if err := m.authz.Authorize(subj, hostCapActionControl); err != nil {
		return err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.virtualDisplayID = 0
	m.virtualDisplayOwner = ""
	m.virtualDisplayCreatedAt = time.Time{}
	m.mu.Unlock()
	vb, ok := backend.(hostCapVirtualDisplayBackend)
	if !ok {
		return nil
	}
	return vb.DestroyVirtualDisplay(ctx)
}

func (m *HostCapManager) cleanupOrphanVirtualDisplay(force bool) {
	m.mu.Lock()
	vdID := m.virtualDisplayID
	if vdID == 0 {
		m.mu.Unlock()
		return
	}
	backend := m.env.Backend
	if !force {
		for _, s := range m.sessions {
			if s.state != hostCapStateClosed && s.target.Kind == "display" && s.target.DisplayID == vdID {
				m.mu.Unlock()
				return
			}
		}
		// Keep a short grace window right after ensure so the client's
		// immediate hostcap.capture.start RPC can attach to the new display.
		if !m.virtualDisplayCreatedAt.IsZero() && m.now().Sub(m.virtualDisplayCreatedAt) < 15*time.Second {
			m.mu.Unlock()
			return
		}
	}
	m.virtualDisplayID = 0
	m.virtualDisplayOwner = ""
	m.virtualDisplayCreatedAt = time.Time{}
	m.mu.Unlock()
	if vb, ok := backend.(hostCapVirtualDisplayBackend); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = vb.DestroyVirtualDisplay(ctx)
		cancel()
	}
}

// ValidateControlLease checks that the caller holds an active control lease
// for sessionID and refreshes its idle timestamp.
func (m *HostCapManager) ValidateControlLease(subj hostCapSubject, sessionID, leaseID string) error {
	if err := m.authz.Authorize(subj, hostCapActionControl); err != nil {
		return err
	}
	if err := m.env.securityBlock(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	lease := m.activeLeaseLocked(sessionID, leaseID)
	if lease == nil || lease.subject.key != subj.key {
		return HostCapAPIError(ErrCodeControlLeaseRequired, "Take control before transferring files.")
	}
	lease.idleAt = m.now()
	return nil
}

// --- control leases ---

// ControlAcquire returns the single input lease for the logged-in graphical
// session. The kernel file lock is shared across endpoints.
func (m *HostCapManager) ControlAcquire(ctx context.Context, subj hostCapSubject, sessionID string) (string, int, error) {
	if err := m.authz.Authorize(subj, hostCapActionControl); err != nil {
		return "", 0, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return "", 0, apiErr
	}
	if st := m.permissionState(HostCapPermissionAccessibility); st != HostCapPermissionGranted {
		return "", 0, HostCapAPIError(ErrCodePermissionRequired, "Accessibility is not granted to Kong Server.")
	}
	if err := m.env.securityBlock(); err != nil {
		return "", 0, err
	}
	now := m.now()
	m.mu.Lock()
	m.pruneSessionsLocked()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != hostCapStateConnected || sess.viewer == nil {
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, HostCapAPIError(ErrCodeControlLeaseRequired, "Open a connected display session first.")
	}
	if sess.owner.key != subj.key {
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, HostCapAPIError(ErrCodeInvalidTicket, "This session belongs to another device.")
	}
	if sess.target.Kind != "display" {
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, HostCapAPIError(ErrCodeTargetReadOnly, "Window sessions are view-only.")
	}
	if sess.leaseID != "" {
		if lease := m.leases[sess.leaseID]; lease != nil && now.Sub(lease.idleAt) < hostCapLeaseIdle {
			id := lease.id
			m.mu.Unlock()
			m.postStateChange()
			return id, int(hostCapLeaseIdle / time.Second), nil
		}
	}
	for _, other := range m.leases {
		if other.sessionID != sessionID {
			m.mu.Unlock()
			m.postStateChange()
			return "", 0, HostCapAPIError(ErrCodeControlLeaseConflict, "Another client is controlling this Mac.")
		}
	}
	if !m.indicatorShown {
		m.mu.Unlock()
		if err := m.ensureIndicatorShown(HostCapIndicatorSummary{Controllers: []string{subj.label}}); err != nil {
			m.postStateChange()
			return "", 0, err
		}
		m.mu.Lock()
		now = m.now()
		m.pruneSessionsLocked()
		sess = m.sessions[sessionID]
		if sess == nil || sess.state != hostCapStateConnected || sess.viewer == nil {
			m.mu.Unlock()
			m.postStateChange()
			return "", 0, HostCapAPIError(ErrCodeControlLeaseRequired, "Open a connected display session first.")
		}
		if sess.owner.key != subj.key {
			m.mu.Unlock()
			m.postStateChange()
			return "", 0, HostCapAPIError(ErrCodeInvalidTicket, "This session belongs to another device.")
		}
		for _, other := range m.leases {
			if other.sessionID != sessionID {
				m.mu.Unlock()
				m.postStateChange()
				return "", 0, HostCapAPIError(ErrCodeControlLeaseConflict, "Another client is controlling this Mac.")
			}
		}
	}
	if m.leaseFile != nil {
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, HostCapAPIError(ErrCodeControlLeaseConflict, "Another client is controlling this Mac.")
	}
	{
		lock, err := acquireHostCapControlLock(now)
		if err != nil {
			m.mu.Unlock()
			m.postStateChange()
			return "", 0, HostCapAPIError(ErrCodeControlLeaseConflict, "Another client is controlling this Mac.")
		}
		m.leaseFile = lock
	}
	lease := &hostCapLease{
		id:             "lease_" + randomHex(10),
		subject:        subj,
		sessionID:      sessionID,
		displayID:      sess.target.DisplayID,
		createdAt:      now,
		idleAt:         now,
		pressedKeys:    make(map[string]struct{}),
		pressedButtons: make(map[string]struct{}),
	}
	m.leases[lease.id] = lease
	sess.leaseID = lease.id
	m.audit.Write(HostCapAuditRecord{
		Event: "control.acquire", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
		SessionID: sessionID, Target: sess.target.Key(), Result: "ok",
	})
	leaseID := lease.id
	m.mu.Unlock()
	m.postStateChange()
	return leaseID, int(hostCapLeaseIdle / time.Second), nil
}

// ControlRelease ends one lease and lifts anything it left pressed.
func (m *HostCapManager) ControlRelease(subj hostCapSubject, sessionID, leaseID string) error {
	m.mu.Lock()
	lease := m.leases[leaseID]
	if lease == nil || lease.sessionID != sessionID {
		m.mu.Unlock()
		return HostCapAPIError(ErrCodeControlLeaseRequired, "This control lease is not active.")
	}
	if subj.kind != hostCapSubjectLocalUI && lease.subject.key != subj.key {
		m.mu.Unlock()
		return HostCapAPIError(ErrCodeControlLeaseRequired, "This control lease belongs to another device.")
	}
	m.releaseLeaseLocked(lease, "released")
	m.mu.Unlock()
	m.postStateChange()
	return nil
}

func (m *HostCapManager) releaseLeaseForSessionLocked(sess *hostCapSession, reason string) {
	if sess.leaseID == "" {
		return
	}
	if lease := m.leases[sess.leaseID]; lease != nil {
		m.releaseLeaseLocked(lease, reason)
	}
	sess.leaseID = ""
}

func (m *HostCapManager) releaseLeaseLocked(lease *hostCapLease, reason string) {
	delete(m.leases, lease.id)
	var notifyViewer *hostCapViewer
	if sess := m.sessions[lease.sessionID]; sess != nil && sess.leaseID == lease.id {
		sess.leaseID = ""
		if sess.viewer != nil && reason != "disconnected" {
			notifyViewer = sess.viewer
		}
	}
	m.releaseLeaseInputsLocked(lease)
	if m.leaseFile != nil {
		m.leaseFile.Release()
		m.leaseFile = nil
	}
	m.audit.Write(HostCapAuditRecord{
		Event: "control.release", PrincipalKind: lease.subject.kind, DesktopDeviceID: lease.subject.pairedClientID,
		SessionID: lease.sessionID, Result: reason,
	})
	if notifyViewer != nil {
		leaseID := lease.id
		go notifyViewer.SendControlReleased(leaseID, reason)
	}
}

func (m *HostCapManager) releaseLeaseInputsLocked(lease *hostCapLease) {
	if m.env.Backend == nil {
		lease.pressedKeys = make(map[string]struct{})
		lease.pressedButtons = make(map[string]struct{})
		return
	}
	if len(lease.pressedKeys) == 0 && len(lease.pressedButtons) == 0 {
		return
	}
	rel := hostCapPendingInputRelease{displayID: lease.displayID}
	for key := range lease.pressedKeys {
		rel.keys = append(rel.keys, key)
	}
	for button := range lease.pressedButtons {
		rel.buttons = append(rel.buttons, button)
	}
	m.pendingInputReleases = append(m.pendingInputReleases, rel)
	lease.pressedKeys = make(map[string]struct{})
	lease.pressedButtons = make(map[string]struct{})
}

func (m *HostCapManager) flushInputReleases() {
	m.inputMu.Lock()
	defer m.inputMu.Unlock()
	m.mu.Lock()
	pending := m.pendingInputReleases
	m.pendingInputReleases = nil
	backend := m.env.Backend
	m.mu.Unlock()
	if backend == nil || len(pending) == 0 {
		return
	}
	if releaser, ok := backend.(interface{ ReleaseInput() error }); ok {
		_ = releaser.ReleaseInput()
		return
	}
	var events []HostCapInputEvent
	for _, item := range pending {
		for _, key := range item.keys {
			if strings.HasPrefix(key, "kc:") {
				if code, err := strconv.Atoi(strings.TrimPrefix(key, "kc:")); err == nil {
					events = append(events, HostCapInputEvent{Kind: "key_up", DisplayID: item.displayID, HasKeyCode: true, KeyCode: code})
					continue
				}
			}
			events = append(events, HostCapInputEvent{Kind: "key_up", DisplayID: item.displayID, Key: key})
		}
		for _, button := range item.buttons {
			events = append(events, HostCapInputEvent{Kind: "mouse_up", DisplayID: item.displayID, Button: button})
		}
	}
	if len(events) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = backend.SendInput(ctx, events)
		cancel()
	}
}

func (m *HostCapManager) postStateChange() {
	m.flushInputReleases()
	m.cleanupOrphanVirtualDisplay(false)
	m.syncIndicator()
}

func (m *HostCapManager) activeLeaseLocked(sessionID, leaseID string) *hostCapLease {
	lease := m.leases[leaseID]
	if lease == nil || lease.sessionID != sessionID {
		return nil
	}
	now := m.now()
	if now.Sub(lease.idleAt) >= hostCapLeaseIdle {
		m.releaseLeaseLocked(lease, "idle")
		return nil
	}
	return lease
}

// TouchLease records control activity so the idle timer restarts.
func (m *HostCapManager) TouchLease(sessionID, leaseID string) {
	m.mu.Lock()
	if lease := m.leases[leaseID]; lease != nil && lease.sessionID == sessionID {
		lease.idleAt = m.now()
	}
	m.mu.Unlock()
}

// --- indicator ---

func (m *HostCapManager) ensureIndicatorShown(fallback HostCapIndicatorSummary) error {
	m.indicatorMu.Lock()
	defer m.indicatorMu.Unlock()
	m.mu.Lock()
	ind := m.env.Indicator
	shown := m.indicatorShown
	summary := m.indicatorSummaryLocked()
	m.mu.Unlock()
	if ind == nil {
		return HostCapAPIError(ErrCodeIndicatorUnavailable, "The sharing indicator is not available.")
	}
	if shown {
		return nil
	}
	if len(summary.Viewers) == 0 && len(summary.Controllers) == 0 {
		summary = fallback
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := ind.Show(ctx, summary)
	cancel()
	m.mu.Lock()
	if err != nil {
		m.indicatorReady = false
		m.indicatorShown = false
		m.mu.Unlock()
		return HostCapAPIError(ErrCodeIndicatorUnavailable, "The sharing indicator could not be shown.")
	}
	m.indicatorReady = true
	m.indicatorShown = true
	m.indicatorKey = hostCapIndicatorKey(summary)
	m.mu.Unlock()
	return nil
}

func (m *HostCapManager) syncIndicator() {
	m.indicatorMu.Lock()
	defer m.indicatorMu.Unlock()
	m.mu.Lock()
	ind := m.env.Indicator
	if ind == nil {
		m.mu.Unlock()
		return
	}
	shown := m.indicatorShown
	summary := m.indicatorSummaryLocked()
	if len(summary.Viewers) == 0 && len(summary.Controllers) == 0 {
		// Hiding the menu-bar item when nothing is shared says nothing about
		// whether the local stop entry can be created. indicatorReady is owned
		// by the UI layer through SetIndicatorReady/InvalidateIndicator.
		m.indicatorShown = false
		m.indicatorKey = ""
		m.mu.Unlock()
		if shown {
			ind.Hide()
		}
		return
	}
	if !shown {
		m.mu.Unlock()
		return
	}
	key := hostCapIndicatorKey(summary)
	if key == m.indicatorKey {
		m.mu.Unlock()
		return
	}
	m.indicatorReady = true
	m.indicatorKey = key
	m.mu.Unlock()
	ind.Update(summary)
}

// hostCapIndicatorKey builds a stable key for one indicator summary so equal
// state never redraws the menu bar.
func hostCapIndicatorKey(summary HostCapIndicatorSummary) string {
	viewers := append([]string(nil), summary.Viewers...)
	controllers := append([]string(nil), summary.Controllers...)
	sort.Strings(viewers)
	sort.Strings(controllers)
	return strings.Join(viewers, "\x00") + "\x01" + strings.Join(controllers, "\x00")
}

func (m *HostCapManager) indicatorSummaryLocked() HostCapIndicatorSummary {
	var summary HostCapIndicatorSummary
	for _, s := range m.sessions {
		if s.viewer == nil {
			continue
		}
		summary.Viewers = append(summary.Viewers, s.owner.label)
	}
	for _, l := range m.leases {
		summary.Controllers = append(summary.Controllers, l.subject.label)
	}
	return summary
}

// InvalidateIndicator models the local indicator dying while sharing. Remote
// sessions stop immediately.
func (m *HostCapManager) InvalidateIndicator() {
	m.mu.Lock()
	m.indicatorReady = false
	m.indicatorShown = false
	m.indicatorKey = ""
	for _, s := range m.sessions {
		if s.owner.isPairedDevice() {
			m.closeSessionLocked(s, "indicator")
		}
	}
	m.mu.Unlock()
	m.flushInputReleases()
}

// SetIndicatorReady installs the result reported by the UI layer.
func (m *HostCapManager) SetIndicatorReady(ready bool, indicator HostCapIndicator) {
	m.mu.Lock()
	if indicator != nil {
		m.env.Indicator = indicator
	}
	m.indicatorReady = ready
	if !ready {
		m.indicatorShown = false
		m.indicatorKey = ""
		for _, s := range m.sessions {
			if s.owner.isPairedDevice() {
				m.closeSessionLocked(s, "indicator")
			}
		}
	}
	m.mu.Unlock()
	m.flushInputReleases()
}

// CheckSecurity stops remote sessions when the Mac locks or secure input
// begins. It returns the observed blocking error, if any.
func (m *HostCapManager) CheckSecurity() *APIError {
	block := m.env.securityBlock()
	if block == nil {
		return nil
	}
	m.mu.Lock()
	for _, s := range m.sessions {
		m.closeSessionLocked(s, block.Code)
	}
	m.mu.Unlock()
	m.postStateChange()
	return block
}

// Busy reports active screen subscriptions and control leases. Server stop,
// restart and updates refuse to interrupt them without an explicit force.
func (m *HostCapManager) Busy() (streams int, leases int) {
	if m == nil {
		return 0, 0
	}
	m.mu.Lock()
	m.pruneSessionsLocked()
	for _, s := range m.sessions {
		if s.state != hostCapStateClosed {
			streams++
		}
	}
	leases = len(m.leases)
	m.mu.Unlock()
	m.postStateChange()
	return streams, leases
}

// StopAll stops everything for the local UI, or only the caller's sessions for
// any other subject.
func (m *HostCapManager) StopAll(subj hostCapSubject) error {
	if subj.kind == hostCapSubjectUnverified {
		return HostCapAPIError(ErrCodeDesktopIdentityRequired, "A verified identity is required.")
	}
	isGlobal := subj.kind == hostCapSubjectLocalUI
	m.mu.Lock()
	for _, s := range m.sessions {
		if isGlobal || s.owner.key == subj.key {
			m.closeSessionLocked(s, "stop_all")
		}
	}
	for _, l := range m.leases {
		if isGlobal || l.subject.key == subj.key {
			m.releaseLeaseLocked(l, "stop_all")
		}
	}
	if isGlobal {
		m.tickets.invalidateAll()
	}
	m.mu.Unlock()
	m.cleanupOrphanVirtualDisplay(isGlobal)
	m.postStateChange()
	return nil
}

// Close stops every session and releases the shared lock.
func (m *HostCapManager) Close() {
	m.mu.Lock()
	m.closed = true
	for _, s := range m.sessions {
		m.closeSessionLocked(s, "server_stopping")
	}
	for _, l := range m.leases {
		m.releaseLeaseLocked(l, "server_stopping")
	}
	m.mu.Unlock()
	m.cleanupOrphanVirtualDisplay(true)
	m.postStateChange()
	if m.env.Backend != nil {
		_ = m.env.Backend.Close()
	}
}

// --- settings & audit ---

func (m *HostCapManager) Settings() HostCapSettings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings
}

// SetSettings applies local policy. Only a local UI subject may call it.
func (m *HostCapManager) SetSettings(subj hostCapSubject, in HostCapSettings) error {
	if err := m.authz.Authorize(subj, hostCapActionAdmin); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if in.MaxSessionMinutes < 0 || in.MaxSessionMinutes > 24*60 {
		return NewAPIError(ErrCodeBadRequest, 400, "max_session_minutes is out of range")
	}
	if in.AuditRetentionDays < 0 || in.AuditRetentionDays > 365 {
		return NewAPIError(ErrCodeBadRequest, 400, "audit_retention_days is out of range")
	}
	if in.MaxSessionMinutes == 0 {
		in.MaxSessionMinutes = hostCapDefaultMinute
	}
	if in.AuditRetentionDays == 0 {
		in.AuditRetentionDays = hostCapDefaultKeepDay
	}
	in.PromptedIdentities = m.settings.PromptedIdentities
	m.settings = in
	if err := m.saveSettingsLocked(); err != nil {
		return NewAPIError(ErrCodeInternal, 500, err.Error())
	}
	m.audit.setRetentionDays(in.AuditRetentionDays)
	return nil
}

// RecordPrompt remembers that this signed identity was asked for a permission.
func (m *HostCapManager) RecordPrompt(identity string, p HostCapPermission) {
	identity = strings.TrimSpace(identity)
	if identity == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.settings.PromptedIdentities == nil {
		m.settings.PromptedIdentities = make(map[string]HostCapPromptInfo)
	}
	info := m.settings.PromptedIdentities[identity]
	if p == HostCapPermissionScreenRecording {
		info.ScreenRecording = true
	} else {
		info.Accessibility = true
	}
	info.UpdatedAt = m.now()
	m.settings.PromptedIdentities[identity] = info
	_ = m.saveSettingsLocked()
}

// AuditRecords returns recent audit lines, newest first.
func (m *HostCapManager) AuditRecords(subj hostCapSubject, limit int) ([]HostCapAuditRecord, error) {
	if err := m.authz.Authorize(subj, hostCapActionAdmin); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	return m.audit.Read(limit)
}

// Audit writes one record on behalf of the manager.
func (m *HostCapManager) Audit(rec HostCapAuditRecord) {
	m.audit.Write(rec)
}

// errHostCapClosed guards late calls during shutdown.
var errHostCapClosed = errors.New("hostcap: manager closed")

// serverBundleIdentity is the signed identity recorded with prompt history. It
// is stable across normal upgrades of the same Developer ID app.
func (m *HostCapManager) serverBundleIdentity() string {
	if m.env.Backend != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if info, err := m.env.Backend.Info(ctx); err == nil && info.BundleID != "" {
			return info.BundleID + "@" + info.TeamID
		}
	}
	return ServerBundleID
}

func (m *HostCapManager) ensureOpen() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errHostCapClosed
	}
	return nil
}

var _ = fmt.Sprintf

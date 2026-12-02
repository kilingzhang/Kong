//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/daemonctl"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"log"
	"os"
	"runtime"
	"strings"
	"time"
)

// Session states (spec §15.1).
const (
	remoteHostStatePending      = "pending"
	remoteHostStateConnected    = "connected"
	remoteHostStateReconnecting = "reconnecting"
	remoteHostStateClosed       = "closed"
)

const (
	remoteHostPendingTTL     = 15 * time.Second
	remoteHostReconnectGrace = 30 * time.Second
	remoteHostLeaseIdle      = 30 * time.Second
	remoteHostMaxPerSubject  = 4
	remoteHostMaxSessions    = 16
	remoteHostDefaultMinute  = 60
)

// remoteHostSession is one viewer session. The underlying capture source and
// encoder are shared through the encoder key; the session owns the ticket, the
// queue and the stop operation.
type remoteHostSession struct {
	id         string
	owner      remoteHostSubject
	target     kongproto.RemoteHostTarget
	mode       kongproto.RemoteHostCaptureMode
	codec      kongproto.RemoteHostCodec
	opts       kongproto.RemoteHostCaptureOptions
	encoderKey string
	width      int
	height     int
	fps        int

	createdAt    time.Time
	lastActivity time.Time
	state        string
	expiresAt    time.Time
	leaseID      string

	viewer *remoteHostViewer
}

type remoteHostStreamLimit struct {
	bps    int
	maxFPS int
	scale  float64
}

// remoteHostEncoder is a shared native capture/encode resource.
type remoteHostEncoder struct {
	key            string
	opts           kongproto.RemoteHostCaptureOptions
	refs           int
	avcc           []byte
	width          int
	height         int
	subs             map[*remoteHostViewer]struct{}
	viewerBitrates   map[*remoteHostViewer]int
	viewerLimits     map[*remoteHostViewer]remoteHostStreamLimit
	viewerPrefLimits map[*remoteHostViewer]remoteHostStreamLimit
	lastBitrate      int
	lastMaxFPS     int
	lastScale      float64
	lastLimitAt    time.Time
	cancel         context.CancelFunc
	started        bool
	lastDrop       int64
}

type remoteHostBitrateSetter interface {
	SetBitrate(ctx context.Context, encoderID string, bps int) error
}

type remoteHostClipboardBackend interface {
	GetClipboard(ctx context.Context, lastChangeCount int64) (kongproto.RemoteHostClipboardSnapshot, error)
	SetClipboard(ctx context.Context, text string) error
}

type remoteHostClipboardImageBackend interface {
	SetClipboardImage(ctx context.Context, png []byte) error
}

type remoteHostCursorBackend interface {
	CursorShape(ctx context.Context) (string, error)
}

type remoteHostCursorStateBackend interface {
	CursorState(ctx context.Context, displayID uint32) (kongproto.RemoteHostCursorState, error)
}

type remoteHostDisplayModeBackend interface {
	DisplayModes(ctx context.Context, displayID uint32) ([]kongproto.RemoteHostDisplayMode, error)
	SetDisplayMode(ctx context.Context, displayID uint32, width, height int, hidpi bool) error
	RestoreDisplayModes(ctx context.Context) error
}

type remoteHostVirtualDisplayBackend interface {
	EnsureVirtualDisplay(ctx context.Context, width, height int, hidpi bool) (kongproto.RemoteHostDisplay, error)
	DestroyVirtualDisplay(ctx context.Context) error
}

type remoteHostAppWorkspaceBackend interface {
	Apps(ctx context.Context) ([]kongproto.RemoteHostApp, error)
	OpenApp(ctx context.Context, bundleID, path string) error
	FocusWindow(ctx context.Context, pid int, windowID, displayID uint32, fit bool) (kongproto.RemoteHostWindowPlacement, error)
	WindowAction(ctx context.Context, pid int, windowID uint32, action string) error
	RestoreWindows(ctx context.Context) error
}

type remoteHostWindowSnapshotBackend interface {
	WindowSnapshot(ctx context.Context, windowID uint32) ([]byte, error)
}

// remoteHostLease is the single input lease for the logged-in graphical session.
type remoteHostLease struct {
	id        string
	subject   remoteHostSubject
	sessionID string
	displayID uint32
	createdAt time.Time
	idleAt    time.Time

	pressedKeys    map[string]struct{}
	pressedButtons map[string]struct{}
}

// RemoteHostManager owns remote-host state for one server instance.
func NewRemoteHostManager(opts RemoteHostManagerOptions) (*RemoteHostManager, error) {
	if strings.TrimSpace(opts.StateDir) == "" {
		return nil, errors.New("remotehost: state dir is required")
	}
	env := opts.Env
	if env.Clock == nil {
		env.Clock = time.Now
	}
	if env.Backend == nil {
		env.Backend = remoteHostUnsupportedBackend{}
	}
	if env.Permissions == nil {
		env.Permissions = remoteHostUnsupportedPermissions{}
	}
	logger := opts.Logger
	if logger == nil {
		logger = log.New(os.Stderr, "remotehost: ", log.LstdFlags)
	}
	m := &RemoteHostManager{
		stateDir:     opts.StateDir,
		serverDir:    opts.ServerDir,
		serverUI:     opts.ServerUI,
		env:          env,
		logger:       logger,
		sessions:     make(map[string]*remoteHostSession),
		encoders:     make(map[string]*remoteHostEncoder),
		leases:       make(map[string]*remoteHostLease),
		tickets:      newHostStreamTicketStore(),
		deviceLookup: opts.DeviceLookup,
		trustPerm: remoteHostTrustPermState{
			permFlowing: make(map[kongproto.RemoteHostPermission]bool),
		},
	}
	m.audit = newRemoteHostAuditLog(opts.StateDir, env.Clock)
	m.loadSettings()
	m.authz = newRemoteHostAuthorizer(m, opts.LocalUIVerifier)
	if sb, ok := env.Backend.(interface {
		SetStateDir(context.Context, string) error
	}); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = sb.SetStateDir(ctx, opts.StateDir)
		cancel()
	}
	m.syncKeepAwake()
	if m.settings.AutoUnlockEnabled {
		// Preload the Keychain credential once on startup while the Login
		// Keychain is unlocked so auto-unlock works even if the keychain locks
		// on display sleep.
		go m.loadUnlockPasswordCached(context.Background())
	}
	m.initPrivacyGuard()
	return m, nil
}

func (m *RemoteHostManager) now() time.Time { return m.env.Now() }

// NativeAvailable reports whether this process carries a real ScreenCaptureKit,
// AX and CGEvent implementation. It is a cheap check with no native call.
func (m *RemoteHostManager) NativeAvailable() bool {
	if m == nil || m.env.Backend == nil {
		return false
	}
	_, unsupported := m.env.Backend.(remoteHostUnsupportedBackend)
	if unsupported {
		return false
	}
	return m.trustedHelper()
}

// remoteHostTrustMessage is the single explanation a caller sees whenever the
// helper cannot offer desktop sharing because its code identity is not the
// signed Kong Server bundle (spec §18.6).
const remoteHostTrustMessage = "Desktop sharing requires the signed Kong Server helper."

// remoteHostRuntimeTrust is the cached verdict about the running helper bundle.
type remoteHostRuntimeTrust struct {
	trusted bool
	mode    string
	reason  string
}

// trustedHelper reports whether the backend may expose desktop capabilities.
func (m *RemoteHostManager) trustedHelper() bool {
	return m.runtimeTrust().trusted
}

// requireTrustedHelper rejects a desktop capability call when the running
// helper is not the signed Kong Server bundle. remotehost.status stays available
// so the caller can read the reported reason.
func (m *RemoteHostManager) requireTrustedHelper() *kongproto.APIError {
	if m == nil || m.env.Backend == nil {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, remoteHostTrustMessage)
	}
	if !m.runtimeTrust().trusted {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, remoteHostTrustMessage)
	}
	return nil
}

// runtimeTrust decides, once per helper identity, whether this process may
// share the desktop. A real server verifies its own bundle signature; a fake
// backend used by tests reports another PID and is trusted when it presents
// the production bundle id and a team.
func (m *RemoteHostManager) runtimeTrust() remoteHostRuntimeTrust {
	if m == nil || m.env.Backend == nil {
		return remoteHostRuntimeTrust{mode: "unsigned", reason: remoteHostTrustMessage}
	}
	selfPID := os.Getpid()
	m.trustPerm.trustMu.Lock()
	if m.trustPerm.trustSelfPID != 0 && m.trustPerm.trustSelfPID == selfPID {
		verdict := m.trustPerm.trustVerdict
		m.trustPerm.trustMu.Unlock()
		return verdict
	}
	m.trustPerm.trustMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	info, err := m.env.Backend.Info(ctx)
	if err != nil {
		// A bare or ad-hoc executable cannot describe itself as a bundle, but
		// its signature still decides how the status document reports it.
		return remoteHostRuntimeTrust{mode: remoteHostExecutableSignatureMode(), reason: remoteHostTrustMessage}
	}
	key := fmt.Sprintf("%s|%s|%d|%s|%s|%t", info.BundlePath, info.CDHash, info.ProcessID, info.TeamID, info.BundleID, info.HardenedTrusted)
	m.trustPerm.trustMu.Lock()
	if m.trustPerm.trustKey == key {
		verdict := m.trustPerm.trustVerdict
		m.trustPerm.trustMu.Unlock()
		return verdict
	}
	m.trustPerm.trustMu.Unlock()

	verdict := remoteHostRuntimeTrust{mode: "unsigned", reason: remoteHostTrustMessage}
	if strings.TrimSpace(info.CDHash) != "" {
		verdict.mode = "adhoc"
	}
	if info.BundleID == kongproto.ServerBundleID {
		if runtime.GOOS == "windows" && strings.EqualFold(info.Platform, "windows") && info.ProcessID == selfPID {
			verdict = remoteHostRuntimeTrust{trusted: true, mode: "windows_user"}
		} else if strings.TrimSpace(info.TeamID) != "" {
			trusted := true
			if runtime.GOOS == "darwin" && info.ProcessID == selfPID {
				trusted = info.HardenedTrusted && strings.TrimSpace(info.TeamID) == daemonctl.ExpectedKongTeamID()
			}
			if trusted {
				verdict = remoteHostRuntimeTrust{trusted: true, mode: "developer_id"}
			} else {
				verdict.mode = "adhoc"
				verdict.reason = remoteHostTrustMessage
			}
		}
	}

	m.trustPerm.trustMu.Lock()
	m.trustPerm.trustKey = key
	if info.ProcessID == selfPID {
		m.trustPerm.trustSelfPID = selfPID
	}
	m.trustPerm.trustVerdict = verdict
	m.trustPerm.trustMu.Unlock()
	return verdict
}

const remoteHostConfigKey = "remotehost"

func (m *RemoteHostManager) loadSettings() {
	m.settings = kongproto.RemoteHostSettings{
		AllowLocalScreenView: true,
		MaxSessionMinutes:    remoteHostDefaultMinute,
		AuditRetentionDays:   remoteHostDefaultKeepDay,
	}
	db, exists, err := kongdb.OpenExistingStateDir(m.stateDir)
	if err != nil || !exists {
		return
	}
	defer func() { _ = db.Close() }()
	var loaded kongproto.RemoteHostSettings
	if _, ok, gErr := db.GetConfigJSON(remoteHostConfigKey, &loaded); gErr == nil && ok {
		if loaded.MaxSessionMinutes <= 0 {
			loaded.MaxSessionMinutes = remoteHostDefaultMinute
		}
		if loaded.AuditRetentionDays <= 0 {
			loaded.AuditRetentionDays = remoteHostDefaultKeepDay
		}
		m.settings = loaded
	}
	m.audit.setRetentionDays(m.settings.AuditRetentionDays)
}

func (m *RemoteHostManager) saveSettingsLocked() error {
	db, err := kongdb.OpenStateDir(m.stateDir)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	return db.PutConfigJSON(remoteHostConfigKey, 1, "", m.now().UnixMilli(), m.settings)
}

// deviceCredential resolves the current desktop credential for a device.
func (m *RemoteHostManager) deviceCredential(deviceID string) (kongproto.PairedClientSummary, bool) {
	if m.deviceLookup == nil {
		return kongproto.PairedClientSummary{}, false
	}
	return m.deviceLookup(deviceID)
}

// RevokePairedClient closes every session and ticket that belonged to a paired
// client record. It runs after the credential is removed from disk.
func (m *RemoteHostManager) RevokePairedClient(pairedID string) {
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
func (m *RemoteHostManager) ApplyDeviceChange(deviceID string, screenView, desktopControl bool) {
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
func (m *RemoteHostManager) Subject(p kongproto.Principal) remoteHostSubject {
	return m.authz.Subject(p, m.now())
}

// Status reports passive host state for one subject.
func (m *RemoteHostManager) Status(subj remoteHostSubject) kongproto.RemoteHostStatus {
	st := kongproto.RemoteHostStatus{Platform: runtime.GOOS, ServerUI: m.serverUI}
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
		st.ScreenRecording = m.permissionState(kongproto.RemoteHostPermissionScreenRecording)
		st.Accessibility = m.permissionState(kongproto.RemoteHostPermissionAccessibility)
	}
	st.ScreenCaptureReady = st.ScreenRecording == kongproto.RemoteHostPermissionGranted
	st.AccessibilityReady = st.Accessibility == kongproto.RemoteHostPermissionGranted
	st.SecureInput = m.env.IsSecureInput()
	st.ScreenLocked = m.env.IsScreenLocked()
	st.GuideAvailable = subj.kind == remoteHostSubjectLocalUI && m.serverUI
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
	st.IndicatorReady = m.indState.indicatorReady
	st.AutoUnlockEnabled = m.settings.AutoUnlockEnabled
	st.AutoLockOnDisconnect = m.settings.AutoLockOnDisconnect
	st.KeepAwake = m.settings.KeepAwake
	for _, s := range m.sessions {
		if s.state != remoteHostStateClosed && (subj.kind == remoteHostSubjectLocalUI || s.owner.key == subj.key) {
			st.ActiveSessions++
		}
	}
	m.mu.Unlock()
	if subj.isLocal() || subj.isPairedDevice() || st.AutoUnlockEnabled {
		st.AutoUnlockPasswordSet = m.hasUnlockPassword()
		st.ScreenSharingEnabled = m.screenSharingEnabledCached()
		st.PreLoginInstalled = isPreLoginAgentInstalled()
	}
	m.postStateChange()
	return st
}

func (m *RemoteHostManager) permissionState(p kongproto.RemoteHostPermission) kongproto.RemoteHostPermissionState {
	if m.env.Permissions == nil {
		return kongproto.RemoteHostPermissionUnsupported
	}
	state, err := m.env.Permissions.Check(p)
	if err != nil {
		return kongproto.RemoteHostPermissionUnknown
	}
	return state
}

// PermissionState reports the passive permission state without asking macOS
// or opening any system surface.
func (m *RemoteHostManager) PermissionState(p kongproto.RemoteHostPermission) kongproto.RemoteHostPermissionState {
	return m.permissionState(p)
}

// BeginPermissionFlow reserves the single local interaction for p. It spans
// the local confirmation, the system prompt, the passive recheck and the drag
// card, so a second click observes the running flow instead of stacking a
// second prompt or card.
func (m *RemoteHostManager) BeginPermissionFlow(p kongproto.RemoteHostPermission) bool {
	m.trustPerm.permFlowMu.Lock()
	defer m.trustPerm.permFlowMu.Unlock()
	if m.trustPerm.permFlowing[p] {
		return false
	}
	m.trustPerm.permFlowing[p] = true
	return true
}

// EndPermissionFlow releases the reservation taken by BeginPermissionFlow.
func (m *RemoteHostManager) EndPermissionFlow(p kongproto.RemoteHostPermission) {
	m.trustPerm.permFlowMu.Lock()
	delete(m.trustPerm.permFlowing, p)
	m.trustPerm.permFlowMu.Unlock()
}

// AuthorizePermission is the local authorize flow for direct callers. It
// claims the flow itself; the RPC path confirms locally first and calls
// AuthorizePermissionConfirmed, so the claim can cover the confirmation too.
func (m *RemoteHostManager) AuthorizePermission(_ context.Context, subj remoteHostSubject, p kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return m.authorizePermission(subj, p, false)
}

// AuthorizePermissionConfirmed continues a flow the caller has already
// claimed with BeginPermissionFlow after the local confirmation.
func (m *RemoteHostManager) AuthorizePermissionConfirmed(_ context.Context, subj remoteHostSubject, p kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return m.authorizePermission(subj, p, true)
}

// authorizePermission answers with the passive state immediately. macOS shows
// its system prompt at most once per code identity, so the first attempt asks
// in the background and then rechecks passively; the drag card appears only
// while the permission is still missing.
func (m *RemoteHostManager) authorizePermission(subj remoteHostSubject, p kongproto.RemoteHostPermission, claimed bool) (kongproto.RemoteHostPermissionState, error) {
	release := func() {
		if claimed {
			m.EndPermissionFlow(p)
		}
	}
	if err := m.authz.Authorize(subj, remoteHostActionAdmin); err != nil {
		release()
		return kongproto.RemoteHostPermissionUnknown, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		release()
		return kongproto.RemoteHostPermissionUnknown, apiErr
	}
	if m.env.Permissions == nil {
		release()
		return kongproto.RemoteHostPermissionUnsupported, nil
	}
	state := m.permissionState(p)
	if state == kongproto.RemoteHostPermissionGranted {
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
func (m *RemoteHostManager) startPermissionRequest(p kongproto.RemoteHostPermission) {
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
		if m.permissionState(p) == kongproto.RemoteHostPermissionGranted {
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
func (m *RemoteHostManager) GuidePermission(ctx context.Context, subj remoteHostSubject, p kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return m.guidePermission(ctx, subj, p, false)
}

// GuidePermissionConfirmed continues a flow the caller already claimed.
func (m *RemoteHostManager) GuidePermissionConfirmed(ctx context.Context, subj remoteHostSubject, p kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return m.guidePermission(ctx, subj, p, true)
}

// guidePermission opens the drag card for a permission that is still missing.
func (m *RemoteHostManager) guidePermission(_ context.Context, subj remoteHostSubject, p kongproto.RemoteHostPermission, claimed bool) (kongproto.RemoteHostPermissionState, error) {
	release := func() {
		if claimed {
			m.EndPermissionFlow(p)
		}
	}
	if err := m.authz.Authorize(subj, remoteHostActionAdmin); err != nil {
		release()
		return kongproto.RemoteHostPermissionUnknown, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		release()
		return kongproto.RemoteHostPermissionUnknown, apiErr
	}
	if !m.serverUI {
		release()
		return kongproto.RemoteHostPermissionUnknown, kongproto.RemoteHostAPIError(kongproto.ErrCodePermissionNeedsRestart, "Kong Server must run with --ui to guide permissions.")
	}
	if m.env.Permissions == nil {
		release()
		return kongproto.RemoteHostPermissionUnsupported, nil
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
func (m *RemoteHostManager) OpenSettingsOrGuide(ctx context.Context, subj remoteHostSubject, p kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return m.openSettingsOrGuide(ctx, subj, p, false)
}

// OpenSettingsOrGuideConfirmed continues a flow the caller already claimed.
func (m *RemoteHostManager) OpenSettingsOrGuideConfirmed(ctx context.Context, subj remoteHostSubject, p kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return m.openSettingsOrGuide(ctx, subj, p, true)
}

func (m *RemoteHostManager) openSettingsOrGuide(ctx context.Context, subj remoteHostSubject, p kongproto.RemoteHostPermission, claimed bool) (kongproto.RemoteHostPermissionState, error) {
	if m.permissionState(p) != kongproto.RemoteHostPermissionGranted {
		return m.guidePermission(ctx, subj, p, claimed)
	}
	if claimed {
		m.EndPermissionFlow(p)
	}
	if err := m.OpenPermissionSettings(subj, p); err != nil {
		return kongproto.RemoteHostPermissionUnknown, err
	}
	return kongproto.RemoteHostPermissionGranted, nil
}

// startPermissionGuide shows the drag card off the RPC goroutine and keeps
// the flow claimed until the user closes it. permissionflow.Guide waits for
// the user, and a closed card is never reopened automatically.
func (m *RemoteHostManager) startPermissionGuide(p kongproto.RemoteHostPermission) {
	go func() {
		defer m.EndPermissionFlow(p)
		guideCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_, _ = m.env.Permissions.Guide(guideCtx, p)
	}()
}

// promptedIdentity reports whether this signed identity was already asked for
// one permission. It selects between the one system prompt and the guide card.
func (m *RemoteHostManager) promptedIdentity(identity string, p kongproto.RemoteHostPermission) bool {
	identity = strings.TrimSpace(identity)
	if identity == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	info := m.settings.PromptedIdentities[identity]
	if p == kongproto.RemoteHostPermissionScreenRecording {
		return info.ScreenRecording
	}
	return info.Accessibility
}

// OpenPermissionSettings opens the relevant pane of System Settings.
func (m *RemoteHostManager) OpenPermissionSettings(subj remoteHostSubject, p kongproto.RemoteHostPermission) error {
	if err := m.authz.Authorize(subj, remoteHostActionAdmin); err != nil {
		return err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return apiErr
	}
	if m.env.Permissions == nil {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Permissions are not available on this platform.")
	}
	return m.env.Permissions.OpenSettings(p)
}

// Displays enumerates shareable displays after view authorization.
func (m *RemoteHostManager) Displays(ctx context.Context, subj remoteHostSubject) ([]kongproto.RemoteHostDisplay, error) {
	if err := m.authz.Authorize(subj, remoteHostActionEnumerate); err != nil {
		return nil, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return nil, apiErr
	}
	if err := m.requireViewPolicy(subj); err != nil {
		return nil, err
	}
	if st := m.permissionState(kongproto.RemoteHostPermissionScreenRecording); st != kongproto.RemoteHostPermissionGranted {
		return nil, kongproto.RemoteHostAPIError(kongproto.ErrCodePermissionRequired, "Screen recording is not granted to Kong Server.")
	}
	return m.env.Backend.Displays(ctx)
}

// Windows enumerates shareable windows, excluding Kong's own windows.
func (m *RemoteHostManager) Windows(ctx context.Context, subj remoteHostSubject) ([]kongproto.RemoteHostWindow, error) {
	if err := m.authz.Authorize(subj, remoteHostActionEnumerate); err != nil {
		return nil, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return nil, apiErr
	}
	if err := m.requireViewPolicy(subj); err != nil {
		return nil, err
	}
	if st := m.permissionState(kongproto.RemoteHostPermissionScreenRecording); st != kongproto.RemoteHostPermissionGranted {
		return nil, kongproto.RemoteHostAPIError(kongproto.ErrCodePermissionRequired, "Screen recording is not granted to Kong Server.")
	}
	all, err := m.env.Backend.Windows(ctx)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, w := range all {
		if remoteHostProtectedTarget(w.BundleID, w.AppName) {
			continue
		}
		out = append(out, w)
	}
	return out, nil
}

func (m *RemoteHostManager) requireViewPolicy(subj remoteHostSubject) error {
	if subj.isLocal() && !m.settings.AllowLocalScreenView {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteDisabled, "Local screen viewing is turned off in Kong Server.")
	}
	return nil
}

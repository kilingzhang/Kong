//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongdb"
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
	remoteHostReconnectGrace = 5 * time.Second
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
	target     RemoteHostTarget
	mode       RemoteHostCaptureMode
	codec      RemoteHostCodec
	opts       RemoteHostCaptureOptions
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

// remoteHostEncoder is a shared native capture/encode resource.
type remoteHostEncoder struct {
	key            string
	opts           RemoteHostCaptureOptions
	refs           int
	avcc           []byte
	width          int
	height         int
	subs           map[*remoteHostViewer]struct{}
	viewerBitrates map[*remoteHostViewer]int
	lastBitrate    int
	cancel         context.CancelFunc
	started        bool
	lastDrop       int64
}

type remoteHostBitrateSetter interface {
	SetBitrate(ctx context.Context, encoderID string, bps int) error
}

type remoteHostClipboardBackend interface {
	GetClipboard(ctx context.Context, lastChangeCount int64) (RemoteHostClipboardSnapshot, error)
	SetClipboard(ctx context.Context, text string) error
}

type remoteHostClipboardImageBackend interface {
	SetClipboardImage(ctx context.Context, png []byte) error
}

type remoteHostCursorBackend interface {
	CursorShape(ctx context.Context) (string, error)
}

type remoteHostCursorStateBackend interface {
	CursorState(ctx context.Context, displayID uint32) (RemoteHostCursorState, error)
}

type remoteHostDisplayModeBackend interface {
	DisplayModes(ctx context.Context, displayID uint32) ([]RemoteHostDisplayMode, error)
	SetDisplayMode(ctx context.Context, displayID uint32, width, height int, hidpi bool) error
	RestoreDisplayModes(ctx context.Context) error
}

type remoteHostVirtualDisplayBackend interface {
	EnsureVirtualDisplay(ctx context.Context, width, height int, hidpi bool) (RemoteHostDisplay, error)
	DestroyVirtualDisplay(ctx context.Context) error
}

type remoteHostAppWorkspaceBackend interface {
	Apps(ctx context.Context) ([]RemoteHostApp, error)
	OpenApp(ctx context.Context, bundleID, path string) error
	FocusWindow(ctx context.Context, pid int, windowID, displayID uint32, fit bool) (RemoteHostWindowPlacement, error)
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

		permFlowing: make(map[RemoteHostPermission]bool),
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
	return m, nil
}

func (m *RemoteHostManager) now() time.Time { return m.env.now() }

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
func (m *RemoteHostManager) requireTrustedHelper() *APIError {
	if m == nil || m.env.Backend == nil {
		return RemoteHostAPIError(ErrCodeRemoteHostUnsupported, remoteHostTrustMessage)
	}
	if !m.runtimeTrust().trusted {
		return RemoteHostAPIError(ErrCodeRemoteHostUnsupported, remoteHostTrustMessage)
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
	m.trustMu.Lock()
	if m.trustSelfPID != 0 && m.trustSelfPID == selfPID {
		verdict := m.trustVerdict
		m.trustMu.Unlock()
		return verdict
	}
	m.trustMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	info, err := m.env.Backend.Info(ctx)
	if err != nil {
		// A bare or ad-hoc executable cannot describe itself as a bundle, but
		// its signature still decides how the status document reports it.
		return remoteHostRuntimeTrust{mode: remoteHostExecutableSignatureMode(), reason: remoteHostTrustMessage}
	}
	key := fmt.Sprintf("%s|%s|%d|%s|%s|%t", info.BundlePath, info.CDHash, info.ProcessID, info.TeamID, info.BundleID, info.HardenedTrusted)
	m.trustMu.Lock()
	if m.trustKey == key {
		verdict := m.trustVerdict
		m.trustMu.Unlock()
		return verdict
	}
	m.trustMu.Unlock()

	verdict := remoteHostRuntimeTrust{mode: "unsigned", reason: remoteHostTrustMessage}
	if strings.TrimSpace(info.CDHash) != "" {
		verdict.mode = "adhoc"
	}
	if info.BundleID == ServerBundleID && strings.TrimSpace(info.TeamID) != "" {
		trusted := true
		if runtime.GOOS == "darwin" && info.ProcessID == selfPID {
			trusted = info.HardenedTrusted && strings.TrimSpace(info.TeamID) == expectedKongTeamID()
		}
		if trusted {
			verdict = remoteHostRuntimeTrust{trusted: true, mode: "developer_id"}
		} else {
			verdict.mode = "adhoc"
			verdict.reason = remoteHostTrustMessage
		}
	}

	m.trustMu.Lock()
	m.trustKey = key
	if info.ProcessID == selfPID {
		m.trustSelfPID = selfPID
	}
	m.trustVerdict = verdict
	m.trustMu.Unlock()
	return verdict
}

const remoteHostConfigKey = "remotehost"

func (m *RemoteHostManager) loadSettings() {
	m.settings = RemoteHostSettings{
		AllowLocalScreenView: true,
		MaxSessionMinutes:    remoteHostDefaultMinute,
		AuditRetentionDays:   remoteHostDefaultKeepDay,
	}
	db, exists, err := kongdb.OpenExistingStateDir(m.stateDir)
	if err != nil || !exists {
		return
	}
	defer func() { _ = db.Close() }()
	var loaded RemoteHostSettings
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
func (m *RemoteHostManager) deviceCredential(deviceID string) (PairedClientSummary, bool) {
	if m.deviceLookup == nil {
		return PairedClientSummary{}, false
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
func (m *RemoteHostManager) Subject(p Principal) remoteHostSubject {
	return m.authz.Subject(p, m.now())
}

// Status reports passive host state for one subject.
func (m *RemoteHostManager) Status(subj remoteHostSubject) RemoteHostStatus {
	st := RemoteHostStatus{Platform: "darwin", ServerUI: m.serverUI}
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
		st.ScreenRecording = m.permissionState(RemoteHostPermissionScreenRecording)
		st.Accessibility = m.permissionState(RemoteHostPermissionAccessibility)
	}
	st.ScreenCaptureReady = st.ScreenRecording == RemoteHostPermissionGranted
	st.AccessibilityReady = st.Accessibility == RemoteHostPermissionGranted
	st.SecureInput = m.env.secureInput()
	st.ScreenLocked = m.env.screenLocked()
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
	st.IndicatorReady = m.indicatorReady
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

func (m *RemoteHostManager) permissionState(p RemoteHostPermission) RemoteHostPermissionState {
	if m.env.Permissions == nil {
		return RemoteHostPermissionUnsupported
	}
	state, err := m.env.Permissions.Check(p)
	if err != nil {
		return RemoteHostPermissionUnknown
	}
	return state
}

// PermissionState reports the passive permission state without asking macOS
// or opening any system surface.
func (m *RemoteHostManager) PermissionState(p RemoteHostPermission) RemoteHostPermissionState {
	return m.permissionState(p)
}

// BeginPermissionFlow reserves the single local interaction for p. It spans
// the local confirmation, the system prompt, the passive recheck and the drag
// card, so a second click observes the running flow instead of stacking a
// second prompt or card.
func (m *RemoteHostManager) BeginPermissionFlow(p RemoteHostPermission) bool {
	m.permFlowMu.Lock()
	defer m.permFlowMu.Unlock()
	if m.permFlowing[p] {
		return false
	}
	m.permFlowing[p] = true
	return true
}

// EndPermissionFlow releases the reservation taken by BeginPermissionFlow.
func (m *RemoteHostManager) EndPermissionFlow(p RemoteHostPermission) {
	m.permFlowMu.Lock()
	delete(m.permFlowing, p)
	m.permFlowMu.Unlock()
}

// AuthorizePermission is the local authorize flow for direct callers. It
// claims the flow itself; the RPC path confirms locally first and calls
// AuthorizePermissionConfirmed, so the claim can cover the confirmation too.
func (m *RemoteHostManager) AuthorizePermission(_ context.Context, subj remoteHostSubject, p RemoteHostPermission) (RemoteHostPermissionState, error) {
	return m.authorizePermission(subj, p, false)
}

// AuthorizePermissionConfirmed continues a flow the caller has already
// claimed with BeginPermissionFlow after the local confirmation.
func (m *RemoteHostManager) AuthorizePermissionConfirmed(_ context.Context, subj remoteHostSubject, p RemoteHostPermission) (RemoteHostPermissionState, error) {
	return m.authorizePermission(subj, p, true)
}

// authorizePermission answers with the passive state immediately. macOS shows
// its system prompt at most once per code identity, so the first attempt asks
// in the background and then rechecks passively; the drag card appears only
// while the permission is still missing.
func (m *RemoteHostManager) authorizePermission(subj remoteHostSubject, p RemoteHostPermission, claimed bool) (RemoteHostPermissionState, error) {
	release := func() {
		if claimed {
			m.EndPermissionFlow(p)
		}
	}
	if err := m.authz.Authorize(subj, remoteHostActionAdmin); err != nil {
		release()
		return RemoteHostPermissionUnknown, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		release()
		return RemoteHostPermissionUnknown, apiErr
	}
	if m.env.Permissions == nil {
		release()
		return RemoteHostPermissionUnsupported, nil
	}
	state := m.permissionState(p)
	if state == RemoteHostPermissionGranted {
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
func (m *RemoteHostManager) startPermissionRequest(p RemoteHostPermission) {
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
		if m.permissionState(p) == RemoteHostPermissionGranted {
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
func (m *RemoteHostManager) GuidePermission(ctx context.Context, subj remoteHostSubject, p RemoteHostPermission) (RemoteHostPermissionState, error) {
	return m.guidePermission(ctx, subj, p, false)
}

// GuidePermissionConfirmed continues a flow the caller already claimed.
func (m *RemoteHostManager) GuidePermissionConfirmed(ctx context.Context, subj remoteHostSubject, p RemoteHostPermission) (RemoteHostPermissionState, error) {
	return m.guidePermission(ctx, subj, p, true)
}

// guidePermission opens the drag card for a permission that is still missing.
func (m *RemoteHostManager) guidePermission(_ context.Context, subj remoteHostSubject, p RemoteHostPermission, claimed bool) (RemoteHostPermissionState, error) {
	release := func() {
		if claimed {
			m.EndPermissionFlow(p)
		}
	}
	if err := m.authz.Authorize(subj, remoteHostActionAdmin); err != nil {
		release()
		return RemoteHostPermissionUnknown, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		release()
		return RemoteHostPermissionUnknown, apiErr
	}
	if !m.serverUI {
		release()
		return RemoteHostPermissionUnknown, RemoteHostAPIError(ErrCodePermissionNeedsRestart, "Kong Server must run with --ui to guide permissions.")
	}
	if m.env.Permissions == nil {
		release()
		return RemoteHostPermissionUnsupported, nil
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
func (m *RemoteHostManager) OpenSettingsOrGuide(ctx context.Context, subj remoteHostSubject, p RemoteHostPermission) (RemoteHostPermissionState, error) {
	return m.openSettingsOrGuide(ctx, subj, p, false)
}

// OpenSettingsOrGuideConfirmed continues a flow the caller already claimed.
func (m *RemoteHostManager) OpenSettingsOrGuideConfirmed(ctx context.Context, subj remoteHostSubject, p RemoteHostPermission) (RemoteHostPermissionState, error) {
	return m.openSettingsOrGuide(ctx, subj, p, true)
}

func (m *RemoteHostManager) openSettingsOrGuide(ctx context.Context, subj remoteHostSubject, p RemoteHostPermission, claimed bool) (RemoteHostPermissionState, error) {
	if m.permissionState(p) != RemoteHostPermissionGranted {
		return m.guidePermission(ctx, subj, p, claimed)
	}
	if claimed {
		m.EndPermissionFlow(p)
	}
	if err := m.OpenPermissionSettings(subj, p); err != nil {
		return RemoteHostPermissionUnknown, err
	}
	return RemoteHostPermissionGranted, nil
}

// startPermissionGuide shows the drag card off the RPC goroutine and keeps
// the flow claimed until the user closes it. permissionflow.Guide waits for
// the user, and a closed card is never reopened automatically.
func (m *RemoteHostManager) startPermissionGuide(p RemoteHostPermission) {
	go func() {
		defer m.EndPermissionFlow(p)
		guideCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_, _ = m.env.Permissions.Guide(guideCtx, p)
	}()
}

// promptedIdentity reports whether this signed identity was already asked for
// one permission. It selects between the one system prompt and the guide card.
func (m *RemoteHostManager) promptedIdentity(identity string, p RemoteHostPermission) bool {
	identity = strings.TrimSpace(identity)
	if identity == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	info := m.settings.PromptedIdentities[identity]
	if p == RemoteHostPermissionScreenRecording {
		return info.ScreenRecording
	}
	return info.Accessibility
}

// OpenPermissionSettings opens the relevant pane of System Settings.
func (m *RemoteHostManager) OpenPermissionSettings(subj remoteHostSubject, p RemoteHostPermission) error {
	if err := m.authz.Authorize(subj, remoteHostActionAdmin); err != nil {
		return err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return apiErr
	}
	if m.env.Permissions == nil {
		return RemoteHostAPIError(ErrCodeRemoteHostUnsupported, "Permissions are not available on this platform.")
	}
	return m.env.Permissions.OpenSettings(p)
}

// Displays enumerates shareable displays after view authorization.
func (m *RemoteHostManager) Displays(ctx context.Context, subj remoteHostSubject) ([]RemoteHostDisplay, error) {
	if err := m.authz.Authorize(subj, remoteHostActionEnumerate); err != nil {
		return nil, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return nil, apiErr
	}
	if err := m.requireViewPolicy(subj); err != nil {
		return nil, err
	}
	if st := m.permissionState(RemoteHostPermissionScreenRecording); st != RemoteHostPermissionGranted {
		return nil, RemoteHostAPIError(ErrCodePermissionRequired, "Screen recording is not granted to Kong Server.")
	}
	return m.env.Backend.Displays(ctx)
}

// Windows enumerates shareable windows, excluding Kong's own windows.
func (m *RemoteHostManager) Windows(ctx context.Context, subj remoteHostSubject) ([]RemoteHostWindow, error) {
	if err := m.authz.Authorize(subj, remoteHostActionEnumerate); err != nil {
		return nil, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return nil, apiErr
	}
	if err := m.requireViewPolicy(subj); err != nil {
		return nil, err
	}
	if st := m.permissionState(RemoteHostPermissionScreenRecording); st != RemoteHostPermissionGranted {
		return nil, RemoteHostAPIError(ErrCodePermissionRequired, "Screen recording is not granted to Kong Server.")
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
		return RemoteHostAPIError(ErrCodeRemoteDisabled, "Local screen viewing is turned off in Kong Server.")
	}
	return nil
}

// StartCapture creates one viewer session. Resources are attached only when a
// media connection passes its second authentication.
func (m *RemoteHostManager) StartCapture(ctx context.Context, subj remoteHostSubject, req RemoteHostCaptureOptions) (RemoteHostStartResult, error) {
	if err := m.authz.Authorize(subj, remoteHostActionCapture); err != nil {
		return RemoteHostStartResult{}, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return RemoteHostStartResult{}, apiErr
	}
	if err := m.requireViewPolicy(subj); err != nil {
		return RemoteHostStartResult{}, err
	}
	if st := m.permissionState(RemoteHostPermissionScreenRecording); st != RemoteHostPermissionGranted {
		return RemoteHostStartResult{}, RemoteHostAPIError(ErrCodePermissionRequired, "Screen recording is not granted to Kong Server.")
	}
	if err := m.env.securityBlock(); err != nil {
		return RemoteHostStartResult{}, err
	}
	if m.env.screenLocked() {
		m.mu.Lock()
		autoUnlock := m.settings.AutoUnlockEnabled
		m.mu.Unlock()
		if autoUnlock {
			uCtx, uCancel := context.WithTimeout(ctx, 6*time.Second)
			_, _ = m.TryAutoUnlock(uCtx, subj)
			uCancel()
		}
	}
	req.Target.Kind = strings.ToLower(strings.TrimSpace(req.Target.Kind))
	if req.Target.Kind != "display" && req.Target.Kind != "window" {
		return RemoteHostStartResult{}, NewAPIError(ErrCodeBadRequest, 400, "target.kind must be display or window")
	}
	if req.Target.Kind == "display" && req.Target.DisplayID == 0 {
		return RemoteHostStartResult{}, NewAPIError(ErrCodeBadRequest, 400, "target.display_id is required")
	}
	if req.Target.Kind == "window" && req.Target.WindowID == 0 {
		return RemoteHostStartResult{}, NewAPIError(ErrCodeBadRequest, 400, "target.window_id is required")
	}
	preset := remoteHostResolvePreset(req.Preset, req.Mode, req.Codec)
	req = remoteHostClampCapture(preset, req)
	key := remoteHostEncoderKey(req)

	m.mu.Lock()
	m.pruneSessionsLocked()
	countSessions := func() (int, int) {
		total, owned := 0, 0
		for _, s := range m.sessions {
			if s.state == remoteHostStateClosed {
				continue
			}
			total++
			if s.owner.key == subj.key {
				owned++
			}
		}
		return total, owned
	}
	total, owned := countSessions()
	if owned >= remoteHostMaxPerSubject || total >= remoteHostMaxSessions {
		// Reclaim disconnected reconnecting sessions owned by this subject so
		// rapid reconnects after network drops never hit spurious session_limit.
		var oldest *remoteHostSession
		for _, s := range m.sessions {
			if s.state == remoteHostStateReconnecting && s.owner.key == subj.key {
				if oldest == nil || s.createdAt.Before(oldest.createdAt) {
					oldest = s
				}
			}
		}
		if oldest != nil {
			m.closeSessionLocked(oldest, "replaced")
			total, owned = countSessions()
		}
	}
	if owned >= remoteHostMaxPerSubject || total >= remoteHostMaxSessions {
		m.mu.Unlock()
		m.postStateChange()
		return RemoteHostStartResult{}, RemoteHostAPIError(ErrCodeSessionLimit, "Too many active host sessions.")
	}
	reused := false
	for _, existing := range m.sessions {
		if existing.state != remoteHostStateClosed && existing.encoderKey == key {
			reused = true
			break
		}
	}
	now := m.now()
	session := &remoteHostSession{
		id:           "rhs_" + randomHex(12),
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
		state:        remoteHostStatePending,
		expiresAt:    now.Add(remoteHostPendingTTL),
	}
	m.sessions[session.id] = session
	m.audit.Write(RemoteHostAuditRecord{
		Event: "capture.start", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
		SessionID: session.id, Target: req.Target.Key(), Result: "pending",
	})
	out := RemoteHostStartResult{
		SessionID: session.id,
		Ticket:    m.tickets.issue(session.id, subj.key, subj.pairedClientID, subj.authzVersion, now, remoteHostPendingTTL),
		TTLSec:    int(remoteHostPendingTTL / time.Second),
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
func (m *RemoteHostManager) StopCapture(subj remoteHostSubject, sessionID string) error {
	m.mu.Lock()
	s := m.sessions[sessionID]
	if s == nil || s.state == remoteHostStateClosed {
		m.mu.Unlock()
		return RemoteHostAPIError(ErrCodeSessionExpired, "This session has ended.")
	}
	if subj.kind != remoteHostSubjectLocalUI && s.owner.key != subj.key {
		m.mu.Unlock()
		return RemoteHostAPIError(ErrCodeInvalidTicket, "This session belongs to another device.")
	}
	wasRemote := s.owner.isPairedDevice()
	m.closeSessionLocked(s, "stopped")
	m.audit.Write(RemoteHostAuditRecord{
		Event: "capture.stop", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
		SessionID: sessionID, Result: "ok",
	})
	m.mu.Unlock()
	m.postStateChange()
	m.maybeAutoLockOnDisconnect(wasRemote)
	return nil
}

// CaptureList lists sessions visible to the subject.
func (m *RemoteHostManager) CaptureList(subj remoteHostSubject) ([]RemoteHostSessionSummary, error) {
	if err := m.authz.Authorize(subj, remoteHostActionEnumerate); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.pruneSessionsLocked()
	out := make([]RemoteHostSessionSummary, 0, len(m.sessions))
	for _, s := range m.sessions {
		if subj.kind != remoteHostSubjectLocalUI && s.owner.key != subj.key {
			continue
		}
		if s.state == remoteHostStateClosed {
			continue
		}
		out = append(out, remoteHostSessionSummary(s))
	}
	m.mu.Unlock()
	m.postStateChange()
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out, nil
}

func remoteHostSessionSummary(s *remoteHostSession) RemoteHostSessionSummary {
	viewers := 0
	if s.viewer != nil {
		viewers = 1
	}
	return RemoteHostSessionSummary{
		ID: s.id, Mode: s.mode, Target: s.target, Owner: s.owner.label, Viewers: viewers,
		Codec: s.codec, Width: s.width, Height: s.height, FPS: s.fps,
		StartedAt: s.createdAt, LastActivity: s.lastActivity,
	}
}

// IssueTicket reissues the media ticket inside the reconnect grace window.
func (m *RemoteHostManager) IssueTicket(subj remoteHostSubject, sessionID string) (string, int, error) {
	if err := m.authz.Authorize(subj, remoteHostActionCapture); err != nil {
		return "", 0, err
	}
	now := m.now()
	m.mu.Lock()
	s := m.sessions[sessionID]
	if s == nil || s.state == remoteHostStateClosed {
		m.mu.Unlock()
		return "", 0, RemoteHostAPIError(ErrCodeSessionExpired, "This session has ended.")
	}
	if s.owner.key != subj.key {
		m.mu.Unlock()
		return "", 0, RemoteHostAPIError(ErrCodeInvalidTicket, "This session belongs to another device.")
	}
	if s.state == remoteHostStateConnected {
		m.mu.Unlock()
		return "", 0, RemoteHostAPIError(ErrCodeControlLeaseConflict, "This session already has a media connection.")
	}
	if !now.Before(s.expiresAt) {
		m.closeSessionLocked(s, "expired")
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, RemoteHostAPIError(ErrCodeSessionExpired, "This session has ended.")
	}
	tok := m.tickets.issue(s.id, subj.key, subj.pairedClientID, subj.authzVersion, now, remoteHostPendingTTL)
	m.mu.Unlock()
	return tok, int(remoteHostPendingTTL / time.Second), nil
}

// ConsumeTicket validates and consumes one media ticket for a session.
func (m *RemoteHostManager) ConsumeTicket(sessionID, ticket string, subj remoteHostSubject) error {
	if !m.tickets.consume(ticket, sessionID, subj.key, subj.pairedClientID, subj.authzVersion, m.now()) {
		return RemoteHostAPIError(ErrCodeInvalidTicket, "The media ticket is invalid or expired.")
	}
	return nil
}

// AttachViewer connects one authenticated viewer to a session. It starts the
// shared capture pipeline when this is the first viewer for that encoder.
func (m *RemoteHostManager) AttachViewer(s *remoteHostViewer) error {
	now := m.now()
	m.mu.Lock()
	sess := m.sessions[s.sessionID]
	if sess == nil || sess.state == remoteHostStateClosed {
		m.mu.Unlock()
		return RemoteHostAPIError(ErrCodeSessionExpired, "This session has ended.")
	}
	if sess.viewer != nil {
		m.mu.Unlock()
		return RemoteHostAPIError(ErrCodeControlLeaseConflict, "This session already has a media connection.")
	}
	if !sess.expiresAt.IsZero() && !now.Before(sess.expiresAt) {
		m.closeSessionLocked(sess, "expired")
		m.mu.Unlock()
		m.postStateChange()
		return RemoteHostAPIError(ErrCodeSessionExpired, "This session has ended.")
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
		// Menu bar indicator is best-effort; never drop a remote viewer if the
		// local menu bar UI is unavailable or busy.
		_ = m.ensureIndicatorShown(RemoteHostIndicatorSummary{Viewers: []string{ownerLabel}})
		m.mu.Lock()
		sess = m.sessions[s.sessionID]
		if sess == nil || sess.state == remoteHostStateClosed {
			m.mu.Unlock()
			m.syncIndicator()
			return RemoteHostAPIError(ErrCodeSessionExpired, "This session has ended.")
		}
		if sess.viewer != nil {
			m.mu.Unlock()
			return RemoteHostAPIError(ErrCodeControlLeaseConflict, "This session already has a media connection.")
		}
		if !sess.expiresAt.IsZero() && !m.now().Before(sess.expiresAt) {
			m.closeSessionLocked(sess, "expired")
			m.mu.Unlock()
			m.postStateChange()
			return RemoteHostAPIError(ErrCodeSessionExpired, "This session has ended.")
		}
		if err := m.env.securityBlock(); err != nil {
			m.closeSessionLocked(sess, "security")
			m.mu.Unlock()
			m.postStateChange()
			return err
		}
	}
	sess.viewer = s
	sess.state = remoteHostStateConnected
	sess.lastActivity = now
	// Connected live sessions never expire while the viewer stays attached.
	sess.expiresAt = time.Time{}
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		enc = &remoteHostEncoder{
			key:            sess.encoderKey,
			opts:           sess.opts,
			width:          sess.width,
			height:         sess.height,
			subs:           make(map[*remoteHostViewer]struct{}),
			viewerBitrates: make(map[*remoteHostViewer]int),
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
	m.audit.Write(RemoteHostAuditRecord{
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
func (m *RemoteHostManager) DetachViewer(s *remoteHostViewer) {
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
	if sess.mode == RemoteHostCaptureSnapshot {
		sess.state = remoteHostStateClosed
		delete(m.sessions, sess.id)
	} else {
		sess.state = remoteHostStateReconnecting
		sess.expiresAt = m.now().Add(remoteHostReconnectGrace)
	}
	wasRemote := sess.owner.isPairedDevice() && sess.mode != RemoteHostCaptureSnapshot
	m.mu.Unlock()
	m.postStateChange()
	m.maybeAutoLockOnDisconnect(wasRemote)
}

func (m *RemoteHostManager) dropViewerEncoderLocked(sess *remoteHostSession, viewer *remoteHostViewer) {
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

func (m *RemoteHostManager) closeSessionLocked(sess *remoteHostSession, reason string) {
	if sess.state == remoteHostStateClosed {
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
	sess.state = remoteHostStateClosed
	delete(m.sessions, sess.id)
	m.tickets.invalidateSession(sess.id)
}

func (m *RemoteHostManager) pruneSessionsLocked() {
	now := m.now()
	for _, s := range m.sessions {
		if s.state == remoteHostStateClosed {
			delete(m.sessions, s.id)
			continue
		}
		if !s.expiresAt.IsZero() && !now.Before(s.expiresAt) {
			m.closeSessionLocked(s, "expired")
		}
	}
	// Never revoke a control lease while its viewer is actively connected; only
	// reap orphaned leases whose session is gone or disconnected past idle TTL.
	for _, lease := range m.leases {
		if sess := m.sessions[lease.sessionID]; sess != nil && sess.state == remoteHostStateConnected && sess.viewer != nil {
			continue
		}
		if !now.Before(lease.idleAt.Add(remoteHostLeaseIdle)) {
			m.releaseLeaseLocked(lease, "idle")
		}
	}
}

// Reap drops expired sessions and idle leases. The server's periodic tick uses
// it so state converges even when no remoteHost call arrives.
func (m *RemoteHostManager) Reap() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.pruneSessionsLocked()
	m.mu.Unlock()
	m.postStateChange()
}

func remoteHostCaptureErrorIsHard(err error) (*APIError, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case ErrCodePermissionRequired, ErrCodePermissionDenied, ErrCodeRemoteHostUnsupported:
			return apiErr, true
		}
	}
	return nil, false
}

// runCapture consumes the native backend and fans frames out to viewers.
// For live streams, transient capture interruptions (display sleep/wake,
// resolution change, monitor hotplug, WindowServer reconfiguration) are
// transparently retried in place so viewer streams and control leases stay
// uninterrupted.
func (m *RemoteHostManager) runCapture(ctx context.Context, enc *remoteHostEncoder) {
	defer func() {
		m.mu.Lock()
		enc.started = false
		m.mu.Unlock()
	}()
	backoff := 250 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return
		}
		gotFrame := false
		var captureErr error
		for frame, err := range m.env.Backend.Capture(ctx, enc.key, enc.opts) {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				captureErr = err
				break
			}
			gotFrame = true
			backoff = 250 * time.Millisecond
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
			subs := make([]*remoteHostViewer, 0, len(enc.subs))
			for v := range enc.subs {
				subs = append(subs, v)
			}
			m.mu.Unlock()
			for _, v := range subs {
				v.SendFrame(frame)
			}
		}
		if ctx.Err() != nil {
			return
		}
		if enc.opts.Mode == RemoteHostCaptureSnapshot {
			if captureErr != nil {
				m.mu.Lock()
				for v := range enc.subs {
					if hardErr, ok := remoteHostCaptureErrorIsHard(captureErr); ok {
						v.SendError(hardErr)
					} else {
						v.SendError(RemoteHostAPIError(ErrCodeTargetNotFound, captureErr.Error()))
					}
				}
				m.mu.Unlock()
			}
			return
		}
		if captureErr != nil {
			if hardErr, ok := remoteHostCaptureErrorIsHard(captureErr); ok {
				m.mu.Lock()
				for v := range enc.subs {
					v.SendError(hardErr)
				}
				m.mu.Unlock()
				return
			}
			if m.logger != nil {
				m.logger.Printf("remotehost capture transient error (retrying in %s): key=%s err=%v", backoff, enc.key, captureErr)
			}
		} else if !gotFrame {
			// Backend ended cleanly without emitting frames (e.g. test fake stream).
			return
		}
		m.mu.Lock()
		hasSubs := enc.started && len(enc.subs) > 0
		m.mu.Unlock()
		if !hasSubs {
			return
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < time.Second {
			backoff *= 2
			if backoff > time.Second {
				backoff = time.Second
			}
		}
	}
}

// EncoderConfig returns the current codec configuration for a session.
func (m *RemoteHostManager) EncoderConfig(sessionID string) (RemoteHostStreamConfigMessage, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sessionID]
	if sess == nil {
		return RemoteHostStreamConfigMessage{}, false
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
	cfg := NewRemoteHostStreamConfig(sessionID, sess.codec, width, height, sess.fps, avcc, "")
	return cfg, true
}

// RequestKeyframe asks the shared encoder for an IDR.
func (m *RemoteHostManager) RequestKeyframe(ctx context.Context, sessionID string) error {
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil {
		m.mu.Unlock()
		return RemoteHostAPIError(ErrCodeSessionExpired, "This session has ended.")
	}
	key := sess.encoderKey
	m.mu.Unlock()
	return m.env.Backend.RequestKeyframe(ctx, key)
}

// SetBitrate adapts the shared encoder's target bitrate in response to GCC
// bandwidth estimation. When multiple viewers share an encoder, the lowest
// active viewer budget wins so slower links are never overwhelmed.
func (m *RemoteHostManager) SetBitrate(ctx context.Context, sessionID string, bps int) error {
	if bps < remoteHostRelayBitrateMinBps {
		bps = remoteHostRelayBitrateMinBps
	}
	if bps > remoteHostBitrateMaxBps {
		bps = remoteHostBitrateMaxBps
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
		enc.viewerBitrates = make(map[*remoteHostViewer]int)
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

	if setter, ok := backend.(remoteHostBitrateSetter); ok {
		return setter.SetBitrate(ctx, key, target)
	}
	return nil
}

// GetClipboard reads the host pasteboard text for an authenticated viewer
// session when the host pasteboard changeCount has advanced.
func (m *RemoteHostManager) GetClipboard(ctx context.Context, subj remoteHostSubject, sessionID string, lastChangeCount int64) (RemoteHostClipboardSnapshot, error) {
	if err := m.env.securityBlock(); err != nil {
		return RemoteHostClipboardSnapshot{}, err
	}
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != remoteHostStateConnected || sess.viewer == nil || sess.owner.key != subj.key {
		m.mu.Unlock()
		return RemoteHostClipboardSnapshot{}, RemoteHostAPIError(ErrCodeSessionExpired, "This session is not connected.")
	}
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(remoteHostClipboardBackend)
	if !ok {
		return RemoteHostClipboardSnapshot{}, nil
	}
	return cb.GetClipboard(ctx, lastChangeCount)
}

// SetClipboard writes UTF-8 text to the host pasteboard. It requires an active
// control lease on the session and never logs the clipboard contents.
func (m *RemoteHostManager) SetClipboard(ctx context.Context, subj remoteHostSubject, sessionID, leaseID, text string) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	if err := m.env.securityBlock(); err != nil {
		return err
	}
	m.mu.Lock()
	lease := m.activeLeaseLocked(sessionID, leaseID)
	if lease == nil || lease.subject.key != subj.key {
		m.mu.Unlock()
		return RemoteHostAPIError(ErrCodeControlLeaseRequired, "Take control before sending clipboard text.")
	}
	lease.idleAt = m.now()
	backend := m.env.Backend
	m.audit.Write(RemoteHostAuditRecord{
		Event: "clipboard.set", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
		SessionID: sessionID, Result: "ok",
	})
	m.mu.Unlock()
	cb, ok := backend.(remoteHostClipboardBackend)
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
func (m *RemoteHostManager) SetClipboardImage(ctx context.Context, subj remoteHostSubject, sessionID, leaseID string, png []byte) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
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
		return RemoteHostAPIError(ErrCodeControlLeaseRequired, "Take control before sending clipboard image.")
	}
	lease.idleAt = m.now()
	backend := m.env.Backend
	m.audit.Write(RemoteHostAuditRecord{
		Event: "clipboard.set_image", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
		SessionID: sessionID, Result: "ok",
	})
	m.mu.Unlock()
	cb, ok := backend.(remoteHostClipboardImageBackend)
	if !ok {
		return nil
	}
	return cb.SetClipboardImage(ctx, png)
}

// CursorShape returns the normalized host cursor shape for an active viewer.
func (m *RemoteHostManager) CursorShape(ctx context.Context, sessionID string) (string, error) {
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != remoteHostStateConnected || sess.viewer == nil {
		m.mu.Unlock()
		return "", nil
	}
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(remoteHostCursorBackend)
	if !ok {
		return "", nil
	}
	return cb.CursorShape(ctx)
}

// CursorState returns the normalized host cursor shape and 0..1 coordinates on
// the session's display.
func (m *RemoteHostManager) CursorState(ctx context.Context, sessionID string) (RemoteHostCursorState, error) {
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != remoteHostStateConnected || sess.viewer == nil {
		m.mu.Unlock()
		return RemoteHostCursorState{}, nil
	}
	displayID := sess.target.DisplayID
	backend := m.env.Backend
	m.mu.Unlock()
	if cb, ok := backend.(remoteHostCursorStateBackend); ok {
		return cb.CursorState(ctx, displayID)
	}
	if cb, ok := backend.(remoteHostCursorBackend); ok {
		shape, err := cb.CursorShape(ctx)
		return RemoteHostCursorState{Shape: shape}, err
	}
	return RemoteHostCursorState{}, nil
}

// DisplayModes lists selectable display modes for one host display.
func (m *RemoteHostManager) DisplayModes(ctx context.Context, subj remoteHostSubject, displayID uint32) ([]RemoteHostDisplayMode, error) {
	if err := m.authz.Authorize(subj, remoteHostActionEnumerate); err != nil {
		return nil, err
	}
	if err := m.env.securityBlock(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(remoteHostDisplayModeBackend)
	if !ok {
		return []RemoteHostDisplayMode{}, nil
	}
	return cb.DisplayModes(ctx, displayID)
}

// SetDisplayMode switches one host display to a requested resolution while the
// caller holds control. The original mode is restored automatically when all
// sessions close.
func (m *RemoteHostManager) SetDisplayMode(ctx context.Context, subj remoteHostSubject, displayID uint32, width, height int, hidpi bool) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	if err := m.env.securityBlock(); err != nil {
		return err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(remoteHostDisplayModeBackend)
	if !ok {
		return RemoteHostAPIError(ErrCodeRemoteHostUnsupported, "Display mode switching is unavailable.")
	}
	return cb.SetDisplayMode(ctx, displayID, width, height, hidpi)
}

// RestoreDisplayModes restores any display resolutions changed during remote
// control sessions.
func (m *RemoteHostManager) RestoreDisplayModes(ctx context.Context, subj remoteHostSubject) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(remoteHostDisplayModeBackend)
	if !ok {
		return nil
	}
	return cb.RestoreDisplayModes(ctx)
}

// EnsureVirtualDisplay creates or resizes Kong's session-scoped virtual display
// to match the viewer's viewport aspect ratio and HiDPI density.
func (m *RemoteHostManager) EnsureVirtualDisplay(ctx context.Context, subj remoteHostSubject, width, height int, hidpi bool) (RemoteHostDisplay, error) {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return RemoteHostDisplay{}, err
	}
	if err := m.env.securityBlock(); err != nil {
		return RemoteHostDisplay{}, err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	vb, ok := backend.(remoteHostVirtualDisplayBackend)
	if !ok {
		return RemoteHostDisplay{}, RemoteHostAPIError(ErrCodeRemoteHostUnsupported, "Virtual displays are unavailable on this host.")
	}
	disp, err := vb.EnsureVirtualDisplay(ctx, width, height, hidpi)
	if err != nil {
		return RemoteHostDisplay{}, err
	}
	m.mu.Lock()
	m.virtualDisplayID = disp.ID
	m.virtualDisplayOwner = subj.key
	m.virtualDisplayCreatedAt = m.now()
	m.mu.Unlock()
	return disp, nil
}

// DestroyVirtualDisplay tears down Kong's session-scoped virtual display.
func (m *RemoteHostManager) DestroyVirtualDisplay(ctx context.Context, subj remoteHostSubject) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.virtualDisplayID = 0
	m.virtualDisplayOwner = ""
	m.virtualDisplayCreatedAt = time.Time{}
	m.mu.Unlock()
	vb, ok := backend.(remoteHostVirtualDisplayBackend)
	if !ok {
		return nil
	}
	return vb.DestroyVirtualDisplay(ctx)
}

func (m *RemoteHostManager) Apps(ctx context.Context, subj remoteHostSubject) ([]RemoteHostApp, error) {
	if err := m.authz.Authorize(subj, remoteHostActionEnumerate); err != nil {
		return nil, err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	wb, ok := backend.(remoteHostAppWorkspaceBackend)
	if !ok {
		return []RemoteHostApp{}, nil
	}
	return wb.Apps(ctx)
}

func (m *RemoteHostManager) OpenApp(ctx context.Context, subj remoteHostSubject, bundleID, path string) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	if err := m.env.securityBlock(); err != nil {
		return err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	wb, ok := backend.(remoteHostAppWorkspaceBackend)
	if !ok {
		return RemoteHostAPIError(ErrCodeRemoteHostUnsupported, "App workspace control is unavailable on this host.")
	}
	return wb.OpenApp(ctx, bundleID, path)
}

func (m *RemoteHostManager) FocusWindow(ctx context.Context, subj remoteHostSubject, pid int, windowID, displayID uint32, fit bool) (RemoteHostWindowPlacement, error) {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return RemoteHostWindowPlacement{}, err
	}
	if err := m.env.securityBlock(); err != nil {
		return RemoteHostWindowPlacement{}, err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	wb, ok := backend.(remoteHostAppWorkspaceBackend)
	if !ok {
		return RemoteHostWindowPlacement{}, RemoteHostAPIError(ErrCodeRemoteHostUnsupported, "Window placement is unavailable on this host.")
	}
	return wb.FocusWindow(ctx, pid, windowID, displayID, fit)
}

func (m *RemoteHostManager) WindowAction(ctx context.Context, subj remoteHostSubject, pid int, windowID uint32, action string) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	if err := m.env.securityBlock(); err != nil {
		return err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	wb, ok := backend.(remoteHostAppWorkspaceBackend)
	if !ok {
		return RemoteHostAPIError(ErrCodeRemoteHostUnsupported, "Window actions are unavailable on this host.")
	}
	return wb.WindowAction(ctx, pid, windowID, action)
}

func (m *RemoteHostManager) WindowSnapshot(ctx context.Context, subj remoteHostSubject, windowID uint32) ([]byte, error) {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return nil, err
	}
	if err := m.env.securityBlock(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	sb, ok := backend.(remoteHostWindowSnapshotBackend)
	if !ok {
		return nil, RemoteHostAPIError(ErrCodeRemoteHostUnsupported, "Window snapshots are unavailable on this host.")
	}
	return sb.WindowSnapshot(ctx, windowID)
}

func (m *RemoteHostManager) RestoreWindows(ctx context.Context, subj remoteHostSubject) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	wb, ok := backend.(remoteHostAppWorkspaceBackend)
	if !ok {
		return nil
	}
	return wb.RestoreWindows(ctx)
}

func (m *RemoteHostManager) cleanupOrphanVirtualDisplay(force bool) {
	m.mu.Lock()
	vdID := m.virtualDisplayID
	if vdID == 0 {
		m.mu.Unlock()
		return
	}
	backend := m.env.Backend
	if !force {
		for _, s := range m.sessions {
			if s.state != remoteHostStateClosed && s.target.Kind == "display" && s.target.DisplayID == vdID {
				m.mu.Unlock()
				return
			}
		}
		// Keep a short grace window right after ensure so the client's
		// immediate remoteHost.capture.start RPC can attach to the new display.
		if !m.virtualDisplayCreatedAt.IsZero() && m.now().Sub(m.virtualDisplayCreatedAt) < 15*time.Second {
			m.mu.Unlock()
			return
		}
	}
	m.virtualDisplayID = 0
	m.virtualDisplayOwner = ""
	m.virtualDisplayCreatedAt = time.Time{}
	m.mu.Unlock()
	if vb, ok := backend.(remoteHostVirtualDisplayBackend); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = vb.DestroyVirtualDisplay(ctx)
		cancel()
	}
}

// ValidateControlLease checks that the caller holds an active control lease
// for sessionID and refreshes its idle timestamp.
func (m *RemoteHostManager) ValidateControlLease(subj remoteHostSubject, sessionID, leaseID string) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	if err := m.env.securityBlock(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	lease := m.activeLeaseLocked(sessionID, leaseID)
	if lease == nil || lease.subject.key != subj.key {
		return RemoteHostAPIError(ErrCodeControlLeaseRequired, "Take control before transferring files.")
	}
	lease.idleAt = m.now()
	return nil
}

// --- control leases ---

// ControlAcquire returns the single input lease for the logged-in graphical
// session. The kernel file lock is shared across endpoints.
func (m *RemoteHostManager) ControlAcquire(ctx context.Context, subj remoteHostSubject, sessionID string) (string, int, error) {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return "", 0, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return "", 0, apiErr
	}
	if st := m.permissionState(RemoteHostPermissionAccessibility); st != RemoteHostPermissionGranted {
		return "", 0, RemoteHostAPIError(ErrCodePermissionRequired, "Accessibility is not granted to Kong Server.")
	}
	if err := m.env.securityBlock(); err != nil {
		return "", 0, err
	}
	now := m.now()
	m.mu.Lock()
	m.pruneSessionsLocked()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != remoteHostStateConnected || sess.viewer == nil {
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, RemoteHostAPIError(ErrCodeControlLeaseRequired, "Open a connected display session first.")
	}
	if sess.owner.key != subj.key {
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, RemoteHostAPIError(ErrCodeInvalidTicket, "This session belongs to another device.")
	}
	if sess.target.Kind != "display" {
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, RemoteHostAPIError(ErrCodeTargetReadOnly, "Window sessions are view-only.")
	}
	if sess.leaseID != "" {
		if lease := m.leases[sess.leaseID]; lease != nil {
			id := lease.id
			lease.idleAt = now
			m.mu.Unlock()
			m.postStateChange()
			return id, int(remoteHostLeaseIdle / time.Second), nil
		}
	}
	for _, other := range m.leases {
		if other.sessionID != sessionID {
			m.mu.Unlock()
			m.postStateChange()
			return "", 0, RemoteHostAPIError(ErrCodeControlLeaseConflict, "Another client is controlling this Mac.")
		}
	}
	if !m.indicatorShown {
		m.mu.Unlock()
		// Menu bar indicator is best-effort; never block control if unavailable.
		_ = m.ensureIndicatorShown(RemoteHostIndicatorSummary{Controllers: []string{subj.label}})
		m.mu.Lock()
		now = m.now()
		m.pruneSessionsLocked()
		sess = m.sessions[sessionID]
		if sess == nil || sess.state != remoteHostStateConnected || sess.viewer == nil {
			m.mu.Unlock()
			m.postStateChange()
			return "", 0, RemoteHostAPIError(ErrCodeControlLeaseRequired, "Open a connected display session first.")
		}
		if sess.owner.key != subj.key {
			m.mu.Unlock()
			m.postStateChange()
			return "", 0, RemoteHostAPIError(ErrCodeInvalidTicket, "This session belongs to another device.")
		}
		for _, other := range m.leases {
			if other.sessionID != sessionID {
				m.mu.Unlock()
				m.postStateChange()
				return "", 0, RemoteHostAPIError(ErrCodeControlLeaseConflict, "Another client is controlling this Mac.")
			}
		}
	}
	if m.leaseFile != nil {
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, RemoteHostAPIError(ErrCodeControlLeaseConflict, "Another client is controlling this Mac.")
	}
	{
		lock, err := acquireRemoteHostControlLock(now)
		if err != nil {
			m.mu.Unlock()
			m.postStateChange()
			return "", 0, RemoteHostAPIError(ErrCodeControlLeaseConflict, "Another client is controlling this Mac.")
		}
		m.leaseFile = lock
	}
	lease := &remoteHostLease{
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
	m.audit.Write(RemoteHostAuditRecord{
		Event: "control.acquire", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
		SessionID: sessionID, Target: sess.target.Key(), Result: "ok",
	})
	leaseID := lease.id
	m.mu.Unlock()
	m.postStateChange()
	return leaseID, int(remoteHostLeaseIdle / time.Second), nil
}

// ControlRelease ends one lease and lifts anything it left pressed.
func (m *RemoteHostManager) ControlRelease(subj remoteHostSubject, sessionID, leaseID string) error {
	m.mu.Lock()
	lease := m.leases[leaseID]
	if lease == nil || lease.sessionID != sessionID {
		m.mu.Unlock()
		return RemoteHostAPIError(ErrCodeControlLeaseRequired, "This control lease is not active.")
	}
	if subj.kind != remoteHostSubjectLocalUI && lease.subject.key != subj.key {
		m.mu.Unlock()
		return RemoteHostAPIError(ErrCodeControlLeaseRequired, "This control lease belongs to another device.")
	}
	m.releaseLeaseLocked(lease, "released")
	m.mu.Unlock()
	m.postStateChange()
	return nil
}

func (m *RemoteHostManager) releaseLeaseForSessionLocked(sess *remoteHostSession, reason string) {
	if sess.leaseID == "" {
		return
	}
	if lease := m.leases[sess.leaseID]; lease != nil {
		m.releaseLeaseLocked(lease, reason)
	}
	sess.leaseID = ""
}

func (m *RemoteHostManager) releaseLeaseLocked(lease *remoteHostLease, reason string) {
	delete(m.leases, lease.id)
	var notifyViewer *remoteHostViewer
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
	m.audit.Write(RemoteHostAuditRecord{
		Event: "control.release", PrincipalKind: lease.subject.kind, DesktopDeviceID: lease.subject.pairedClientID,
		SessionID: lease.sessionID, Result: reason,
	})
	if notifyViewer != nil {
		leaseID := lease.id
		go notifyViewer.SendControlReleased(leaseID, reason)
	}
}

func (m *RemoteHostManager) releaseLeaseInputsLocked(lease *remoteHostLease) {
	if m.env.Backend == nil {
		lease.pressedKeys = make(map[string]struct{})
		lease.pressedButtons = make(map[string]struct{})
		return
	}
	if len(lease.pressedKeys) == 0 && len(lease.pressedButtons) == 0 {
		return
	}
	rel := remoteHostPendingInputRelease{displayID: lease.displayID}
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

func (m *RemoteHostManager) flushInputReleases() {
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
	var events []RemoteHostInputEvent
	for _, item := range pending {
		for _, key := range item.keys {
			if strings.HasPrefix(key, "kc:") {
				if code, err := strconv.Atoi(strings.TrimPrefix(key, "kc:")); err == nil {
					events = append(events, RemoteHostInputEvent{Kind: "key_up", DisplayID: item.displayID, HasKeyCode: true, KeyCode: code})
					continue
				}
			}
			events = append(events, RemoteHostInputEvent{Kind: "key_up", DisplayID: item.displayID, Key: key})
		}
		for _, button := range item.buttons {
			events = append(events, RemoteHostInputEvent{Kind: "mouse_up", DisplayID: item.displayID, Button: button})
		}
	}
	if len(events) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = backend.SendInput(ctx, events)
		cancel()
	}
}

func (m *RemoteHostManager) postStateChange() {
	m.flushInputReleases()
	m.cleanupOrphanVirtualDisplay(false)
	m.syncIndicator()
	m.syncSecurityWatcher()
}

// syncSecurityWatcher is a no-op because lock screen and secure input never
// terminate live remote-desktop sessions (zero background wakeups).
func (m *RemoteHostManager) syncSecurityWatcher() {
	m.mu.Lock()
	cancel := m.securityWatchCancel
	m.securityWatchCancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *RemoteHostManager) activeLeaseLocked(sessionID, leaseID string) *remoteHostLease {
	lease := m.leases[leaseID]
	if lease == nil || lease.sessionID != sessionID {
		return nil
	}
	if sess := m.sessions[sessionID]; sess != nil && sess.state == remoteHostStateConnected && sess.viewer != nil {
		return lease
	}
	now := m.now()
	if now.Sub(lease.idleAt) >= remoteHostLeaseIdle {
		m.releaseLeaseLocked(lease, "idle")
		return nil
	}
	return lease
}

// TouchLease records control activity so the idle timer restarts.
func (m *RemoteHostManager) TouchLease(sessionID, leaseID string) {
	m.mu.Lock()
	if lease := m.leases[leaseID]; lease != nil && lease.sessionID == sessionID {
		lease.idleAt = m.now()
	}
	m.mu.Unlock()
}

// --- indicator ---

func (m *RemoteHostManager) ensureIndicatorShown(fallback RemoteHostIndicatorSummary) error {
	m.indicatorMu.Lock()
	defer m.indicatorMu.Unlock()
	m.mu.Lock()
	ind := m.env.Indicator
	shown := m.indicatorShown
	summary := m.indicatorSummaryLocked()
	m.mu.Unlock()
	if ind == nil {
		return RemoteHostAPIError(ErrCodeIndicatorUnavailable, "The sharing indicator is not available.")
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
		return RemoteHostAPIError(ErrCodeIndicatorUnavailable, "The sharing indicator could not be shown.")
	}
	m.indicatorReady = true
	m.indicatorShown = true
	m.indicatorKey = remoteHostIndicatorKey(summary)
	m.mu.Unlock()
	return nil
}

func (m *RemoteHostManager) syncIndicator() {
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
	key := remoteHostIndicatorKey(summary)
	if key == m.indicatorKey {
		m.mu.Unlock()
		return
	}
	m.indicatorReady = true
	m.indicatorKey = key
	m.mu.Unlock()
	ind.Update(summary)
}

// remoteHostIndicatorKey builds a stable key for one indicator summary so equal
// state never redraws the menu bar.
func remoteHostIndicatorKey(summary RemoteHostIndicatorSummary) string {
	viewers := append([]string(nil), summary.Viewers...)
	controllers := append([]string(nil), summary.Controllers...)
	sort.Strings(viewers)
	sort.Strings(controllers)
	return strings.Join(viewers, "\x00") + "\x01" + strings.Join(controllers, "\x00")
}

func (m *RemoteHostManager) indicatorSummaryLocked() RemoteHostIndicatorSummary {
	var summary RemoteHostIndicatorSummary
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

// InvalidateIndicator records that the local menu-bar indicator became
// unavailable without interrupting active remote desktop sessions.
func (m *RemoteHostManager) InvalidateIndicator() {
	m.mu.Lock()
	m.indicatorReady = false
	m.indicatorShown = false
	m.indicatorKey = ""
	m.mu.Unlock()
}

// SetIndicatorReady installs the result reported by the UI layer.
func (m *RemoteHostManager) SetIndicatorReady(ready bool, indicator RemoteHostIndicator) {
	m.mu.Lock()
	if indicator != nil {
		m.env.Indicator = indicator
	}
	m.indicatorReady = ready
	if !ready {
		m.indicatorShown = false
		m.indicatorKey = ""
	}
	m.mu.Unlock()
}

// CheckSecurity stops remote sessions when the Mac locks or secure input
// begins. It returns the observed blocking error, if any.
func (m *RemoteHostManager) CheckSecurity() *APIError {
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
func (m *RemoteHostManager) Busy() (streams int, leases int) {
	if m == nil {
		return 0, 0
	}
	m.mu.Lock()
	m.pruneSessionsLocked()
	for _, s := range m.sessions {
		if s.state != remoteHostStateClosed {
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
func (m *RemoteHostManager) StopAll(subj remoteHostSubject) error {
	if subj.kind == remoteHostSubjectUnverified {
		return RemoteHostAPIError(ErrCodeDesktopIdentityRequired, "A verified identity is required.")
	}
	isGlobal := subj.kind == remoteHostSubjectLocalUI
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
func (m *RemoteHostManager) Close() {
	m.mu.Lock()
	m.closed = true
	for _, s := range m.sessions {
		m.closeSessionLocked(s, "server_stopping")
	}
	for _, l := range m.leases {
		m.releaseLeaseLocked(l, "server_stopping")
	}
	m.mu.Unlock()
	m.syncKeepAwake()
	m.cleanupOrphanVirtualDisplay(true)
	m.postStateChange()
	if m.env.Backend != nil {
		_ = m.env.Backend.Close()
	}
}

// --- settings & audit ---

func (m *RemoteHostManager) Settings() RemoteHostSettings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings
}

// SetSettings applies local policy. Only a local UI subject may call it.
func (m *RemoteHostManager) SetSettings(subj remoteHostSubject, in RemoteHostSettings) error {
	if err := m.authz.Authorize(subj, remoteHostActionAdmin); err != nil {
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
		in.MaxSessionMinutes = remoteHostDefaultMinute
	}
	if in.AuditRetentionDays == 0 {
		in.AuditRetentionDays = remoteHostDefaultKeepDay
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
func (m *RemoteHostManager) RecordPrompt(identity string, p RemoteHostPermission) {
	identity = strings.TrimSpace(identity)
	if identity == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.settings.PromptedIdentities == nil {
		m.settings.PromptedIdentities = make(map[string]RemoteHostPromptInfo)
	}
	info := m.settings.PromptedIdentities[identity]
	if p == RemoteHostPermissionScreenRecording {
		info.ScreenRecording = true
	} else {
		info.Accessibility = true
	}
	info.UpdatedAt = m.now()
	m.settings.PromptedIdentities[identity] = info
	_ = m.saveSettingsLocked()
}

// AuditRecords returns recent audit lines, newest first.
func (m *RemoteHostManager) AuditRecords(subj remoteHostSubject, limit int) ([]RemoteHostAuditRecord, error) {
	if err := m.authz.Authorize(subj, remoteHostActionAdmin); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	return m.audit.Read(limit)
}

// Audit writes one record on behalf of the manager.
func (m *RemoteHostManager) Audit(rec RemoteHostAuditRecord) {
	m.audit.Write(rec)
}

// errRemoteHostClosed guards late calls during shutdown.
var errRemoteHostClosed = errors.New("remotehost: manager closed")

// serverBundleIdentity is the signed identity recorded with prompt history. It
// is stable across normal upgrades of the same Developer ID app.
func (m *RemoteHostManager) serverBundleIdentity() string {
	if m.env.Backend != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if info, err := m.env.Backend.Info(ctx); err == nil && info.BundleID != "" {
			return info.BundleID + "@" + info.TeamID
		}
	}
	return ServerBundleID
}

func (m *RemoteHostManager) ensureOpen() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errRemoteHostClosed
	}
	return nil
}

var _ = fmt.Sprintf

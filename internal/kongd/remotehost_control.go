//go:build !ios && !android

package kongd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"kong/internal/kongproto"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DisplayModes lists selectable display modes for one host display.
func (m *RemoteHostManager) DisplayModes(ctx context.Context, subj remoteHostSubject, displayID uint32) ([]kongproto.RemoteHostDisplayMode, error) {
	if err := m.authz.Authorize(subj, remoteHostActionEnumerate); err != nil {
		return nil, err
	}
	if err := m.env.SecurityBlock(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(remoteHostDisplayModeBackend)
	if !ok {
		return []kongproto.RemoteHostDisplayMode{}, nil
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
	if err := m.env.SecurityBlock(); err != nil {
		return err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(remoteHostDisplayModeBackend)
	if !ok {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Display mode switching is unavailable.")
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
func (m *RemoteHostManager) EnsureVirtualDisplay(ctx context.Context, subj remoteHostSubject, width, height int, hidpi bool) (kongproto.RemoteHostDisplay, error) {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return kongproto.RemoteHostDisplay{}, err
	}
	if err := m.env.SecurityBlock(); err != nil {
		return kongproto.RemoteHostDisplay{}, err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	vb, ok := backend.(remoteHostVirtualDisplayBackend)
	if !ok {
		return kongproto.RemoteHostDisplay{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Virtual displays are unavailable on this host.")
	}
	m.virtualDisplay.calls.Lock()
	defer m.virtualDisplay.calls.Unlock()
	disp, err := vb.EnsureVirtualDisplay(ctx, width, height, hidpi)
	if err != nil {
		return kongproto.RemoteHostDisplay{}, err
	}
	m.mu.Lock()
	m.virtualDisplay.id, m.virtualDisplay.madeAt = disp.ID, m.now()
	m.mu.Unlock()
	return disp, nil
}

// DestroyVirtualDisplay removes the display that Kong made and returns those
// that are there then. The system takes a moment to bring a real one back.
func (m *RemoteHostManager) DestroyVirtualDisplay(ctx context.Context, subj remoteHostSubject) ([]kongproto.RemoteHostDisplay, error) {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return nil, err
	}
	if err := m.removeVirtualDisplay(ctx); err != nil {
		return nil, err
	}
	for until := time.Now().Add(displaysReturnWait); ; {
		displays, err := m.Displays(ctx, subj)
		if err != nil {
			return nil, nil // the viewer asks for them itself
		}
		if slices.ContainsFunc(displays, func(d kongproto.RemoteHostDisplay) bool { return !d.MadeByKong() }) || !time.Now().Before(until) {
			return displays, nil
		}
		select {
		case <-ctx.Done():
			return displays, nil
		case <-time.After(displaysReturnEvery):
		}
	}
}

func (m *RemoteHostManager) Apps(ctx context.Context, subj remoteHostSubject) ([]kongproto.RemoteHostApp, error) {
	if err := m.authz.Authorize(subj, remoteHostActionEnumerate); err != nil {
		return nil, err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	wb, ok := backend.(remoteHostAppWorkspaceBackend)
	if !ok {
		return []kongproto.RemoteHostApp{}, nil
	}
	return wb.Apps(ctx)
}

func (m *RemoteHostManager) OpenApp(ctx context.Context, subj remoteHostSubject, bundleID, path string) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	if err := m.env.SecurityBlock(); err != nil {
		return err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	wb, ok := backend.(remoteHostAppWorkspaceBackend)
	if !ok {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "App workspace control is unavailable on this host.")
	}
	return wb.OpenApp(ctx, bundleID, path)
}

func (m *RemoteHostManager) FocusWindow(ctx context.Context, subj remoteHostSubject, pid int, windowID, displayID uint32, fit bool) (kongproto.RemoteHostWindowPlacement, error) {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return kongproto.RemoteHostWindowPlacement{}, err
	}
	if err := m.env.SecurityBlock(); err != nil {
		return kongproto.RemoteHostWindowPlacement{}, err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	wb, ok := backend.(remoteHostAppWorkspaceBackend)
	if !ok {
		return kongproto.RemoteHostWindowPlacement{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Window placement is unavailable on this host.")
	}
	return wb.FocusWindow(ctx, pid, windowID, displayID, fit)
}

func (m *RemoteHostManager) WindowAction(ctx context.Context, subj remoteHostSubject, pid int, windowID uint32, action string) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	if err := m.env.SecurityBlock(); err != nil {
		return err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	wb, ok := backend.(remoteHostAppWorkspaceBackend)
	if !ok {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Window actions are unavailable on this host.")
	}
	return wb.WindowAction(ctx, pid, windowID, action)
}

func (m *RemoteHostManager) WindowSnapshot(ctx context.Context, subj remoteHostSubject, windowID uint32) ([]byte, error) {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return nil, err
	}
	if err := m.env.SecurityBlock(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	sb, ok := backend.(remoteHostWindowSnapshotBackend)
	if !ok {
		return nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Window snapshots are unavailable on this host.")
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

// removeVirtualDisplay removes the display that Kong made, if there is one.
func (m *RemoteHostManager) removeVirtualDisplay(ctx context.Context) error {
	m.virtualDisplay.calls.Lock()
	defer m.virtualDisplay.calls.Unlock()
	m.mu.Lock()
	m.virtualDisplay.id = 0
	vb, ok := m.env.Backend.(remoteHostVirtualDisplayBackend)
	m.mu.Unlock()
	if !ok {
		return nil
	}
	return vb.DestroyVirtualDisplay(ctx)
}

// dropOrphanVirtualDisplay removes the display that Kong made once nobody looks
// at it. The system takes seconds for that, which no request waits for.
func (m *RemoteHostManager) dropOrphanVirtualDisplay() {
	m.mu.Lock()
	orphan := m.virtualDisplayOrphanedLocked()
	m.mu.Unlock()
	if !orphan {
		return
	}
	go func() {
		m.virtualDisplay.calls.Lock()
		defer m.virtualDisplay.calls.Unlock()
		m.mu.Lock()
		// It may have been removed, or made anew, since.
		orphan := m.virtualDisplayOrphanedLocked()
		if orphan {
			m.virtualDisplay.id = 0
		}
		vb, ok := m.env.Backend.(remoteHostVirtualDisplayBackend)
		m.mu.Unlock()
		if !orphan || !ok {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), virtualDisplayRemovalLimit)
		defer cancel()
		_ = vb.DestroyVirtualDisplay(ctx)
	}()
}

const (
	virtualDisplayRemovalLimit = 3 * time.Second
	// displaysReturnWait is how long a real display may take to come back once
	// Kong's own is gone, looked at every displaysReturnEvery.
	displaysReturnWait  = 2 * time.Second
	displaysReturnEvery = 50 * time.Millisecond
	// virtualDisplayGrace is how long a viewer has to begin showing the display
	// it asked for.
	virtualDisplayGrace = 15 * time.Second
)

func (m *RemoteHostManager) virtualDisplayOrphanedLocked() bool {
	vd := &m.virtualDisplay
	if vd.id == 0 || m.now().Sub(vd.madeAt) < virtualDisplayGrace {
		return false
	}
	for _, s := range m.sessions {
		if s.state != remoteHostStateClosed && s.target.Kind == "display" && s.target.DisplayID == vd.id {
			return false
		}
	}
	return true
}

// ValidateControlLease checks that the caller holds an active control lease
// for sessionID and refreshes its idle timestamp.
func (m *RemoteHostManager) ValidateControlLease(subj remoteHostSubject, sessionID, leaseID string) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	if err := m.env.SecurityBlock(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	lease := m.activeLeaseLocked(sessionID, leaseID)
	if lease == nil || lease.subject.key != subj.key {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseRequired, "Take control before transferring files.")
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
	if st := m.permissionState(kongproto.RemoteHostPermissionAccessibility); st != kongproto.RemoteHostPermissionGranted {
		return "", 0, kongproto.RemoteHostAPIError(kongproto.ErrCodePermissionRequired, "Accessibility is not granted to Kong Server.")
	}
	if err := m.env.SecurityBlock(); err != nil {
		return "", 0, err
	}
	now := m.now()
	m.mu.Lock()
	m.pruneSessionsLocked()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != remoteHostStateConnected || sess.viewer == nil {
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseRequired, "Open a connected display session first.")
	}
	if sess.owner.key != subj.key {
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, kongproto.RemoteHostAPIError(kongproto.ErrCodeInvalidTicket, "This session belongs to another device.")
	}
	if sess.target.Kind != "display" {
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetReadOnly, "Window sessions are view-only.")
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
	m.supersedeSameSubjectLeasesLocked(subj, sessionID)
	for _, other := range m.leases {
		if other.sessionID != sessionID {
			m.mu.Unlock()
			m.postStateChange()
			return "", 0, kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseConflict, "Another client is controlling this Mac.")
		}
	}
	if m.leaseFile != nil {
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseConflict, "Another client is controlling this Mac.")
	}
	{
		lock, err := acquireRemoteHostControlLock(now)
		if err != nil {
			m.mu.Unlock()
			m.postStateChange()
			return "", 0, kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseConflict, "Another client is controlling this Mac.")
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
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "control.acquire", PrincipalKind: subj.kind, DeviceKey: subj.deviceKey,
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
		sess := m.sessions[sessionID]
		idempotent := lease == nil && (sess == nil ||
			((subj.kind == remoteHostSubjectLocalUI || sess.owner.key == subj.key) &&
				(sess.leaseID == "" || sess.leaseID == leaseID)))
		m.mu.Unlock()
		if idempotent {
			return nil
		}
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseRequired, "This control lease is not active.")
	}
	if subj.kind != remoteHostSubjectLocalUI && lease.subject.key != subj.key {
		m.mu.Unlock()
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseRequired, "This control lease belongs to another device.")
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

func sameRemoteSubject(a, b remoteHostSubject) bool {
	return a.key != "" && a.key == b.key
}

func (m *RemoteHostManager) supersedeSameSubjectLeasesLocked(subj remoteHostSubject, keepSessionID string) {
	var stale []*remoteHostLease
	for _, other := range m.leases {
		if other.sessionID != keepSessionID && sameRemoteSubject(other.subject, subj) {
			stale = append(stale, other)
		}
	}
	for _, other := range stale {
		m.releaseLeaseLocked(other, "superseded")
	}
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
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "control.release", PrincipalKind: lease.subject.kind, DeviceKey: lease.subject.deviceKey,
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
	var events []kongproto.RemoteHostInputEvent
	for _, item := range pending {
		for _, key := range item.keys {
			if strings.HasPrefix(key, "kc:") {
				if code, err := strconv.Atoi(strings.TrimPrefix(key, "kc:")); err == nil {
					events = append(events, kongproto.RemoteHostInputEvent{Kind: "key_up", DisplayID: item.displayID, HasKeyCode: true, KeyCode: code})
					continue
				}
			}
			events = append(events, kongproto.RemoteHostInputEvent{Kind: "key_up", DisplayID: item.displayID, Key: key})
		}
		for _, button := range item.buttons {
			events = append(events, kongproto.RemoteHostInputEvent{Kind: "mouse_up", DisplayID: item.displayID, Button: button})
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
	m.dropOrphanVirtualDisplay()
	m.updateIndicator()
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

// updateIndicator brings the menu bar item in line with who looks at this
// computer and who controls it. Drawing it may take a while, or fail, so it
// happens on its own: no picture, click or key waits for it.
func (m *RemoteHostManager) updateIndicator() {
	if m.indState.indicatorDue.Swap(true) {
		return
	}
	go func() {
		m.indState.indicatorMu.Lock()
		defer m.indState.indicatorMu.Unlock()
		m.indState.indicatorDue.Store(false)
		m.drawIndicator()
	}()
}

// drawIndicator runs with indicatorMu held.
func (m *RemoteHostManager) drawIndicator() {
	m.mu.Lock()
	ind := m.env.Indicator
	shown := m.indState.indicatorShown
	summary, needed := m.indicatorSummaryLocked()
	key := remoteHostIndicatorKey(summary)
	idle := len(summary.Viewers) == 0 && len(summary.Controllers) == 0
	current := key == m.indState.indicatorKey
	if idle {
		// Hiding the menu-bar item when nothing is shared says nothing about
		// whether the local stop entry can be created. indicatorReady is owned
		// by the UI layer through SetIndicatorReady/InvalidateIndicator.
		m.indState.indicatorShown = false
		m.indState.indicatorKey = ""
	}
	m.mu.Unlock()
	switch {
	case ind == nil:
	case idle:
		if shown {
			ind.Hide()
		}
	case !shown:
		if !needed {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := ind.Show(ctx, summary)
		cancel()
		m.mu.Lock()
		m.indState.indicatorReady = err == nil
		m.indState.indicatorShown = err == nil
		m.indState.indicatorKey = key
		m.mu.Unlock()
	case !current:
		m.mu.Lock()
		m.indState.indicatorReady = true
		m.indState.indicatorKey = key
		m.mu.Unlock()
		ind.Update(summary)
	}
}

// remoteHostIndicatorKey builds a stable key for one indicator summary so equal
// state never redraws the menu bar.
func remoteHostIndicatorKey(summary kongproto.RemoteHostIndicatorSummary) string {
	viewers := append([]string(nil), summary.Viewers...)
	controllers := append([]string(nil), summary.Controllers...)
	sort.Strings(viewers)
	sort.Strings(controllers)
	return fmt.Sprintf("%q %q", viewers, controllers)
}

// indicatorSummaryLocked names who looks at this computer and who controls it.
// This computer's own app, which may look at it too, needs no menu bar item.
func (m *RemoteHostManager) indicatorSummaryLocked() (summary kongproto.RemoteHostIndicatorSummary, needed bool) {
	for _, s := range m.sessions {
		if s.viewer == nil {
			continue
		}
		summary.Viewers = append(summary.Viewers, s.owner.label)
		needed = needed || s.owner.isDevice()
	}
	for _, l := range m.leases {
		summary.Controllers = append(summary.Controllers, l.subject.label)
		needed = true
	}
	if m.agent.works(m.now()) {
		summary.Controllers = append(summary.Controllers, cmp.Or(m.agent.title, "Kong"))
		needed = true
	}
	return summary, needed
}

// InvalidateIndicator records that the local menu-bar indicator became
// unavailable without interrupting active remote desktop sessions.
func (m *RemoteHostManager) InvalidateIndicator() {
	m.mu.Lock()
	m.indState.indicatorReady = false
	m.indState.indicatorShown = false
	m.indState.indicatorKey = ""
	m.mu.Unlock()
}

// SetIndicatorReady installs the result reported by the UI layer.
func (m *RemoteHostManager) SetIndicatorReady(ready bool, indicator kongproto.RemoteHostIndicator) {
	m.mu.Lock()
	if indicator != nil {
		m.env.Indicator = indicator
	}
	m.indState.indicatorReady = ready
	if !ready {
		m.indState.indicatorShown = false
		m.indState.indicatorKey = ""
	}
	m.mu.Unlock()
}

// Busy reports active screen subscriptions and control leases. Server stop,
// restart and updates refuse to interrupt them without an explicit force. A
// screen that stays covered after its viewers left counts as one: stopping the
// server would lock a computer that nobody can unlock from afar.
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
	if m.agent.works(m.now()) {
		leases++
	}
	m.mu.Unlock()
	if streams == 0 && privacyStateFor(m).covered.Load() {
		streams = 1
	}
	m.postStateChange()
	return streams, leases
}

// StopAll stops everything for the local UI, or only the caller's sessions for
// any other subject.
func (m *RemoteHostManager) StopAll(subj remoteHostSubject) error {
	if subj.kind == remoteHostSubjectUnverified {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeNotInDevices, "Only your devices can use this screen.")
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
		if m.agent.works(m.now()) {
			m.agent.until, m.agent.stopped = time.Time{}, m.now()
		}
	}
	m.mu.Unlock()
	if isGlobal {
		ctx, cancel := context.WithTimeout(context.Background(), virtualDisplayRemovalLimit)
		defer cancel()
		_ = m.removeVirtualDisplay(ctx)
	}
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
	m.reconcilePrivacyOnSessionChange()
	m.syncKeepAwake()
	ctx, cancel := context.WithTimeout(context.Background(), virtualDisplayRemovalLimit)
	defer cancel()
	_ = m.removeVirtualDisplay(ctx)
	m.postStateChange()
	m.audit.writeOut()
	if m.env.Backend != nil {
		_ = m.env.Backend.Close()
	}
}

// --- settings & audit ---

func (m *RemoteHostManager) Settings() kongproto.RemoteHostSettings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings
}

// SetSettings applies local policy. Only a local UI subject may call it.
func (m *RemoteHostManager) SetSettings(subj remoteHostSubject, in kongproto.RemoteHostSettings) error {
	if err := m.authz.Authorize(subj, remoteHostActionAdmin); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if in.MaxSessionMinutes < 0 || in.MaxSessionMinutes > 24*60 {
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "max_session_minutes is out of range")
	}
	if in.AuditRetentionDays < 0 || in.AuditRetentionDays > 365 {
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "audit_retention_days is out of range")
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
		return kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
	m.audit.setRetentionDays(in.AuditRetentionDays)
	return nil
}

// RecordPrompt remembers that this signed identity was asked for a permission.
func (m *RemoteHostManager) RecordPrompt(identity string, p kongproto.RemoteHostPermission) {
	identity = strings.TrimSpace(identity)
	if identity == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.settings.PromptedIdentities == nil {
		m.settings.PromptedIdentities = make(map[string]kongproto.RemoteHostPromptInfo)
	}
	info := m.settings.PromptedIdentities[identity]
	if p == kongproto.RemoteHostPermissionScreenRecording {
		info.ScreenRecording = true
	} else {
		info.Accessibility = true
	}
	info.UpdatedAt = m.now()
	m.settings.PromptedIdentities[identity] = info
	_ = m.saveSettingsLocked()
}

// AuditRecords returns recent audit lines, newest first.
func (m *RemoteHostManager) AuditRecords(subj remoteHostSubject, limit int) ([]kongproto.RemoteHostAuditRecord, error) {
	if err := m.authz.Authorize(subj, remoteHostActionAdmin); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	return m.audit.Read(limit)
}

// Audit writes one record on behalf of the manager.
func (m *RemoteHostManager) Audit(rec kongproto.RemoteHostAuditRecord) {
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
	return kongproto.ServerBundleID
}

var _ = fmt.Sprintf

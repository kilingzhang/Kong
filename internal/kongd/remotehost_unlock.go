//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"os/user"
	"strings"
	"time"
)

const (
	remoteHostUnlockFailCooldown = 5 * time.Second
	// remoteHostUnlockSettle is how long a slow Mac may take to open once the
	// password was typed.
	remoteHostUnlockSettle = 7 * time.Second
	// remoteHostScreenWakes is how long a sleeping screen may take to light up.
	remoteHostScreenWakes = 6 * time.Second
)

type remoteHostKeepAwakeBackend interface {
	SetKeepAwake(ctx context.Context, enabled bool) error
}

type remoteHostUnlockKeychainBackend interface {
	SaveUnlockPassword(ctx context.Context, account, password string) error
	LoadUnlockPassword(ctx context.Context, account string) (string, error)
	DeleteUnlockPassword(ctx context.Context, account string) error
}

type remoteHostNativeUnlockBackend interface {
	UnlockWithPassword(ctx context.Context, password string) error
}

type remoteHostLockScreenBackend interface {
	LockScreen(ctx context.Context) error
}

func currentHostUsername() string {
	if u, err := user.Current(); err == nil && strings.TrimSpace(u.Username) != "" {
		return strings.TrimSpace(u.Username)
	}
	return "user"
}

func (m *RemoteHostManager) syncKeepAwake() {
	m.mu.Lock()
	enabled := m.settings.KeepAwake && !m.closed
	backend := m.env.Backend
	m.mu.Unlock()
	ka, ok := backend.(remoteHostKeepAwakeBackend)
	if !ok || ka == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = ka.SetKeepAwake(ctx, enabled)
}

func (m *RemoteHostManager) loadUnlockPasswordCached(ctx context.Context) string {
	m.mu.Lock()
	if m.unlockState.unlockPasswordCached {
		pw := m.unlockState.unlockPassword
		m.mu.Unlock()
		return pw
	}
	backend := m.env.Backend
	m.mu.Unlock()

	kc, ok := backend.(remoteHostUnlockKeychainBackend)
	if !ok || kc == nil {
		return ""
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
	}
	pw, err := kc.LoadUnlockPassword(ctx, currentHostUsername())
	if err != nil {
		return ""
	}
	m.mu.Lock()
	m.unlockState.unlockPassword = pw
	m.unlockState.unlockPasswordCached = true
	m.mu.Unlock()
	return pw
}

func (m *RemoteHostManager) hasUnlockPassword() bool {
	return m.loadUnlockPasswordCached(nil) != ""
}

// ConfigureUnlock updates auto-unlock, auto-lock-on-disconnect, and keep-awake
// settings, and optionally stores or clears the Mac login password in Keychain.
// The local Kong.app UI and every one of the user's devices may configure it
// (aligned with UU Remote's Security menu); other callers are rejected. Passwords stay strictly inside
// this Mac's Keychain and are never written to remotehost.json or audit logs.
func (m *RemoteHostManager) ConfigureUnlock(ctx context.Context, subj remoteHostSubject, cfg kongproto.RemoteHostUnlockConfig) (kongproto.RemoteHostStatus, error) {
	if subj.isDevice() {
		if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
			return kongproto.RemoteHostStatus{}, err
		}
	} else {
		if err := m.authz.Authorize(subj, remoteHostActionAdmin); err != nil {
			return kongproto.RemoteHostStatus{}, err
		}
	}
	account := currentHostUsername()
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()

	kc, hasKC := backend.(remoteHostUnlockKeychainBackend)
	if cfg.ClearPassword {
		if hasKC {
			if err := kc.DeleteUnlockPassword(ctx, account); err != nil {
				return kongproto.RemoteHostStatus{}, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
			}
		}
		m.mu.Lock()
		m.unlockState.unlockPassword = ""
		m.unlockState.unlockPasswordCached = true
		m.mu.Unlock()
	} else if cfg.Password != nil {
		pw := *cfg.Password
		if pw == "" {
			if hasKC {
				_ = kc.DeleteUnlockPassword(ctx, account)
			}
			m.mu.Lock()
			m.unlockState.unlockPassword = ""
			m.unlockState.unlockPasswordCached = true
			m.mu.Unlock()
		} else {
			if hasKC {
				if err := kc.SaveUnlockPassword(ctx, account, pw); err != nil {
					return kongproto.RemoteHostStatus{}, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
				}
			}
			m.mu.Lock()
			m.unlockState.unlockPassword = pw
			m.unlockState.unlockPasswordCached = true
			m.unlockState.unlockLastFailAt = time.Time{}
			m.mu.Unlock()
		}
	}

	m.mu.Lock()
	if cfg.ClearPassword && cfg.AutoUnlockEnabled == nil {
		m.settings.AutoUnlockEnabled = false
	}
	if cfg.AutoUnlockEnabled != nil {
		m.settings.AutoUnlockEnabled = *cfg.AutoUnlockEnabled
	}
	if cfg.AutoLockOnDisconnect != nil {
		m.settings.AutoLockOnDisconnect = *cfg.AutoLockOnDisconnect
	}
	if cfg.KeepAwake != nil {
		m.settings.KeepAwake = *cfg.KeepAwake
	}
	enableSystemUnlock := subj.isLocal() && m.settings.AutoUnlockEnabled && cfg.Password != nil && *cfg.Password != "" && !daemonctl.IsTestProcess()
	err := m.saveSettingsLocked()
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "unlock.configure", PrincipalKind: subj.kind, DeviceKey: subj.deviceKey, Result: "ok",
	})
	m.mu.Unlock()
	if err != nil {
		return kongproto.RemoteHostStatus{}, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
	m.syncKeepAwake()
	if enableSystemUnlock {
		bundlePath := ""
		if backend != nil {
			if info, iErr := backend.Info(ctx); iErr == nil {
				bundlePath = info.BundlePath
			}
		}
		// Best effort: without it Kong is not there before somebody signs in.
		if !isPreLoginAgentInstalled() {
			_ = installPreLoginLaunchAgent(ctx, m.serverDir, bundlePath, m.stateDir)
		}
	}
	return m.Status(subj), nil
}

// TryAutoUnlockWithRequest unlocks a locked Mac either via a one-time password
// submitted by a controlling user (optionally saving it to Keychain on success)
// or via the previously saved Keychain password. Never logs credentials.
func (m *RemoteHostManager) TryAutoUnlockWithRequest(ctx context.Context, subj remoteHostSubject, req kongproto.RemoteHostUnlockRequest) (kongproto.RemoteHostUnlockResult, error) {
	explicitPassword := req.Password != ""
	if explicitPassword {
		if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
			return kongproto.RemoteHostUnlockResult{}, err
		}
	} else {
		if err := m.authz.Authorize(subj, remoteHostActionCapture); err != nil {
			return kongproto.RemoteHostUnlockResult{}, err
		}
	}
	if req.Cover {
		m.coverBeforeUnlock(ctx, subj)
	}
	if !m.env.IsScreenLocked() {
		if explicitPassword && req.Save {
			on := true
			pw := req.Password
			_, _ = m.ConfigureUnlock(ctx, subj, kongproto.RemoteHostUnlockConfig{
				AutoUnlockEnabled: &on,
				Password:          &pw,
			})
		}
		return kongproto.RemoteHostUnlockResult{Unlocked: true, Method: "already_unlocked"}, nil
	}
	m.mu.Lock()
	enabled := m.settings.AutoUnlockEnabled
	backend := m.env.Backend
	m.mu.Unlock()
	if !explicitPassword && !enabled {
		return kongproto.RemoteHostUnlockResult{Unlocked: false, Detail: "auto_unlock_disabled"}, nil
	}

	m.unlockState.unlockMu.Lock()
	defer m.unlockState.unlockMu.Unlock()

	if !m.env.IsScreenLocked() {
		return kongproto.RemoteHostUnlockResult{Unlocked: true, Method: "already_unlocked"}, nil
	}
	now := m.now()
	if !explicitPassword && !m.unlockState.unlockLastFailAt.IsZero() && now.Sub(m.unlockState.unlockLastFailAt) < remoteHostUnlockFailCooldown {
		return kongproto.RemoteHostUnlockResult{Unlocked: false, Detail: m.unlockState.unlockLastFail}, nil
	}

	password := req.Password
	if !explicitPassword {
		password = m.loadUnlockPasswordCached(ctx)
	}
	if password == "" {
		return kongproto.RemoteHostUnlockResult{Unlocked: false, Detail: kongproto.RemoteHostUnlockNoPassword}, nil
	}

	saveOnSuccess := func() {
		if !explicitPassword || !req.Save {
			return
		}
		account := currentHostUsername()
		if kc, ok := backend.(remoteHostUnlockKeychainBackend); ok && kc != nil {
			_ = kc.SaveUnlockPassword(ctx, account, password)
		}
		m.mu.Lock()
		m.unlockState.unlockPassword = password
		m.unlockState.unlockPasswordCached = true
		m.settings.AutoUnlockEnabled = true
		_ = m.saveSettingsLocked()
		m.mu.Unlock()
	}

	keys, ok := backend.(remoteHostNativeUnlockBackend)
	if !ok || keys == nil {
		return kongproto.RemoteHostUnlockResult{Unlocked: false}, nil
	}
	err := m.openLockScreen(ctx, keys, password)
	if err == nil {
		m.leaveLocked()
		m.unlockState.unlockLastFailAt = time.Time{}
		saveOnSuccess()
		m.audit.Write(kongproto.RemoteHostAuditRecord{
			Event: "remotehost.auto_unlock", PrincipalKind: subj.kind, DeviceKey: subj.deviceKey, Result: "ok",
		})
		return kongproto.RemoteHostUnlockResult{Unlocked: true, Method: "native_hid"}, nil
	}
	detail := unlockFailureDetail(err)
	m.unlockState.unlockLastFailAt = m.now()
	m.unlockState.unlockLastFail = detail
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "remotehost.auto_unlock", PrincipalKind: subj.kind, DeviceKey: subj.deviceKey,
		Result: "failed", Detail: err.Error(),
	})
	return kongproto.RemoteHostUnlockResult{Unlocked: false, Detail: detail}, nil
}

// unlockFailureDetail names why the host stayed locked, for the viewer to say.
func unlockFailureDetail(err error) string {
	switch {
	case errors.Is(err, errUnlockRejected):
		return kongproto.RemoteHostUnlockRejected
	case errors.Is(err, errUnlockStillLocked):
		return kongproto.RemoteHostUnlockStillLocked
	}
	return err.Error()
}

// LockScreen immediately locks this Mac's screen (local UI or paired controller).
func (m *RemoteHostManager) LockScreen(ctx context.Context, subj remoteHostSubject) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	lb, ok := backend.(remoteHostLockScreenBackend)
	if !ok || lb == nil {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Lock screen is unavailable on this host.")
	}
	if err := lb.LockScreen(ctx); err != nil {
		return asAPIError(err)
	}
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "remotehost.lock", PrincipalKind: subj.kind, DeviceKey: subj.deviceKey, Result: "ok",
	})
	m.uncoverLockedScreen(ctx)
	return nil
}

// maybeAutoLockOnDisconnect locks the Mac when the last remote paired-device
// session ends and AutoLockOnDisconnect is enabled (UU Remote "远程结束后自动锁屏").
func (m *RemoteHostManager) maybeAutoLockOnDisconnect(wasRemote bool) {
	m.reconcilePrivacyOnSessionChange()
	if !wasRemote {
		return
	}
	m.mu.Lock()
	if m.closed || !m.settings.AutoLockOnDisconnect {
		m.mu.Unlock()
		return
	}
	for _, s := range m.sessions {
		if s.state == remoteHostStateConnected && s.viewer != nil && s.owner.isDevice() {
			m.mu.Unlock()
			return
		}
	}
	backend := m.env.Backend
	m.mu.Unlock()
	if lb, ok := backend.(remoteHostLockScreenBackend); ok && lb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = lb.LockScreen(ctx)
		cancel()
	}
}

// InstallPreLoginAgent installs /Library/LaunchAgents/app.kong.server.prelogin.plist
// scoped to the LoginWindow session (local UI only).
func (m *RemoteHostManager) InstallPreLoginAgent(ctx context.Context, subj remoteHostSubject) (kongproto.RemoteHostStatus, error) {
	if err := m.authz.Authorize(subj, remoteHostActionAdmin); err != nil {
		return kongproto.RemoteHostStatus{}, err
	}
	bundlePath := ""
	if m.env.Backend != nil {
		if info, err := m.env.Backend.Info(ctx); err == nil {
			bundlePath = info.BundlePath
		}
	}
	if err := installPreLoginLaunchAgent(ctx, m.serverDir, bundlePath, m.stateDir); err != nil {
		return kongproto.RemoteHostStatus{}, asAPIError(err)
	}
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "prelogin.install", PrincipalKind: subj.kind, Result: "ok",
	})
	return m.Status(subj), nil
}

// UninstallPreLoginAgent removes /Library/LaunchAgents/app.kong.server.prelogin.plist (local UI only).
func (m *RemoteHostManager) UninstallPreLoginAgent(ctx context.Context, subj remoteHostSubject) (kongproto.RemoteHostStatus, error) {
	if err := m.authz.Authorize(subj, remoteHostActionAdmin); err != nil {
		return kongproto.RemoteHostStatus{}, err
	}
	if err := uninstallPreLoginLaunchAgent(ctx); err != nil {
		return kongproto.RemoteHostStatus{}, asAPIError(err)
	}
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "prelogin.uninstall", PrincipalKind: subj.kind, Result: "ok",
	})
	return m.Status(subj), nil
}

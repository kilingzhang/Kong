package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/kongd"
)

func normalizeAllPreferences(p *Preferences) {
	if p == nil {
		return
	}
	if p.Version == 0 {
		p.Version = 1
	}
	p.Interface.normalize()
	p.Network.normalize()
	p.Integrations.normalize()
	p.Updates.normalize()
	p.Terminal.normalize()
	p.Composer.normalize()
	p.Usage.normalize()
	p.Developer.normalize()
	p.RemoteDesktop.normalize()
	p.Archive.normalize()
	p.Translation.normalize()
}

// mergeSharedPreferences overlays cross-device syncable preference fields from
// src onto dst while preserving machine-local transient state (onboarding,
// skipped update version, per-project composer selections, client label,
// local relay overrides, crash key).
func mergeSharedPreferences(dst, src Preferences, mergeShared bool) Preferences {
	out := src
	normalizeAllPreferences(&out)

	// Always preserve machine-local transient/identity metadata.
	out.Server = dst.Server
	out.Composer = dst.Composer
	out.Interface.OnboardingCompleted = dst.Interface.OnboardingCompleted
	out.Updates.SkippedVersion = dst.Updates.SkippedVersion
	out.Updates.LastCheckedAt = dst.Updates.LastCheckedAt
	out.Developer.LastReportedCrashKey = dst.Developer.LastReportedCrashKey

	if mergeShared {
		// In Global Sync mode, preserve per-device network relay overrides,
		// mobile background keep-alive, and per-machine custom binary paths.
		out.Network = dst.Network
		out.Integrations.CodexBinaryPath = dst.Integrations.CodexBinaryPath
		out.Integrations.AntigravityBinaryPath = dst.Integrations.AntigravityBinaryPath
		out.Integrations.ClaudeBinaryPath = dst.Integrations.ClaudeBinaryPath
		out.Integrations.CursorBinaryPath = dst.Integrations.CursorBinaryPath
		out.Integrations.OpenCodeBinaryPath = dst.Integrations.OpenCodeBinaryPath
		out.Integrations.GrokBinaryPath = dst.Integrations.GrokBinaryPath
		out.Integrations.PiBinaryPath = dst.Integrations.PiBinaryPath
		out.Integrations.KimiBinaryPath = dst.Integrations.KimiBinaryPath
		// Keep custom themes merged (union by ID so neither machine loses custom themes).
		if len(dst.Themes.Custom) > 0 {
			seen := make(map[string]bool, len(out.Themes.Custom))
			for _, th := range out.Themes.Custom {
				seen[th.ID] = true
			}
			for _, th := range dst.Themes.Custom {
				if !seen[th.ID] {
					out.Themes.Custom = append(out.Themes.Custom, th)
				}
			}
		}
	}
	normalizeAllPreferences(&out)
	return out
}

func marshalPreferencesJSON(p Preferences) (json.RawMessage, error) {
	normalizeAllPreferences(&p)
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

type settingsUIMirrors struct {
	material       int
	density        int
	paneStyle      int
	motion         int
	motionSeg      int
	sidebarWidth   float32
	termCursor     int
	metalHUDLayout int
}

func syncSettingsMirrorsFromPrefs(m *settingsUIMirrors, p *Preferences) {
	if m == nil || p == nil {
		return
	}
	m.material = p.Interface.Material
	m.density = p.Interface.Density
	m.paneStyle = 1 - p.Interface.Density
	m.motion = p.Interface.Motion
	m.motionSeg = motionToSegmentIndex(motionMode(p.Interface.Motion))
	m.sidebarWidth = p.Interface.SidebarWidth
	m.metalHUDLayout = metalHUDLayoutSegment(p.Developer.MetalHUDLayout)
	switch p.Terminal.CursorStyle {
	case "bar":
		m.termCursor = 1
	case "underline":
		m.termCursor = 2
	default:
		m.termCursor = 0
	}
}

func applySettingsMirrorsToPrefs(p *Preferences, m *settingsUIMirrors) {
	if p == nil || m == nil {
		return
	}
	p.Interface.Material = m.material
	p.Interface.Density = m.density
	m.paneStyle = 1 - m.density
	p.Interface.Motion = m.motion
	m.motionSeg = motionToSegmentIndex(motionMode(m.motion))
	p.Interface.SidebarWidth = m.sidebarWidth
}

func (a *app) ensureRemoteSettingsPrefsInitialized(r *remoteDeviceSettingsState) {
	if r == nil {
		return
	}
	if r.prefs.Version == 0 {
		r.prefs = defaultPreferences()
		syncSettingsMirrorsFromPrefs(&r.mirrors, &r.prefs)
	}
}

// targetSettingsPrefs returns the target device ID and pointer to the
// Preferences struct currently being edited in the Settings window.
// Widgets that bind directly to Preferences fields (&prefs.X) should use this
// pointer so deferred OnChange/OnClick callbacks mutate the exact target device
// without ever mutating local app state when targeting a remote device.
func (a *app) targetSettingsPrefs() (targetID string, prefs *Preferences) {
	target := a.effectiveSettingsTarget()
	if target == localServerID {
		return target, &a.prefs
	}
	r := a.remoteDeviceSettings(target)
	if r == nil {
		return localServerID, &a.prefs
	}
	if !r.prefsLoaded && !r.prefsLoading {
		a.refreshRemoteDevicePrefsAsync(target, false)
	}
	a.ensureRemoteSettingsPrefsInitialized(r)
	return target, &r.prefs
}

func (a *app) targetSettingsMirrors(target string) (material, density, paneStyle, motion, motionSeg *int) {
	if target != "" && target != localServerID {
		if r := a.remoteDeviceSettings(target); r != nil {
			a.ensureRemoteSettingsPrefsInitialized(r)
			return &r.mirrors.material, &r.mirrors.density, &r.mirrors.paneStyle, &r.mirrors.motion, &r.mirrors.motionSeg
		}
	}
	return &a.material, &a.density, &a.paneStyle, &a.motion, &a.motionSeg
}

func (a *app) targetSettingsTermCursor(target string) *int {
	if target != "" && target != localServerID {
		if r := a.remoteDeviceSettings(target); r != nil {
			a.ensureRemoteSettingsPrefsInitialized(r)
			return &r.mirrors.termCursor
		}
	}
	return &a.term.settingsCursor
}

func (a *app) targetSettingsMetalHUDLayoutSeg(target string) *int {
	if target != "" && target != localServerID {
		if r := a.remoteDeviceSettings(target); r != nil {
			a.ensureRemoteSettingsPrefsInitialized(r)
			return &r.mirrors.metalHUDLayout
		}
	}
	return &a.metalHUDLayoutSeg
}

func (a *app) invalidateSettingsViews() {
	if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
		a.settingsWin.Invalidate()
	}
	if a.settings.inWindowOpen && a.win != nil && !a.win.IsDestroyed() {
		a.win.Invalidate()
	}
}

// withLocalSettingsPrefs temporarily restores local a.prefs while inside a
// withTargetSettingsPrefs render block (for mobile-local sections displayed
// alongside remote device controls).
func (a *app) withLocalSettingsPrefs(fn func()) {
	if a.settings.editingRemotePrefsID == "" || a.settings.savedLocalPrefs == nil {
		fn()
		return
	}
	savedRemote := a.prefs
	savedEditID := a.settings.editingRemotePrefsID
	a.prefs = *a.settings.savedLocalPrefs
	a.settings.editingRemotePrefsID = ""
	defer func() {
		a.prefs = savedRemote
		a.settings.editingRemotePrefsID = savedEditID
	}()
	fn()
}

// commitSettingsPrefsForTarget persists and broadcasts a Settings edit for the
// target device captured when the control was rendered.
func (a *app) commitSettingsPrefsForTarget(target string) {
	if target == "" || target == localServerID {
		a.preferencesChanged()
		return
	}
	r := a.remoteDeviceSettings(target)
	if r == nil {
		return
	}
	applySettingsMirrorsToPrefs(&r.prefs, &r.mirrors)
	normalizeAllPreferences(&r.prefs)
	a.invalidateThemeCache()
	a.pushRemoteDevicePrefsAsync(target, r.prefs, false)
	a.invalidateSettingsViews()
}

// settingsPrefsOnChange captures the active Settings target at render time and
// returns an OnChange callback safe for deferred UI event dispatch.
func (a *app) settingsPrefsOnChange() func() {
	target := a.effectiveSettingsTarget()
	return func() {
		a.commitSettingsPrefsForTarget(target)
	}
}

// withTargetSettingsAction runs a Settings mutation helper (such as
// selectTheme, resetTypography, setLanguage, notificationPreferencesChanged,
// or resetAllSettings) scoped to the target device captured at render time.
func (a *app) withTargetSettingsAction(target string, fn func()) {
	if target == "" || target == localServerID {
		fn()
		return
	}
	r := a.remoteDeviceSettings(target)
	if r == nil {
		fn()
		return
	}
	a.ensureRemoteSettingsPrefsInitialized(r)
	syncSettingsMirrorsFromPrefs(&r.mirrors, &r.prefs)

	savedPrefs := a.prefs
	savedMaterial := a.material
	savedDensity := a.density
	savedPaneStyle := a.paneStyle
	savedMotion := a.motion
	savedSidebarW := a.sidebarWidth
	savedEditID := a.settings.editingRemotePrefsID
	savedLocale := a.settings.localLocaleOverride
	savedLocalPtr := a.settings.savedLocalPrefs

	a.settings.localLocaleOverride = a.currentLocale()
	a.settings.editingRemotePrefsID = target
	a.settings.savedLocalPrefs = &savedPrefs
	a.prefs = r.prefs
	a.material = r.mirrors.material
	a.density = r.mirrors.density
	a.paneStyle = r.mirrors.paneStyle
	a.motion = r.mirrors.motion
	a.sidebarWidth = r.mirrors.sidebarWidth

	defer func() {
		a.prefs.Interface.Material = a.material
		a.prefs.Interface.Density = a.density
		a.prefs.Interface.Motion = a.motion
		a.prefs.Interface.SidebarWidth = a.sidebarWidth
		normalizeAllPreferences(&a.prefs)
		r.prefs = a.prefs
		syncSettingsMirrorsFromPrefs(&r.mirrors, &r.prefs)
		a.invalidateThemeCache()

		a.prefs = savedPrefs
		a.material = savedMaterial
		a.density = savedDensity
		a.paneStyle = savedPaneStyle
		a.motion = savedMotion
		a.sidebarWidth = savedSidebarW
		a.settings.editingRemotePrefsID = savedEditID
		a.settings.localLocaleOverride = savedLocale
		a.settings.savedLocalPrefs = savedLocalPtr
	}()

	fn()
}

// withTargetSettingsPrefs runs fn with a.prefs (and its runtime appearance
// mirrors) temporarily bound to the selected remote device's preferences during
// synchronous rendering so read-only helper methods see the remote device's
// values while keeping the controlling app's own chrome intact.
func (a *app) withTargetSettingsPrefs(fn func()) {
	a.withTargetSettingsPrefsFor(a.effectiveSettingsTarget(), fn)
}

func (a *app) withTargetSettingsPrefsFor(target string, fn func()) {
	target = normalizeServerID(target)
	if target == localServerID {
		fn()
		return
	}

	r := a.remoteDeviceSettings(target)
	if r == nil {
		fn()
		return
	}
	if !r.prefsLoaded && !r.prefsLoading {
		a.refreshRemoteDevicePrefsAsync(target, false)
	}
	a.ensureRemoteSettingsPrefsInitialized(r)
	syncSettingsMirrorsFromPrefs(&r.mirrors, &r.prefs)

	savedPrefs := a.prefs
	savedMaterial := a.material
	savedDensity := a.density
	savedPaneStyle := a.paneStyle
	savedSidebarW := a.sidebarWidth
	savedEditID := a.settings.editingRemotePrefsID
	savedLocale := a.settings.localLocaleOverride
	savedLocalPtr := a.settings.savedLocalPrefs

	a.settings.localLocaleOverride = a.currentLocale()
	a.settings.editingRemotePrefsID = target
	a.settings.savedLocalPrefs = &savedPrefs
	a.prefs = r.prefs
	a.material = r.mirrors.material
	a.density = r.mirrors.density
	a.paneStyle = r.mirrors.paneStyle
	a.sidebarWidth = r.mirrors.sidebarWidth

	defer func() {
		a.prefs = savedPrefs
		a.material = savedMaterial
		a.density = savedDensity
		a.paneStyle = savedPaneStyle
		a.sidebarWidth = savedSidebarW
		a.settings.editingRemotePrefsID = savedEditID
		a.settings.localLocaleOverride = savedLocale
		a.settings.savedLocalPrefs = savedLocalPtr
	}()

	fn()
}

func (a *app) refreshRemoteDevicePrefsAsync(serverID string, force bool) {
	r := a.remoteDeviceSettings(serverID)
	if r == nil || r.prefsLoading || (r.prefsLoaded && !force) {
		return
	}
	client := a.serverClientFor(serverID)
	if client == nil {
		return
	}
	gen := a.serverGenFor(serverID)
	r.prefsLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var doc kongd.DevicePreferencesDocument
		_, err := client.Call(ctx, "device.preferences.get", nil, &doc)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				r.prefsLoading = false
				return
			}
			r.prefsLoading = false
			if err == nil {
				r.prefsLoaded = true
				r.prefsRevision = doc.Revision
				if len(doc.Preferences) > 0 {
					p := defaultPreferences()
					if json.Unmarshal(doc.Preferences, &p) == nil {
						normalizeAllPreferences(&p)
						r.prefs = p
					}
				} else if r.prefs.Version == 0 {
					r.prefs = defaultPreferences()
				}
				syncSettingsMirrorsFromPrefs(&r.mirrors, &r.prefs)
				a.invalidateThemeCache()
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) pushRemoteDevicePrefsAsync(serverID string, prefs Preferences, mergeShared bool) {
	raw, err := marshalPreferencesJSON(prefs)
	if err != nil {
		return
	}
	client := a.serverClientFor(serverID)
	if client == nil {
		return
	}
	sourceID := strings.TrimSpace(a.server.clientID)
	if sourceID == "" {
		if conn, ok := a.remoteConnSnapshot(serverID); ok && strings.TrimSpace(conn.clientID) != "" {
			sourceID = strings.TrimSpace(conn.clientID)
		}
	}
	gen := a.serverGenFor(serverID)
	var pushSeq uint64
	if r := a.remoteDeviceSettings(serverID); r != nil {
		r.prefsPushSeq++
		pushSeq = r.prefsPushSeq
		r.prefsPushInFlight++
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var doc kongd.DevicePreferencesDocument
		_, err := client.Call(ctx, "device.preferences.set", kongd.DevicePreferencesSetInput{
			Preferences:    raw,
			MergeShared:    mergeShared,
			SourceClientID: sourceID,
		}, &doc)
		a.runServerMain(func() {
			if r := a.remoteDeviceSettings(serverID); r != nil && r.prefsPushInFlight > 0 {
				r.prefsPushInFlight--
			}
			if a.serverGenFor(serverID) != gen {
				return
			}
			if err != nil {
				a.setSettingsErrorForServer(serverID, err.Error())
				a.invalidateSettingsViews()
				return
			}
			if r := a.remoteDeviceSettings(serverID); r != nil {
				if doc.Revision >= r.prefsRevision {
					r.prefsRevision = doc.Revision
				}
				if pushSeq == r.prefsPushSeq {
					r.prefsLoaded = true
				}
			}
		})
	}()
}

func (a *app) mirrorLocalPrefsToServerAsync() {
	if !a.isDesktopPlatform() || !a.server.connected || a.server.client == nil {
		return
	}
	raw, err := marshalPreferencesJSON(a.prefs)
	if err != nil {
		return
	}
	if bytes.Equal(a.settings.lastMirroredLocalPrefs, raw) {
		return
	}
	a.settings.lastMirroredLocalPrefs = append([]byte(nil), raw...)
	client := a.server.client
	clientID := a.server.clientID
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var doc kongd.DevicePreferencesDocument
		_, err := client.Call(ctx, "device.preferences.set", kongd.DevicePreferencesSetInput{
			Preferences:    raw,
			MergeShared:    false,
			SourceClientID: clientID,
		}, &doc)
		if err != nil {
			a.runServerMain(func() {
				if a.server.gen == gen {
					a.settings.lastMirroredLocalPrefs = nil
				}
			})
		}
	}()
}

// syncLocalDevicePrefsOnConnect reconciles local preferences.json with local
// kongd's mirrored document: if another interconnected device updated this
// Mac's preferences while Kong.app was closed, adopt it live; otherwise push
// this Mac's current preferences so remote devices can inspect them immediately.
func (a *app) syncLocalDevicePrefsOnConnect() {
	if !a.isDesktopPlatform() || !a.server.connected || a.server.client == nil {
		return
	}
	client := a.server.client
	gen := a.server.gen
	localPath := preferencesPath()
	var localMtimeMs int64
	if info, err := os.Stat(localPath); err == nil {
		localMtimeMs = info.ModTime().UnixMilli()
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var doc kongd.DevicePreferencesDocument
		_, err := client.Call(ctx, "device.preferences.get", nil, &doc)
		a.runServerMain(func() {
			if a.server.gen != gen || !a.server.connected {
				return
			}
			if err == nil && len(doc.Preferences) > 0 &&
				doc.UpdatedAtUnixMs > localMtimeMs &&
				strings.TrimSpace(doc.SourceClientID) != "" &&
				doc.SourceClientID != a.server.clientID {
				a.applyIncomingDevicePrefsDocument(doc)
				return
			}
			a.settings.lastMirroredLocalPrefs = nil
			a.mirrorLocalPrefsToServerAsync()
		})
	}()
}

func (a *app) applyIncomingDevicePrefsEvent(raw json.RawMessage) {
	var doc kongd.DevicePreferencesDocument
	if json.Unmarshal(raw, &doc) != nil || len(doc.Preferences) == 0 {
		return
	}
	if strings.TrimSpace(doc.SourceClientID) != "" && doc.SourceClientID == a.server.clientID {
		return
	}
	a.applyIncomingDevicePrefsDocument(doc)
}

func (a *app) applyIncomingDevicePrefsDocument(doc kongd.DevicePreferencesDocument) {
	if len(doc.Preferences) == 0 {
		return
	}
	incoming := defaultPreferences()
	if err := json.Unmarshal(doc.Preferences, &incoming); err != nil {
		return
	}
	merged := mergeSharedPreferences(a.prefs, incoming, doc.MergeShared)
	prevLang := a.prefs.Interface.Language

	a.settings.applyingRemotePrefsPush = true
	a.prefs = merged
	a.material = merged.Interface.Material
	a.density = merged.Interface.Density
	a.paneStyle = 1 - a.density
	a.motion = merged.Interface.Motion
	a.motionSeg = motionToSegmentIndex(motionMode(merged.Interface.Motion))
	a.sidebarWidth = merged.Interface.SidebarWidth
	a.metalHUDLayoutSeg = metalHUDLayoutSegment(merged.Developer.MetalHUDLayout)
	switch merged.Terminal.CursorStyle {
	case "bar":
		a.term.settingsCursor = 1
	case "underline":
		a.term.settingsCursor = 2
	default:
		a.term.settingsCursor = 0
	}
	if raw, err := marshalPreferencesJSON(a.prefs); err == nil {
		a.settings.lastMirroredLocalPrefs = raw
	}
	a.preferencesChanged()
	if merged.Interface.Language != prevLang && a.runtimeReady {
		// Apply live language switch on this device without re-broadcasting.
		mygo.App.SetLocale(merged.Interface.Language)
		a.refreshLocalizedChrome()
	}
	if a.runtimeReady {
		a.updateAppIcon()
	}
	a.syncShortcutMenu()
	a.settings.applyingRemotePrefsPush = false
	a.invalidateAllWindows()
}

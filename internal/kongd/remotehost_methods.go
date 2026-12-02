//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// registerRemoteHostMethods wires every spec §9 RPC onto the control plane.
func (s *Server) registerRemoteHostMethods() {
	register := func(name string, ordered bool, h MethodHandler) {
		if s.remoteHost == nil {
			return
		}
		s.RegisterMethod(name, "remotehost: "+name, ordered, h)
	}
	register("remotehost.status", false, s.remoteHostStatus)
	register("remotehost.request", true, s.remoteHostRequest)
	register("remotehost.guide", true, s.remoteHostGuide)
	register("remotehost.open_settings", true, s.remoteHostOpenSettings)
	register("remotehost.displays", false, s.remoteHostDisplays)
	register("remotehost.display.modes", false, s.remoteHostDisplayModes)
	register("remotehost.display.set_mode", true, s.remoteHostDisplaySetMode)
	register("remotehost.display.restore_modes", true, s.remoteHostDisplayRestoreModes)
	register("remotehost.display.virtual.ensure", true, s.remoteHostVirtualDisplayEnsure)
	register("remotehost.display.virtual.destroy", true, s.remoteHostVirtualDisplayDestroy)
	register("remotehost.apps", false, s.remoteHostApps)
	register("remotehost.app.open", true, s.remoteHostAppOpen)
	register("remotehost.window.focus", true, s.remoteHostWindowFocus)
	register("remotehost.window.action", true, s.remoteHostWindowAction)
	register("remotehost.window.snapshot", true, s.remoteHostWindowSnapshot)
	register("remotehost.window.restore", true, s.remoteHostWindowRestore)
	register("remotehost.windows", false, s.remoteHostWindows)
	register("remotehost.capture.start", true, s.remoteHostCaptureStart)
	register("remotehost.capture.stop", true, s.remoteHostCaptureStop)
	register("remotehost.capture.list", false, s.remoteHostCaptureList)
	register("remotehost.ticket", true, s.remoteHostTicket)
	register("remotehost.control.acquire", true, s.remoteHostControlAcquire)
	register("remotehost.control.release", false, s.remoteHostControlRelease)
	register("remotehost.input.send", true, s.remoteHostInputSend)
	register("remotehost.file.save_desktop", true, s.remoteHostFileSaveDesktop)
	register("remotehost.settings.get", false, s.remoteHostSettingsGet)
	register("remotehost.settings.set", true, s.remoteHostSettingsSet)
	register("remotehost.unlock.configure", true, s.remoteHostUnlockConfigure)
	register("remotehost.unlock", true, s.remoteHostUnlock)
	register("remotehost.lock", true, s.remoteHostLock)
	register("remotehost.prelogin.install", true, s.remoteHostPreLoginInstall)
	register("remotehost.prelogin.uninstall", true, s.remoteHostPreLoginUninstall)
	register("remotehost.screen_sharing.open", true, s.remoteHostScreenSharingOpen)
	register("remotehost.device.set_permissions", true, s.remoteHostDeviceSetPermissions)
	register("remotehost.stop_all", true, s.remoteHostStopAll)
	register("remotehost.audit.list", false, s.remoteHostAuditList)
	register("remotehost.privacy.status", false, s.remoteHostPrivacyStatus)
	register("remotehost.privacy.set", true, s.remoteHostPrivacySet)
	register("remotehost.audio.host_mute", true, s.remoteHostAudioHostMute)
	register("portfwd.ticket", true, s.portfwdTicket)
	register("portfwd.list", false, s.portfwdList)
	register("portfwd.open", true, s.portfwdOpen)
	register("portfwd.close", true, s.portfwdClose)
	register("remotehost.doctor", false, s.remoteHostDoctor)
	register("mesh.wol.wake", true, s.meshWOLWake)
}

func (s *Server) remoteHostSubjectOf(p kongproto.Principal) remoteHostSubject {
	if s.remoteHost == nil {
		return remoteHostSubject{kind: remoteHostSubjectUnverified, key: "unverified"}
	}
	return s.remoteHost.Subject(p)
}

func (s *Server) remoteHostStatus(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	subj := s.remoteHostSubjectOf(p)
	if err := s.remoteHost.authz.Authorize(subj, remoteHostActionStatus); err != nil {
		return nil, err
	}
	return s.remoteHost.Status(subj), nil
}

type remoteHostPermissionInput struct {
	Permission string `json:"permission"`
}

func (in remoteHostPermissionInput) parse() (kongproto.RemoteHostPermission, *kongproto.APIError) {
	switch strings.ToLower(strings.TrimSpace(in.Permission)) {
	case "screen_recording", "screen-recording", "screenrecording":
		return kongproto.RemoteHostPermissionScreenRecording, nil
	case "accessibility":
		return kongproto.RemoteHostPermissionAccessibility, nil
	default:
		return "", kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "permission must be screen_recording or accessibility")
	}
}

type remoteHostPermissionResult struct {
	Permission     kongproto.RemoteHostPermission      `json:"permission"`
	State          kongproto.RemoteHostPermissionState `json:"state"`
	GuideAvailable bool                                `json:"guide_available"`
}

func (s *Server) remoteHostRequest(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	return s.remoteHostPermissionAction(ctx, p, payload, "request")
}

func (s *Server) remoteHostGuide(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	return s.remoteHostPermissionAction(ctx, p, payload, "guide")
}

func (s *Server) remoteHostOpenSettings(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	return s.remoteHostPermissionAction(ctx, p, payload, "settings")
}

// remoteHostPermissionAction runs one local permission entry from the start. The
// permission's flow is reserved before the local confirmation, so two entries
// or a double click can only ask the user once and can only open one system
// prompt or one drag card.
func (s *Server) remoteHostPermissionAction(ctx context.Context, p kongproto.Principal, payload json.RawMessage, action string) (any, *kongproto.APIError) {
	var in remoteHostPermissionInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	perm, apiErr := in.parse()
	if apiErr != nil {
		return nil, apiErr
	}
	subj := s.remoteHostSubjectOf(p)
	if subj.kind != remoteHostSubjectLocalUI {
		return nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeLocalActionRequired, "Authorize this on the Mac running Kong Server.")
	}
	if !s.remoteHost.BeginPermissionFlow(perm) {
		// Another entry already owns this permission's prompt or card. Report
		// the passive state instead of asking again.
		return s.remoteHostPermissionResult(perm, s.remoteHost.PermissionState(perm), action == "settings"), nil
	}
	title, message := "Allow host access", "Kong Server will ask macOS for this permission. Only continue if you started this from the Mac."
	if action == "settings" {
		title, message = "Open System Settings", "Kong Server will open the macOS privacy settings for this permission."
	}
	if !s.remoteHost.confirmLocal(subj, title, message) {
		s.remoteHost.EndPermissionFlow(perm)
		return nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeLocalActionRequired, "The Mac user did not confirm this action.")
	}
	var (
		state kongproto.RemoteHostPermissionState
		err   error
	)
	switch action {
	case "guide":
		state, err = s.remoteHost.GuidePermissionConfirmed(ctx, subj, perm)
	case "settings":
		state, err = s.remoteHost.OpenSettingsOrGuideConfirmed(ctx, subj, perm)
	default:
		state, err = s.remoteHost.AuthorizePermissionConfirmed(ctx, subj, perm)
	}
	if err != nil {
		return nil, asAPIError(err)
	}
	return s.remoteHostPermissionResult(perm, state, action == "settings"), nil
}

func (s *Server) remoteHostPermissionResult(perm kongproto.RemoteHostPermission, state kongproto.RemoteHostPermissionState, ok bool) map[string]any {
	out := map[string]any{
		"permission":      perm,
		"state":           state,
		"guide_available": s.remoteHost.serverUI,
	}
	// remotehost.open_settings used to answer with a bare ok, so keep that field
	// for callers that only check success.
	if ok || state == kongproto.RemoteHostPermissionGranted {
		out["ok"] = true
	}
	return out
}

func (s *Server) remoteHostDisplays(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	displays, err := s.remoteHost.Displays(ctx, s.remoteHostSubjectOf(p))
	if err != nil {
		return nil, asAPIError(err)
	}
	if displays == nil {
		displays = []kongproto.RemoteHostDisplay{}
	}
	return map[string]any{"displays": displays}, nil
}

func (s *Server) remoteHostDisplayModes(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		DisplayID uint32 `json:"display_id"`
	}
	if len(payload) > 0 {
		_ = json.Unmarshal(payload, &in)
	}
	modes, err := s.remoteHost.DisplayModes(ctx, s.remoteHostSubjectOf(p), in.DisplayID)
	if err != nil {
		return nil, asAPIError(err)
	}
	if modes == nil {
		modes = []kongproto.RemoteHostDisplayMode{}
	}
	return map[string]any{"modes": modes}, nil
}

func (s *Server) remoteHostDisplaySetMode(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		DisplayID uint32 `json:"display_id"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		HiDPI     bool   `json:"hidpi"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if in.Width < 800 || in.Height < 600 {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "width and height must be at least 800x600")
	}
	if err := s.remoteHost.SetDisplayMode(ctx, s.remoteHostSubjectOf(p), in.DisplayID, in.Width, in.Height, in.HiDPI); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"ok": true}, nil
}

func (s *Server) remoteHostDisplayRestoreModes(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	if err := s.remoteHost.RestoreDisplayModes(ctx, s.remoteHostSubjectOf(p)); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"ok": true}, nil
}

func (s *Server) remoteHostVirtualDisplayEnsure(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		Width  int  `json:"width"`
		Height int  `json:"height"`
		HiDPI  bool `json:"hidpi"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if in.Width < 480 || in.Height < 480 || in.Width > 3840 || in.Height > 3840 {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "width and height must be between 480 and 3840")
	}
	disp, err := s.remoteHost.EnsureVirtualDisplay(ctx, s.remoteHostSubjectOf(p), in.Width, in.Height, in.HiDPI)
	if err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"display": disp}, nil
}

func (s *Server) remoteHostVirtualDisplayDestroy(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	if err := s.remoteHost.DestroyVirtualDisplay(ctx, s.remoteHostSubjectOf(p)); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"ok": true}, nil
}

func (s *Server) remoteHostApps(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		IncludeIcons *bool `json:"include_icons"`
	}
	if len(payload) > 0 {
		_ = json.Unmarshal(payload, &in)
	}
	apps, err := s.remoteHost.Apps(ctx, s.remoteHostSubjectOf(p))
	if err != nil {
		return nil, asAPIError(err)
	}
	if in.IncludeIcons != nil && !*in.IncludeIcons && len(apps) > 0 {
		stripped := make([]kongproto.RemoteHostApp, len(apps))
		copy(stripped, apps)
		for i := range stripped {
			stripped[i].IconPNG = nil
		}
		apps = stripped
	}
	return map[string]any{"apps": apps}, nil
}

func (s *Server) remoteHostAppOpen(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		BundleID string `json:"bundle_id"`
		Path     string `json:"path"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if strings.TrimSpace(in.BundleID) == "" && strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "bundle_id or path is required")
	}
	if err := s.remoteHost.OpenApp(ctx, s.remoteHostSubjectOf(p), strings.TrimSpace(in.BundleID), strings.TrimSpace(in.Path)); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"ok": true}, nil
}

func (s *Server) remoteHostWindowFocus(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		PID       int    `json:"pid"`
		WindowID  uint32 `json:"window_id"`
		DisplayID uint32 `json:"display_id"`
		Fit       bool   `json:"fit"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if in.PID <= 0 {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "pid is required")
	}
	placed, err := s.remoteHost.FocusWindow(ctx, s.remoteHostSubjectOf(p), in.PID, in.WindowID, in.DisplayID, in.Fit)
	if err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"placement": placed}, nil
}

func (s *Server) remoteHostWindowAction(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		PID      int    `json:"pid"`
		WindowID uint32 `json:"window_id"`
		Action   string `json:"action"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	action := strings.TrimSpace(in.Action)
	isGlobalAction := strings.HasPrefix(action, "set_default_zoom:")
	if (!isGlobalAction && in.PID <= 0) || action == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "pid and action are required")
	}
	if err := s.remoteHost.WindowAction(ctx, s.remoteHostSubjectOf(p), in.PID, in.WindowID, action); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"ok": true}, nil
}

func (s *Server) remoteHostWindowSnapshot(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		WindowID uint32 `json:"window_id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if in.WindowID == 0 {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "window_id is required")
	}
	png, err := s.remoteHost.WindowSnapshot(ctx, s.remoteHostSubjectOf(p), in.WindowID)
	if err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"png": png}, nil
}

func (s *Server) remoteHostWindowRestore(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	if err := s.remoteHost.RestoreWindows(ctx, s.remoteHostSubjectOf(p)); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"ok": true}, nil
}

// remoteHostFileSaveDesktop moves a previously uploaded attachment from
// <StateDir>/uploads/ into the host user's ~/Desktop/ folder under an active
// remote control lease.
func (s *Server) remoteHostFileSaveDesktop(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		SessionID  string `json:"session_id"`
		LeaseID    string `json:"lease_id"`
		UploadPath string `json:"upload_path"`
		Filename   string `json:"filename"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if err := s.remoteHost.ValidateControlLease(s.remoteHostSubjectOf(p), in.SessionID, in.LeaseID); err != nil {
		return nil, asAPIError(err)
	}
	uploadsDir := filepath.Clean(filepath.Join(s.cfg.StateDir, "uploads"))
	srcPath := filepath.Clean(strings.TrimSpace(in.UploadPath))
	rel, err := filepath.Rel(uploadsDir, srcPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "upload_path must reside inside uploads directory")
	}
	info, err := os.Lstat(srcPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "uploaded file not found")
	}
	name := filepath.Base(strings.TrimSpace(in.Filename))
	if name == "" || name == "." || name == ".." || name == string(os.PathSeparator) {
		name = filepath.Base(srcPath)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "home directory unavailable")
	}
	desktopDir := filepath.Join(home, "Desktop")
	if err := os.MkdirAll(desktopDir, 0o755); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	dstPath := filepath.Join(desktopDir, name)
	for i := 1; i < 1000; i++ {
		if _, statErr := os.Stat(dstPath); os.IsNotExist(statErr) {
			break
		}
		dstPath = filepath.Join(desktopDir, fmt.Sprintf("%s-%d%s", stem, i, ext))
	}
	if err := os.Rename(srcPath, dstPath); err != nil {
		// Cross-device fallback: stream copy then remove source.
		inF, openErr := os.Open(srcPath)
		if openErr != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, openErr.Error())
		}
		outF, createErr := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if createErr != nil {
			_ = inF.Close()
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, createErr.Error())
		}
		_, copyErr := io.Copy(outF, inF)
		_ = inF.Close()
		closeErr := outF.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(dstPath)
			if copyErr != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, copyErr.Error())
			}
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, closeErr.Error())
		}
		_ = os.Remove(srcPath)
	}
	return map[string]any{"path": dstPath, "name": filepath.Base(dstPath)}, nil
}

func (s *Server) remoteHostWindows(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		DisplayID    uint32 `json:"display_id"`
		OnScreenOnly bool   `json:"on_screen_only"`
	}
	if len(payload) > 0 {
		_ = json.Unmarshal(payload, &in)
	}
	windows, err := s.remoteHost.Windows(ctx, s.remoteHostSubjectOf(p))
	if err != nil {
		return nil, asAPIError(err)
	}
	out := make([]kongproto.RemoteHostWindow, 0, len(windows))
	for _, w := range windows {
		if in.OnScreenOnly && !w.IsOnScreen {
			continue
		}
		out = append(out, w)
	}
	return map[string]any{"windows": out}, nil
}

func (s *Server) remoteHostCaptureStart(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.RemoteHostCaptureOptions
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	res, err := s.remoteHost.StartCapture(ctx, s.remoteHostSubjectOf(p), in)
	if err != nil {
		return nil, asAPIError(err)
	}
	return res, nil
}

func (s *Server) remoteHostCaptureStop(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if err := s.remoteHost.StopCapture(s.remoteHostSubjectOf(p), in.SessionID); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Server) remoteHostCaptureList(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	sessions, err := s.remoteHost.CaptureList(s.remoteHostSubjectOf(p))
	if err != nil {
		return nil, asAPIError(err)
	}
	if sessions == nil {
		sessions = []kongproto.RemoteHostSessionSummary{}
	}
	return map[string]any{"sessions": sessions}, nil
}

func (s *Server) remoteHostTicket(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	tok, ttl, err := s.remoteHost.IssueTicket(s.remoteHostSubjectOf(p), in.SessionID)
	if err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"ticket": tok, "ttl_sec": ttl}, nil
}

func (s *Server) remoteHostControlAcquire(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		SessionID string `json:"session_id"`
		Mode      string `json:"mode"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	id, ttl, err := s.remoteHost.ControlAcquire(ctx, s.remoteHostSubjectOf(p), in.SessionID)
	if err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"lease_id": id, "expires_in_sec": ttl}, nil
}

func (s *Server) remoteHostControlRelease(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		SessionID string `json:"session_id"`
		LeaseID   string `json:"lease_id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if err := s.remoteHost.ControlRelease(s.remoteHostSubjectOf(p), in.SessionID, in.LeaseID); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Server) remoteHostInputSend(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		SessionID string                           `json:"session_id"`
		LeaseID   string                           `json:"lease_id"`
		Events    []kongproto.RemoteHostInputEvent `json:"events"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if err := s.remoteHost.SendInput(ctx, s.remoteHostSubjectOf(p), in.SessionID, in.LeaseID, in.Events); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Server) remoteHostSettingsGet(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	subj := s.remoteHostSubjectOf(p)
	if err := s.remoteHost.authz.Authorize(subj, remoteHostActionStatus); err != nil {
		return nil, err
	}
	return s.remoteHost.Settings(), nil
}

func (s *Server) remoteHostSettingsSet(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.RemoteHostSettings
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if err := s.remoteHost.SetSettings(s.remoteHostSubjectOf(p), in); err != nil {
		return nil, asAPIError(err)
	}
	return s.remoteHost.Settings(), nil
}

func (s *Server) remoteHostDeviceSetPermissions(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		ClientID           string `json:"client_id"`
		DesktopDeviceID    string `json:"desktop_device_id"`
		HostScreenView     bool   `json:"host_screen_view"`
		HostDesktopControl bool   `json:"host_desktop_control"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	id := strings.TrimSpace(in.ClientID)
	if id == "" {
		id = strings.TrimSpace(in.DesktopDeviceID)
	}
	return s.setDesktopDevicePermissions(p, id, in.HostScreenView, in.HostDesktopControl)
}

func (s *Server) setDesktopDevicePermissions(p kongproto.Principal, deviceID string, screenView, desktopControl bool) (kongproto.PairedClientSummary, *kongproto.APIError) {
	if s.remoteHost == nil {
		return kongproto.PairedClientSummary{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "Host desktop capabilities are not available on this server.")
	}
	subj := s.remoteHostSubjectOf(p)
	if subj.kind != remoteHostSubjectLocalUI && !canManageDevice(p) {
		return kongproto.PairedClientSummary{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeLocalActionRequired, "Change device permissions from this Mac or an interconnected device.")
	}
	cred, ok := s.remoteHost.deviceCredential(deviceID)
	if !ok {
		return kongproto.PairedClientSummary{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, "Paired device not found.")
	}
	summary, found, err := s.transports.pairing.setDesktopPermissions(cred.ID, screenView, desktopControl)
	if err != nil {
		return kongproto.PairedClientSummary{}, asAPIError(err)
	}
	if !found {
		return kongproto.PairedClientSummary{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, "Paired device not found.")
	}
	s.applyDesktopPermissionChange(summary)
	return summary, nil
}

func (s *Server) remoteHostStopAll(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	if err := s.remoteHost.StopAll(s.remoteHostSubjectOf(p)); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Server) remoteHostUnlockConfigure(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.RemoteHostUnlockConfig
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
	}
	status, err := s.remoteHost.ConfigureUnlock(ctx, s.remoteHostSubjectOf(p), in)
	if err != nil {
		return nil, asAPIError(err)
	}
	return status, nil
}

func (s *Server) remoteHostUnlock(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.RemoteHostUnlockRequest
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
	}
	res, err := s.remoteHost.TryAutoUnlockWithRequest(ctx, s.remoteHostSubjectOf(p), in)
	if err != nil && !res.Unlocked {
		return res, nil
	}
	if err != nil {
		return nil, asAPIError(err)
	}
	return res, nil
}

func (s *Server) remoteHostLock(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	if err := s.remoteHost.LockScreen(ctx, s.remoteHostSubjectOf(p)); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Server) remoteHostPreLoginInstall(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	status, err := s.remoteHost.InstallPreLoginAgent(ctx, s.remoteHostSubjectOf(p))
	if err != nil {
		return nil, asAPIError(err)
	}
	return status, nil
}

func (s *Server) remoteHostPreLoginUninstall(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	status, err := s.remoteHost.UninstallPreLoginAgent(ctx, s.remoteHostSubjectOf(p))
	if err != nil {
		return nil, asAPIError(err)
	}
	return status, nil
}

func (s *Server) remoteHostScreenSharingOpen(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	if err := s.remoteHost.OpenScreenSharingSettings(s.remoteHostSubjectOf(p)); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Server) remoteHostAuditList(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in struct {
		Limit int `json:"limit"`
	}
	if len(payload) > 0 {
		_ = json.Unmarshal(payload, &in)
	}
	recs, err := s.remoteHost.AuditRecords(s.remoteHostSubjectOf(p), in.Limit)
	if err != nil {
		return nil, asAPIError(err)
	}
	if recs == nil {
		recs = []kongproto.RemoteHostAuditRecord{}
	}
	return map[string]any{"records": recs}, nil
}

// applyDesktopPermissionChange is the single enforcement path after an
// authorization change, whether it came from HTTP or RPC.
func (s *Server) applyDesktopPermissionChange(summary kongproto.PairedClientSummary) {
	if s.remoteHost == nil {
		return
	}
	s.remoteHost.ApplyDeviceChange(summary.ID, summary.HostScreenView, summary.HostDesktopControl)
	s.mu.Lock()
	s.broadcastAllLocked("paired_client_changed", summary)
	s.mu.Unlock()
}

// RemoteHostStopAll is the local emergency stop entry. It needs no RPC: the
// menu-bar action calls it directly in the server process.
func (s *Server) RemoteHostStopAll() {
	if s.remoteHost == nil {
		return
	}
	_ = s.remoteHost.StopAll(remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"})
}

// SetRemoteHostIndicatorReady records whether the local stop entry and sharing
// indicator can be created. The UI event loop reports this once it is up, so
// `remotehost.status` says the desktop can share before anything is shared.
func (s *Server) SetRemoteHostIndicatorReady(ready bool) {
	if s.remoteHost == nil {
		return
	}
	s.remoteHost.SetIndicatorReady(ready, nil)
}

// confirmLocal asks the local confirmer when one is installed. Without a
// confirmer the trusted local UI itself is the confirmation surface.
func (m *RemoteHostManager) confirmLocal(subj remoteHostSubject, title, message string) bool {
	if subj.kind != remoteHostSubjectLocalUI {
		return false
	}
	if m.env.Confirmer == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ok, err := m.env.Confirmer.ConfirmLocalAction(ctx, title, message)
	return err == nil && ok
}

func (m *RemoteHostManager) identityLabel() string {
	st := m.Status(remoteHostSubject{kind: remoteHostSubjectLocalUI})
	if st.ServerBundleID != "" {
		return st.ServerBundleID + "@" + st.TeamID
	}
	return m.serverBundleIdentity()
}

func asAPIError(err error) *kongproto.APIError {
	if err == nil {
		return nil
	}
	if apiErr, ok := err.(*kongproto.APIError); ok {
		return apiErr
	}
	return kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
}

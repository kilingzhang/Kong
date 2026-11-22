//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// registerHostCapMethods wires every spec §9 RPC onto the control plane.
func (s *Server) registerHostCapMethods() {
	register := func(name string, ordered bool, h MethodHandler) {
		if s.hostcap == nil {
			return
		}
		s.RegisterMethod(name, "hostcap: "+name, ordered, h)
	}
	register("hostcap.status", false, s.hostCapStatus)
	register("hostcap.request", true, s.hostCapRequest)
	register("hostcap.guide", true, s.hostCapGuide)
	register("hostcap.open_settings", true, s.hostCapOpenSettings)
	register("hostcap.displays", false, s.hostCapDisplays)
	register("hostcap.display.modes", false, s.hostCapDisplayModes)
	register("hostcap.display.set_mode", true, s.hostCapDisplaySetMode)
	register("hostcap.display.restore_modes", true, s.hostCapDisplayRestoreModes)
	register("hostcap.display.virtual.ensure", true, s.hostCapVirtualDisplayEnsure)
	register("hostcap.display.virtual.destroy", true, s.hostCapVirtualDisplayDestroy)
	register("hostcap.windows", false, s.hostCapWindows)
	register("hostcap.capture.start", true, s.hostCapCaptureStart)
	register("hostcap.capture.stop", true, s.hostCapCaptureStop)
	register("hostcap.capture.list", false, s.hostCapCaptureList)
	register("hostcap.ticket", true, s.hostCapTicket)
	register("hostcap.control.acquire", true, s.hostCapControlAcquire)
	register("hostcap.control.release", true, s.hostCapControlRelease)
	register("hostcap.input.send", true, s.hostCapInputSend)
	register("hostcap.file.save_desktop", true, s.hostCapFileSaveDesktop)
	register("hostcap.settings.get", false, s.hostCapSettingsGet)
	register("hostcap.settings.set", true, s.hostCapSettingsSet)
	register("hostcap.device.set_permissions", true, s.hostCapDeviceSetPermissions)
	register("hostcap.stop_all", true, s.hostCapStopAll)
	register("hostcap.audit.list", false, s.hostCapAuditList)
}

func (s *Server) hostCapSubjectOf(p Principal) hostCapSubject {
	if s.hostcap == nil {
		return hostCapSubject{kind: hostCapSubjectUnverified, key: "unverified"}
	}
	return s.hostcap.Subject(p)
}

func (s *Server) hostCapStatus(ctx context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
	subj := s.hostCapSubjectOf(p)
	if err := s.hostcap.authz.Authorize(subj, hostCapActionStatus); err != nil {
		return nil, err
	}
	return s.hostcap.Status(subj), nil
}

type hostCapPermissionInput struct {
	Permission string `json:"permission"`
}

func (in hostCapPermissionInput) parse() (HostCapPermission, *APIError) {
	switch strings.ToLower(strings.TrimSpace(in.Permission)) {
	case "screen_recording", "screen-recording", "screenrecording":
		return HostCapPermissionScreenRecording, nil
	case "accessibility":
		return HostCapPermissionAccessibility, nil
	default:
		return "", NewAPIError(ErrCodeBadRequest, 400, "permission must be screen_recording or accessibility")
	}
}

type hostCapPermissionResult struct {
	Permission     HostCapPermission      `json:"permission"`
	State          HostCapPermissionState `json:"state"`
	GuideAvailable bool                   `json:"guide_available"`
}

func (s *Server) hostCapRequest(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	return s.hostCapPermissionAction(ctx, p, payload, "request")
}

func (s *Server) hostCapGuide(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	return s.hostCapPermissionAction(ctx, p, payload, "guide")
}

func (s *Server) hostCapOpenSettings(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	return s.hostCapPermissionAction(ctx, p, payload, "settings")
}

// hostCapPermissionAction runs one local permission entry from the start. The
// permission's flow is reserved before the local confirmation, so two entries
// or a double click can only ask the user once and can only open one system
// prompt or one drag card.
func (s *Server) hostCapPermissionAction(ctx context.Context, p Principal, payload json.RawMessage, action string) (any, *APIError) {
	var in hostCapPermissionInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}
	perm, apiErr := in.parse()
	if apiErr != nil {
		return nil, apiErr
	}
	subj := s.hostCapSubjectOf(p)
	if subj.kind != hostCapSubjectLocalUI {
		return nil, HostCapAPIError(ErrCodeLocalActionRequired, "Authorize this on the Mac running Kong Server.")
	}
	if !s.hostcap.BeginPermissionFlow(perm) {
		// Another entry already owns this permission's prompt or card. Report
		// the passive state instead of asking again.
		return s.hostCapPermissionResult(perm, s.hostcap.PermissionState(perm), action == "settings"), nil
	}
	title, message := "Allow host access", "Kong Server will ask macOS for this permission. Only continue if you started this from the Mac."
	if action == "settings" {
		title, message = "Open System Settings", "Kong Server will open the macOS privacy settings for this permission."
	}
	if !s.hostcap.confirmLocal(subj, title, message) {
		s.hostcap.EndPermissionFlow(perm)
		return nil, HostCapAPIError(ErrCodeLocalActionRequired, "The Mac user did not confirm this action.")
	}
	var (
		state HostCapPermissionState
		err   error
	)
	switch action {
	case "guide":
		state, err = s.hostcap.GuidePermissionConfirmed(ctx, subj, perm)
	case "settings":
		state, err = s.hostcap.OpenSettingsOrGuideConfirmed(ctx, subj, perm)
	default:
		state, err = s.hostcap.AuthorizePermissionConfirmed(ctx, subj, perm)
	}
	if err != nil {
		return nil, asAPIError(err)
	}
	return s.hostCapPermissionResult(perm, state, action == "settings"), nil
}

func (s *Server) hostCapPermissionResult(perm HostCapPermission, state HostCapPermissionState, ok bool) map[string]any {
	out := map[string]any{
		"permission":      perm,
		"state":           state,
		"guide_available": s.hostcap.serverUI,
	}
	// hostcap.open_settings used to answer with a bare ok, so keep that field
	// for callers that only check success.
	if ok || state == HostCapPermissionGranted {
		out["ok"] = true
	}
	return out
}

func (s *Server) hostCapDisplays(ctx context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
	displays, err := s.hostcap.Displays(ctx, s.hostCapSubjectOf(p))
	if err != nil {
		return nil, asAPIError(err)
	}
	if displays == nil {
		displays = []HostCapDisplay{}
	}
	return map[string]any{"displays": displays}, nil
}

func (s *Server) hostCapDisplayModes(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in struct {
		DisplayID uint32 `json:"display_id"`
	}
	if len(payload) > 0 {
		_ = json.Unmarshal(payload, &in)
	}
	modes, err := s.hostcap.DisplayModes(ctx, s.hostCapSubjectOf(p), in.DisplayID)
	if err != nil {
		return nil, asAPIError(err)
	}
	if modes == nil {
		modes = []HostCapDisplayMode{}
	}
	return map[string]any{"modes": modes}, nil
}

func (s *Server) hostCapDisplaySetMode(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in struct {
		DisplayID uint32 `json:"display_id"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		HiDPI     bool   `json:"hidpi"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}
	if in.Width < 800 || in.Height < 600 {
		return nil, NewAPIError(ErrCodeBadRequest, 400, "width and height must be at least 800x600")
	}
	if err := s.hostcap.SetDisplayMode(ctx, s.hostCapSubjectOf(p), in.DisplayID, in.Width, in.Height, in.HiDPI); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"ok": true}, nil
}

func (s *Server) hostCapDisplayRestoreModes(ctx context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
	if err := s.hostcap.RestoreDisplayModes(ctx, s.hostCapSubjectOf(p)); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"ok": true}, nil
}

func (s *Server) hostCapVirtualDisplayEnsure(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in struct {
		Width  int  `json:"width"`
		Height int  `json:"height"`
		HiDPI  bool `json:"hidpi"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}
	if in.Width < 480 || in.Height < 480 || in.Width > 3840 || in.Height > 3840 {
		return nil, NewAPIError(ErrCodeBadRequest, 400, "width and height must be between 480 and 3840")
	}
	disp, err := s.hostcap.EnsureVirtualDisplay(ctx, s.hostCapSubjectOf(p), in.Width, in.Height, in.HiDPI)
	if err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"display": disp}, nil
}

func (s *Server) hostCapVirtualDisplayDestroy(ctx context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
	if err := s.hostcap.DestroyVirtualDisplay(ctx, s.hostCapSubjectOf(p)); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"ok": true}, nil
}

// hostCapFileSaveDesktop moves a previously uploaded attachment from
// <StateDir>/uploads/ into the host user's ~/Desktop/ folder under an active
// remote control lease.
func (s *Server) hostCapFileSaveDesktop(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in struct {
		SessionID  string `json:"session_id"`
		LeaseID    string `json:"lease_id"`
		UploadPath string `json:"upload_path"`
		Filename   string `json:"filename"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}
	if err := s.hostcap.ValidateControlLease(s.hostCapSubjectOf(p), in.SessionID, in.LeaseID); err != nil {
		return nil, asAPIError(err)
	}
	uploadsDir := filepath.Clean(filepath.Join(s.cfg.StateDir, "uploads"))
	srcPath := filepath.Clean(strings.TrimSpace(in.UploadPath))
	rel, err := filepath.Rel(uploadsDir, srcPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return nil, NewAPIError(ErrCodeBadRequest, 400, "upload_path must reside inside uploads directory")
	}
	info, err := os.Lstat(srcPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, NewAPIError(ErrCodeBadRequest, 400, "uploaded file not found")
	}
	name := filepath.Base(strings.TrimSpace(in.Filename))
	if name == "" || name == "." || name == ".." || name == string(os.PathSeparator) {
		name = filepath.Base(srcPath)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, NewAPIError(ErrCodeInternal, 500, "home directory unavailable")
	}
	desktopDir := filepath.Join(home, "Desktop")
	if err := os.MkdirAll(desktopDir, 0o755); err != nil {
		return nil, NewAPIError(ErrCodeInternal, 500, err.Error())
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
			return nil, NewAPIError(ErrCodeInternal, 500, openErr.Error())
		}
		outF, createErr := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if createErr != nil {
			_ = inF.Close()
			return nil, NewAPIError(ErrCodeInternal, 500, createErr.Error())
		}
		_, copyErr := io.Copy(outF, inF)
		_ = inF.Close()
		closeErr := outF.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(dstPath)
			if copyErr != nil {
				return nil, NewAPIError(ErrCodeInternal, 500, copyErr.Error())
			}
			return nil, NewAPIError(ErrCodeInternal, 500, closeErr.Error())
		}
		_ = os.Remove(srcPath)
	}
	return map[string]any{"path": dstPath, "name": filepath.Base(dstPath)}, nil
}

func (s *Server) hostCapWindows(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in struct {
		DisplayID    uint32 `json:"display_id"`
		OnScreenOnly bool   `json:"on_screen_only"`
	}
	if len(payload) > 0 {
		_ = json.Unmarshal(payload, &in)
	}
	windows, err := s.hostcap.Windows(ctx, s.hostCapSubjectOf(p))
	if err != nil {
		return nil, asAPIError(err)
	}
	out := make([]HostCapWindow, 0, len(windows))
	for _, w := range windows {
		if in.OnScreenOnly && !w.IsOnScreen {
			continue
		}
		out = append(out, w)
	}
	return map[string]any{"windows": out}, nil
}

func (s *Server) hostCapCaptureStart(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in HostCapCaptureOptions
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}
	res, err := s.hostcap.StartCapture(ctx, s.hostCapSubjectOf(p), in)
	if err != nil {
		return nil, asAPIError(err)
	}
	return res, nil
}

func (s *Server) hostCapCaptureStop(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}
	if err := s.hostcap.StopCapture(s.hostCapSubjectOf(p), in.SessionID); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Server) hostCapCaptureList(_ context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
	sessions, err := s.hostcap.CaptureList(s.hostCapSubjectOf(p))
	if err != nil {
		return nil, asAPIError(err)
	}
	if sessions == nil {
		sessions = []HostCapSessionSummary{}
	}
	return map[string]any{"sessions": sessions}, nil
}

func (s *Server) hostCapTicket(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}
	tok, ttl, err := s.hostcap.IssueTicket(s.hostCapSubjectOf(p), in.SessionID)
	if err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"ticket": tok, "ttl_sec": ttl}, nil
}

func (s *Server) hostCapControlAcquire(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in struct {
		SessionID string `json:"session_id"`
		Mode      string `json:"mode"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}
	id, ttl, err := s.hostcap.ControlAcquire(ctx, s.hostCapSubjectOf(p), in.SessionID)
	if err != nil {
		return nil, asAPIError(err)
	}
	return map[string]any{"lease_id": id, "expires_in_sec": ttl}, nil
}

func (s *Server) hostCapControlRelease(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in struct {
		SessionID string `json:"session_id"`
		LeaseID   string `json:"lease_id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}
	if err := s.hostcap.ControlRelease(s.hostCapSubjectOf(p), in.SessionID, in.LeaseID); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Server) hostCapInputSend(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in struct {
		SessionID string              `json:"session_id"`
		LeaseID   string              `json:"lease_id"`
		Events    []HostCapInputEvent `json:"events"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}
	if err := s.hostcap.SendInput(ctx, s.hostCapSubjectOf(p), in.SessionID, in.LeaseID, in.Events); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Server) hostCapSettingsGet(_ context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
	subj := s.hostCapSubjectOf(p)
	if err := s.hostcap.authz.Authorize(subj, hostCapActionStatus); err != nil {
		return nil, err
	}
	return s.hostcap.Settings(), nil
}

func (s *Server) hostCapSettingsSet(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in HostCapSettings
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}
	if err := s.hostcap.SetSettings(s.hostCapSubjectOf(p), in); err != nil {
		return nil, asAPIError(err)
	}
	return s.hostcap.Settings(), nil
}

func (s *Server) hostCapDeviceSetPermissions(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in struct {
		ClientID           string `json:"client_id"`
		DesktopDeviceID    string `json:"desktop_device_id"`
		HostScreenView     bool   `json:"host_screen_view"`
		HostDesktopControl bool   `json:"host_desktop_control"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
	}
	id := strings.TrimSpace(in.ClientID)
	if id == "" {
		id = strings.TrimSpace(in.DesktopDeviceID)
	}
	return s.setDesktopDevicePermissions(p, id, in.HostScreenView, in.HostDesktopControl)
}

func (s *Server) setDesktopDevicePermissions(p Principal, deviceID string, screenView, desktopControl bool) (PairedClientSummary, *APIError) {
	if s.hostcap == nil {
		return PairedClientSummary{}, HostCapAPIError(ErrCodeHostCapUnsupported, "Host desktop capabilities are not available on this server.")
	}
	subj := s.hostCapSubjectOf(p)
	if subj.kind != hostCapSubjectLocalUI {
		return PairedClientSummary{}, HostCapAPIError(ErrCodeLocalActionRequired, "Change device permissions on the Mac running Kong Server.")
	}
	cred, ok := s.hostcap.deviceCredential(deviceID)
	if !ok {
		return PairedClientSummary{}, HostCapAPIError(ErrCodeTargetNotFound, "Paired device not found.")
	}
	summary, found, err := s.pairing.setDesktopPermissions(cred.ID, screenView, desktopControl)
	if err != nil {
		return PairedClientSummary{}, asAPIError(err)
	}
	if !found {
		return PairedClientSummary{}, HostCapAPIError(ErrCodeTargetNotFound, "Paired device not found.")
	}
	s.applyDesktopPermissionChange(summary)
	return summary, nil
}

func (s *Server) hostCapStopAll(_ context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
	if err := s.hostcap.StopAll(s.hostCapSubjectOf(p)); err != nil {
		return nil, asAPIError(err)
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Server) hostCapAuditList(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
	var in struct {
		Limit int `json:"limit"`
	}
	if len(payload) > 0 {
		_ = json.Unmarshal(payload, &in)
	}
	recs, err := s.hostcap.AuditRecords(s.hostCapSubjectOf(p), in.Limit)
	if err != nil {
		return nil, asAPIError(err)
	}
	if recs == nil {
		recs = []HostCapAuditRecord{}
	}
	return map[string]any{"records": recs}, nil
}

// applyDesktopPermissionChange is the single enforcement path after an
// authorization change, whether it came from HTTP or RPC.
func (s *Server) applyDesktopPermissionChange(summary PairedClientSummary) {
	if s.hostcap == nil {
		return
	}
	s.hostcap.ApplyDeviceChange(summary.ID, summary.HostScreenView, summary.HostDesktopControl)
	s.mu.Lock()
	s.broadcastAllLocked("paired_client_changed", summary)
	s.mu.Unlock()
}

// HostCapStopAll is the local emergency stop entry. It needs no RPC: the
// menu-bar action calls it directly in the server process.
func (s *Server) HostCapStopAll() {
	if s.hostcap == nil {
		return
	}
	_ = s.hostcap.StopAll(hostCapSubject{kind: hostCapSubjectLocalUI, key: "local-ui", label: "Kong.app"})
}

// SetHostCapIndicatorReady records whether the local stop entry and sharing
// indicator can be created. The UI event loop reports this once it is up, so
// `hostcap.status` says the desktop can share before anything is shared.
func (s *Server) SetHostCapIndicatorReady(ready bool) {
	if s.hostcap == nil {
		return
	}
	s.hostcap.SetIndicatorReady(ready, nil)
}

// confirmLocal asks the local confirmer when one is installed. Without a
// confirmer the trusted local UI itself is the confirmation surface.
func (m *HostCapManager) confirmLocal(subj hostCapSubject, title, message string) bool {
	if subj.kind != hostCapSubjectLocalUI {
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

func (m *HostCapManager) identityLabel() string {
	st := m.Status(hostCapSubject{kind: hostCapSubjectLocalUI})
	if st.ServerBundleID != "" {
		return st.ServerBundleID + "@" + st.TeamID
	}
	return m.serverBundleIdentity()
}

func asAPIError(err error) *APIError {
	if err == nil {
		return nil
	}
	if apiErr, ok := err.(*APIError); ok {
		return apiErr
	}
	return NewAPIError(ErrCodeInternal, 500, err.Error())
}

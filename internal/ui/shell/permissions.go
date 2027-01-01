package shell

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/permissionflow"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

// PermissionEntry describes the live state of one OS permission on this device.
type PermissionEntry struct {
	ID         string
	State      string // "granted" | "not_determined" | "denied" | "on_demand" | "unsupported"
	DetailCode string
	Busy       bool
	Err        string
}

// PermissionRuntime holds cached passive permission probes and active request
// / System Settings guide workflows for the permissions this app uses itself.
// Screen Recording and Accessibility are not among them: Kong Server captures
// the screen and sends input, so it checks and guides both (remotehost.status).
type PermissionRuntime struct {
	Mu       sync.Mutex
	Inited   bool
	Scanning bool
	Entries  map[string]PermissionEntry
	Gen      uint64
}

// LocalPermissions returns the cached local OS permission states and whether a
// probe is still running. It never probes on the caller's goroutine: the
// probes ask system services, and the caller is drawing a frame. The first
// call starts a background probe that redraws the settings window when done.
func (ctl *Controller) LocalPermissions() (map[string]PermissionEntry, bool) {
	if ctl == nil {
		return nil, false
	}
	ctl.Perms.Mu.Lock()
	start := !ctl.Perms.Inited && !ctl.Perms.Scanning
	if start {
		ctl.Perms.Scanning = true
	}
	out := make(map[string]PermissionEntry, len(ctl.Perms.Entries))
	for k, v := range ctl.Perms.Entries {
		out[k] = v
	}
	loading := ctl.Perms.Scanning
	ctl.Perms.Mu.Unlock()
	if start {
		go ctl.refreshLocalPermissionsAndRedraw()
	}
	return out, loading
}

// RefreshLocalPermissionsAsync triggers an asynchronous passive permission probe
// and invalidates settings windows when updated.
func (ctl *Controller) RefreshLocalPermissionsAsync() {
	if ctl == nil {
		return
	}
	ctl.Perms.Mu.Lock()
	ctl.Perms.Scanning = true
	ctl.Perms.Mu.Unlock()
	go ctl.refreshLocalPermissionsAndRedraw()
}

func (ctl *Controller) refreshLocalPermissionsAndRedraw() {
	ctl.RefreshLocalPermissionsSync()
	ctl.runNoticesOnMain(func() {
		if ctl.host != nil {
			ctl.host.InvalidateSettingsWindow()
		}
	})
}

// RefreshLocalPermissionsSync synchronously runs passive OS permission probes
// (zero system prompts) and updates the cached runtime table.
func (ctl *Controller) RefreshLocalPermissionsSync() {
	if ctl == nil {
		return
	}
	entries := ctl.probeLocalPermissionEntries()
	ctl.Perms.Mu.Lock()
	if ctl.Perms.Entries == nil {
		ctl.Perms.Entries = make(map[string]PermissionEntry, len(entries))
	}
	for id, ent := range entries {
		if prev, ok := ctl.Perms.Entries[id]; ok && prev.Busy {
			ent.Busy = true
		}
		ctl.Perms.Entries[id] = ent
	}
	ctl.Perms.Inited = true
	ctl.Perms.Scanning = false
	ctl.Perms.Gen++
	ctl.Perms.Mu.Unlock()
}

func (ctl *Controller) probeLocalPermissionEntries() map[string]PermissionEntry {
	out := make(map[string]PermissionEntry, 8)
	out["fskit"] = probeLocalWorkspaceMountPermission()

	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
		out["local_network"] = PermissionEntry{ID: "local_network", State: "on_demand"}
	}
	out["microphone"] = checkPermissionFlowEntry("microphone", permissionflow.Microphone)
	if !kit.PlatformDesktop {
		// Only the phone app scans codes and takes photos. A computer has no
		// use for the camera, and the signed Mac app could not be granted it.
		out["camera"] = checkPermissionFlowEntry("camera", permissionflow.Camera)
	}

	if runtime.GOOS == "ios" {
		// The notices service exists on the Mac only.
		out["notifications"] = checkPermissionFlowEntry("notifications", permissionflow.Notifications)
		return out
	}
	notifState, _, notifErr := ctl.NotificationPermission()
	out["notifications"] = normalizeNotificationPermissionEntry(notifState, notifErr)
	return out
}

func checkPermissionFlowEntry(id string, p permissionflow.Permission) PermissionEntry {
	st, err := permissionflow.Check(p)
	if errors.Is(err, errors.ErrUnsupported) {
		return PermissionEntry{ID: id, State: "unsupported"}
	}
	if err != nil {
		return PermissionEntry{ID: id, State: "not_determined", Err: err.Error()}
	}
	return PermissionEntry{ID: id, State: permissionFlowStatusString(st)}
}

func permissionFlowStatusString(st permissionflow.Status) string {
	switch st {
	case permissionflow.Granted:
		return "granted"
	case permissionflow.Denied, permissionflow.Restricted: // by the user, or by the organization
		return "denied"
	case permissionflow.NotDetermined:
		return "not_determined"
	default:
		return "not_determined"
	}
}

func normalizeNotificationPermissionEntry(state string, err error) PermissionEntry {
	if runtime.GOOS != "darwin" {
		return PermissionEntry{ID: "notifications", State: "unsupported"}
	}
	ent := PermissionEntry{ID: "notifications"}
	if err != nil {
		ent.Err = err.Error()
	}
	switch strings.TrimSpace(strings.ToLower(state)) {
	case "authorized":
		ent.State = "granted"
	case "denied":
		ent.State = "denied"
	default:
		ent.State = "not_determined"
	}
	return ent
}

func (ctl *Controller) setPermissionBusy(id string, busy bool, errMsg string) {
	ctl.Perms.Mu.Lock()
	if ctl.Perms.Entries == nil {
		ctl.Perms.Entries = make(map[string]PermissionEntry)
	}
	ent := ctl.Perms.Entries[id]
	ent.ID = id
	ent.Busy = busy
	if errMsg != "" || !busy {
		ent.Err = errMsg
	}
	ctl.Perms.Entries[id] = ent
	ctl.Perms.Mu.Unlock()
	ctl.runNoticesOnMain(func() {
		if ctl.host != nil {
			ctl.host.InvalidateSettingsWindow()
		}
	})
}

// TriggerLocalPermission runs request / guide / open_settings for one local
// permission without blocking the UI thread.
func (ctl *Controller) TriggerLocalPermission(id, action string) {
	if ctl == nil {
		return
	}
	switch id {
	case "fskit":
		ctl.triggerLocalFSKitAction()
		return
	case "local_network":
		ctl.openLocalNetworkSettings()
		return
	case "notifications":
		if runtime.GOOS != "ios" {
			ctl.triggerLocalNotificationPermission(action)
			return
		}
	}
	pf, ok := mapPermissionFlowTarget(id)
	if !ok {
		return
	}
	ctl.setPermissionBusy(id, true, "")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		var err error
		switch action {
		case "request":
			_, err = permissionflow.Request(ctx, pf)
		case "guide":
			_, err = permissionflow.Guide(ctx, pf, permissionflow.GuideOptions{})
		default:
			err = permissionflow.OpenSettings(pf)
		}
		ctl.RefreshLocalPermissionsSync()
		errMsg := ""
		if err != nil && !errors.Is(err, context.Canceled) {
			errMsg = err.Error()
		}
		ctl.setPermissionBusy(id, false, errMsg)
	}()
}

func mapPermissionFlowTarget(id string) (permissionflow.Permission, bool) {
	switch id {
	case "microphone":
		return permissionflow.Microphone, true
	case "camera":
		return permissionflow.Camera, true
	case "notifications":
		return permissionflow.Notifications, true
	default:
		return "", false
	}
}

func (ctl *Controller) openLocalNetworkSettings() {
	const id = "local_network"
	ctl.setPermissionBusy(id, true, "")
	go func() {
		errMsg := ""
		if err := ctl.openLocalNetworkSettingsPage(); err != nil {
			errMsg = err.Error()
		}
		ctl.setPermissionBusy(id, false, errMsg)
	}()
}

func (ctl *Controller) openLocalNetworkSettingsPage() error {
	if runtime.GOOS == "ios" {
		// iOS keeps every switch of an app, this one included, on one page.
		return permissionflow.OpenSettings(permissionflow.Notifications)
	}
	svc, err := ctl.notificationService()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return svc.OpenSystemSettingsPane(ctx, "local-network")
}

func (ctl *Controller) triggerLocalNotificationPermission(action string) {
	ctl.setPermissionBusy("notifications", true, "")
	go func() {
		svc, err := ctl.notificationService()
		if err != nil {
			ctl.setPermissionBusy("notifications", false, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if action == "request" {
			next, reqErr := svc.RequestAuthorization(ctx)
			ctl.Notices.Mu.Lock()
			ctl.Notices.Permission = next
			ctl.Notices.PermissionErr = reqErr
			ctl.Notices.Mu.Unlock()
			err = reqErr
		} else {
			err = svc.OpenSettings(ctx)
		}
		ctl.RefreshLocalPermissionsSync()
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		ctl.setPermissionBusy("notifications", false, errMsg)
	}()
}

// LocalFSKitPollInterval controls FSKit enable polling frequency during active guide.
const localFSKitPollInterval = 1200 * time.Millisecond

// mountSetupInProgress reports whether the mount component can still become
// ready by itself: the extension waits for its switch, WinFsp for its installer.
func mountSetupInProgress(code string) bool {
	return code == kongproto.AttachedWorkspaceStatusFSKitDisabled ||
		code == kongproto.AttachedWorkspaceStatusWinFspMissing
}

func (ctl *Controller) triggerLocalFSKitAction() {
	ctl.setPermissionBusy("fskit", true, "")
	go func() {
		openErr := openLocalFSKitSettingsFallback()
		if openErr != nil && runtime.GOOS == "darwin" {
			svc, err := ctl.notificationService()
			if err != nil {
				openErr = err
			} else if svc == nil {
				openErr = errors.New("system settings service unavailable")
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				openErr = svc.OpenSystemSettingsPane(ctx, "extensions")
				cancel()
			}
		}
		errMsg := ""
		canceled := isMountSetupCanceled(openErr)
		if openErr != nil && !canceled {
			errMsg = openErr.Error()
		}
		// Poll passively so the row turns green as soon as the user flips the
		// System Settings switch (macOS) or the WinFsp installer finishes
		// (Windows). A refused UAC prompt or a missing installer ends it at
		// once: nothing is going to change.
		if openErr == nil && !canceled {
			deadline := time.Now().Add(90 * time.Second)
			for time.Now().Before(deadline) {
				ent := probeLocalWorkspaceMountPermission()
				if ent.State == "granted" || !mountSetupInProgress(ent.DetailCode) {
					break
				}
				time.Sleep(localFSKitPollInterval)
			}
		}
		ctl.RefreshLocalPermissionsSync()
		ctl.setPermissionBusy("fskit", false, errMsg)
	}()
}

package main

import (
	"context"
	"runtime"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"kong/internal/kongproto"
	devicesui "kong/internal/ui/devices"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
)

// remotePermissionActions records, per device and permission row, why the
// last action started from the System Permissions page did nothing, and
// which are still running. The page reads it on the UI thread while an
// action finishes on its own goroutine, hence the lock.
type remotePermissionActions struct {
	mu      sync.Mutex
	failed  map[string]string
	running map[string]bool
}

func remotePermissionKey(targetServerID, permID string) string {
	return targetServerID + "\x00" + permID
}

// start marks the row's action as running and drops what it failed on before.
func (s *remotePermissionActions) start(targetServerID, permID string) {
	key := remotePermissionKey(targetServerID, permID)
	s.mu.Lock()
	if s.failed == nil {
		s.failed = make(map[string]string)
	}
	if s.running == nil {
		s.running = make(map[string]bool)
	}
	delete(s.failed, key)
	s.running[key] = true
	s.mu.Unlock()
}

// finish records why the action did nothing. An empty reason means it ran.
func (s *remotePermissionActions) finish(targetServerID, permID, reason string) {
	key := remotePermissionKey(targetServerID, permID)
	s.mu.Lock()
	delete(s.running, key)
	if reason == "" {
		delete(s.failed, key)
	} else {
		if s.failed == nil {
			s.failed = make(map[string]string)
		}
		s.failed[key] = reason
	}
	s.mu.Unlock()
}

// outcome reports the row's last failure and whether an action is running.
func (s *remotePermissionActions) outcome(targetServerID, permID string) (reason string, running bool) {
	key := remotePermissionKey(targetServerID, permID)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failed[key], s.running[key]
}

func (h *settingsHost) SystemPermissionsForTarget(targetServerID string) settingsui.SystemPermissionsSnapshot {
	target := kit.NormalizeServerID(targetServerID)
	if target != kit.LocalServerID {
		return h.remoteSystemPermissionsSnapshot(target)
	}
	return h.localSystemPermissionsSnapshot()
}

// serverPermissionEntry is the state of a permission that Kong Server holds
// for this Mac. macOS grants it to the program that uses it, and only the
// server captures the screen and sends input. ok is false while the server has
// not said, and where the permission does not exist.
func serverPermissionEntry(st devicesui.RemoteHostUIState, permID string) (ent shellui.PermissionEntry, ok bool) {
	if !st.Loaded || !strings.EqualFold(st.Status.Platform, "darwin") {
		return ent, false
	}
	state := st.Status.ScreenRecording
	if permID == string(kongproto.RemoteHostPermissionAccessibility) {
		state = st.Status.Accessibility
	}
	ent = shellui.PermissionEntry{ID: permID, Busy: strings.HasPrefix(st.BusyPerm, permID+":")}
	switch state {
	case kongproto.RemoteHostPermissionGranted:
		ent.State = settingsui.SystemPermStateGranted
		return ent, true
	case kongproto.RemoteHostPermissionDenied:
		ent.State = settingsui.SystemPermStateDenied
	case kongproto.RemoteHostPermissionUnknown:
		ent.State = settingsui.SystemPermStateNotDetermined
	default:
		return ent, false
	}
	if st.FailedPerm == permID {
		ent.Err = st.PermErr
	}
	return ent, true
}

func (h *settingsHost) localSystemPermissionsSnapshot() settingsui.SystemPermissionsSnapshot {
	raw, loading := h.a.shell().LocalPermissions()
	var server devicesui.RemoteHostUIState
	// On a phone, and on a computer that works through another one, the
	// "local" server is that other machine. Its grants are not this device's.
	if h.a.gwMgr().CanOpenInLocalHostShell(kit.LocalServerID) {
		devices := h.a.subsystems.devices
		if devices.RemoteHost.LastErr == "" {
			devices.EnsureRemoteHostStatus(false)
		}
		server = devices.RemoteHost
		loading = loading || server.Loading
		for _, permID := range []string{"screen_recording", "accessibility"} {
			if ent, ok := serverPermissionEntry(server, permID); ok {
				raw[permID] = ent
			}
		}
	}

	ordered := []struct {
		id    string
		group string
	}{
		{id: "fskit", group: settingsui.SystemPermGroupRemote},
		{id: "screen_recording", group: settingsui.SystemPermGroupRemote},
		{id: "accessibility", group: settingsui.SystemPermGroupRemote},
		{id: "local_network", group: settingsui.SystemPermGroupRemote},
		{id: "microphone", group: settingsui.SystemPermGroupMedia},
		{id: "camera", group: settingsui.SystemPermGroupMedia},
		{id: "notifications", group: settingsui.SystemPermGroupNotices},
	}

	items := make([]settingsui.SystemPermissionItem, 0, len(ordered))
	pending := 0
	for _, spec := range ordered {
		ent, ok := raw[spec.id]
		if !ok || ent.State == settingsui.SystemPermStateUnsupported {
			continue
		}
		action := settingsui.PermissionActionForState(spec.id, ent.State, ent.DetailCode)
		if spec.id == "fskit" && ent.State == settingsui.SystemPermStateGranted && runtime.GOOS != "darwin" {
			// Only macOS has a settings page for the mount component.
			action = settingsui.SystemPermActionNone
		}
		item := settingsui.SystemPermissionItem{
			ID:           spec.id,
			Group:        spec.group,
			OS:           runtime.GOOS,
			DetailCode:   ent.DetailCode,
			State:        ent.State,
			Action:       action,
			NeedsRestart: spec.id == "screen_recording" && server.Status.NeedsRestart,
			Busy:         ent.Busy,
			Err:          ent.Err,
		}
		if ent.State == settingsui.SystemPermStateDenied || ent.State == settingsui.SystemPermStateNotDetermined ||
			item.Action == settingsui.SystemPermActionInstall {
			pending++
		}
		items = append(items, item)
	}
	return settingsui.SystemPermissionsSnapshot{
		TargetServerID: kit.LocalServerID,
		TargetLabel:    h.a.gwMgr().ServerLabel(kit.LocalServerID),
		IsRemote:       false,
		PendingCount:   pending,
		Loading:        loading,
		Items:          items,
	}
}

func (h *settingsHost) remoteSystemPermissionsSnapshot(target string) settingsui.SystemPermissionsSnapshot {
	cards := h.a.gwMgr().DeviceNodeCards()
	var card *kongproto.NodeCard
	for i := range cards {
		if strings.EqualFold(strings.TrimSpace(cards[i].HostID), target) {
			card = &cards[i]
			break
		}
	}
	label := h.a.gwMgr().ServerLabel(target)
	if card != nil {
		label = kit.FirstNonEmptyString(kit.FirstDisplayHostLabel(card.Label, card.Capabilities.Hostname), label)
	}
	snap := settingsui.SystemPermissionsSnapshot{
		TargetServerID: target,
		TargetLabel:    label,
		IsRemote:       true,
	}
	if card == nil {
		return snap
	}
	var items []settingsui.SystemPermissionItem
	pending := 0

	if card.Capabilities.AttachedWorkspaceStatus != kongproto.AttachedWorkspaceStatusUnsupportedOS {
		status := card.Capabilities.AttachedWorkspaceStatus
		ready := card.Capabilities.SupportsAttachedWorkspace || status == kongproto.AttachedWorkspaceStatusReady
		state := settingsui.MountPermissionState(status, ready)
		st, act := state, settingsui.PermissionActionForState("fskit", state, status)
		// Opening settings only makes sense on a Mac; WinFsp has no page to
		// open once installed, and Linux needs the package manager.
		if ready && !strings.EqualFold(card.Capabilities.OS, "darwin") {
			act = settingsui.SystemPermActionNone
		}
		// Installing WinFsp is a Windows-only action; the same status code from
		// another OS cannot be fixed from here.
		if act == settingsui.SystemPermActionInstall && !strings.EqualFold(card.Capabilities.OS, "windows") {
			act = settingsui.SystemPermActionNone
		}
		if st == settingsui.SystemPermStateDenied || act == settingsui.SystemPermActionInstall {
			pending++
		}
		items = append(items, settingsui.SystemPermissionItem{
			ID:         "fskit",
			Group:      settingsui.SystemPermGroupRemote,
			OS:         card.Capabilities.OS,
			DetailCode: card.Capabilities.AttachedWorkspaceStatus,
			State:      st,
			Action:     act,
		})
	}
	if strings.EqualFold(card.Capabilities.OS, "darwin") {
		// Only macOS has these two, and its Kong Server lets nobody but the
		// person at that Mac allow them.
		for _, perm := range []struct {
			id    string
			ready bool
		}{
			{id: "screen_recording", ready: card.Capabilities.ScreenCaptureReady},
			{id: "accessibility", ready: card.Capabilities.AccessibilityReady},
		} {
			item := settingsui.SystemPermissionItem{
				ID:     perm.id,
				Group:  settingsui.SystemPermGroupRemote,
				OS:     card.Capabilities.OS,
				State:  settingsui.SystemPermStateGranted,
				Action: settingsui.SystemPermActionNone,
			}
			if !perm.ready {
				item.State = settingsui.SystemPermStateDenied
				item.Action = settingsui.SystemPermActionOnDevice
				pending++
			}
			items = append(items, item)
		}
	}
	for index := range items {
		reason, running := h.remotePerms.outcome(target, items[index].ID)
		items[index].Busy = running
		// A row that is ready has nothing left to explain.
		if items[index].State != settingsui.SystemPermStateGranted {
			items[index].Err = reason
		}
	}
	snap.Items = items
	snap.PendingCount = pending
	return snap
}

func (h *settingsHost) RefreshSystemPermissionsAsync(targetServerID string) {
	target := kit.NormalizeServerID(targetServerID)
	if target == kit.LocalServerID {
		h.a.shell().RefreshLocalPermissionsAsync()
		h.a.subsystems.devices.EnsureRemoteHostStatus(true)
		return
	}
	h.a.gwMgr().RefreshServerStatus()
	h.a.settingsCtrl().RefreshRemoteDeviceStatusAsync(target, true)
	h.a.settingsCtrl().RefreshRemoteDeviceHostStatusAsync(target, true)
}

func (h *settingsHost) TriggerSystemPermission(targetServerID, permID, action string) {
	target := kit.NormalizeServerID(targetServerID)
	if target == kit.LocalServerID {
		switch permID {
		case "screen_recording", "accessibility":
			mode := action
			if action == settingsui.SystemPermActionOpenSettings {
				mode = "settings"
			}
			h.a.subsystems.devices.RemoteHostPermissionAction(permID, mode)
		default:
			h.a.shell().TriggerLocalPermission(permID, action)
		}
		return
	}
	if permID != "fskit" {
		// Everything else is allowed at the device itself.
		return
	}
	h.remotePerms.start(target, permID)
	h.InvalidateSettingsWindow()
	go func() {
		// The device may be holding a system prompt for the user.
		ctx, cancel := context.WithTimeout(context.Background(), kongproto.WSFSOpenSettingsBudget)
		defer cancel()
		reason := h.openRemoteMountSettings(ctx, target)
		mygo.RunOnMain(func() {
			h.a.gwMgr().RefreshServerStatus()
			h.remotePerms.finish(target, permID, reason)
			h.InvalidateSettingsWindow()
		})
	}()
}

// openRemoteMountSettings opens the mount setup on a device and reports why it
// did nothing, in words for the user. An empty result means it opened.
func (h *settingsHost) openRemoteMountSettings(ctx context.Context, target string) string {
	var out kongproto.WSFSOpenSettingsOutput
	err := h.a.gwMgr().CallServerNode(ctx, target, "wsfs.open_settings", nil, &out)
	return kit.MountSetupResultText(h.a.msg(), h.a.gwMgr().ServerLabelOrEmpty(target), err, out)
}

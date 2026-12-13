package main

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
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

func (h *settingsHost) localSystemPermissionsSnapshot() settingsui.SystemPermissionsSnapshot {
	raw, loading := h.a.shell().LocalPermissions()
	needsRestart := h.a.subsystems.devices.RemoteHost.Status.NeedsRestart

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
			DetailCode:   ent.DetailCode,
			State:        ent.State,
			Action:       action,
			NeedsRestart: spec.id == "screen_recording" && needsRestart,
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
	if strings.EqualFold(card.Capabilities.OS, "darwin") || card.Capabilities.SupportsRemoteDesktop {
		srState := settingsui.SystemPermStateDenied
		srAct := settingsui.SystemPermActionGuide
		if card.Capabilities.ScreenCaptureReady {
			srState = settingsui.SystemPermStateGranted
			srAct = settingsui.SystemPermActionOpenSettings
		} else {
			pending++
		}
		items = append(items, settingsui.SystemPermissionItem{
			ID:     "screen_recording",
			Group:  settingsui.SystemPermGroupRemote,
			OS:     card.Capabilities.OS,
			State:  srState,
			Action: srAct,
		})
		axState := settingsui.SystemPermStateDenied
		axAct := settingsui.SystemPermActionGuide
		if card.Capabilities.AccessibilityReady {
			axState = settingsui.SystemPermStateGranted
			axAct = settingsui.SystemPermActionOpenSettings
		} else {
			pending++
		}
		items = append(items, settingsui.SystemPermissionItem{
			ID:     "accessibility",
			Group:  settingsui.SystemPermGroupRemote,
			OS:     card.Capabilities.OS,
			State:  axState,
			Action: axAct,
		})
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
		h.a.shell().TriggerLocalPermission(permID, action)
		return
	}
	h.remotePerms.start(target, permID)
	h.InvalidateSettingsWindow()
	go func() {
		wait := 20 * time.Second
		if permID == "fskit" {
			// The device may be holding a system prompt for the user.
			wait = kongproto.WSFSOpenSettingsBudget
		}
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		reason := h.runRemotePermissionAction(ctx, target, permID, action)
		mygo.RunOnMain(func() {
			h.a.gwMgr().RefreshServerStatus()
			h.remotePerms.finish(target, permID, reason)
			h.InvalidateSettingsWindow()
		})
	}()
}

// runRemotePermissionAction runs one action on a device and reports why it
// did nothing, in words for the user. An empty result means it ran.
func (h *settingsHost) runRemotePermissionAction(ctx context.Context, target, permID, action string) string {
	switch permID {
	case "fskit":
		var out kongproto.WSFSOpenSettingsOutput
		err := h.a.gwMgr().CallServerNode(ctx, target, "wsfs.open_settings", nil, &out)
		return kit.MountSetupResultText(h.a.msg(), h.a.gwMgr().ServerLabelOrEmpty(target), err, out)
	case "screen_recording", "accessibility":
		method := "remotehost.guide"
		if action == settingsui.SystemPermActionOpenSettings {
			method = "remotehost.open_settings"
		}
		if err := h.a.gwMgr().CallServerNode(ctx, target, method, map[string]any{"permission": permID}, nil); err != nil {
			return err.Error()
		}
	}
	return ""
}

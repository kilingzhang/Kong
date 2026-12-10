package main

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

func (h *settingsHost) SystemPermissionsForTarget(targetServerID string) settingsui.SystemPermissionsSnapshot {
	target := kit.NormalizeServerID(targetServerID)
	if target != kit.LocalServerID {
		return h.remoteSystemPermissionsSnapshot(target)
	}
	return h.localSystemPermissionsSnapshot()
}

func (h *settingsHost) localSystemPermissionsSnapshot() settingsui.SystemPermissionsSnapshot {
	raw := h.a.shell().LocalPermissions()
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
		item := settingsui.SystemPermissionItem{
			ID:           spec.id,
			Group:        spec.group,
			DetailCode:   ent.DetailCode,
			State:        ent.State,
			Action:       permissionActionForState(spec.id, ent.State),
			NeedsRestart: spec.id == "screen_recording" && needsRestart,
			Busy:         ent.Busy,
			Err:          ent.Err,
		}
		if ent.State == settingsui.SystemPermStateDenied || ent.State == settingsui.SystemPermStateNotDetermined {
			pending++
		}
		items = append(items, item)
	}
	return settingsui.SystemPermissionsSnapshot{
		TargetServerID: kit.LocalServerID,
		TargetLabel:    h.a.gwMgr().ServerLabel(kit.LocalServerID),
		IsRemote:       false,
		PendingCount:   pending,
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
		st := settingsui.SystemPermStateDenied
		act := settingsui.SystemPermActionGuide
		if card.Capabilities.SupportsAttachedWorkspace {
			st = settingsui.SystemPermStateGranted
			act = settingsui.SystemPermActionOpenSettings
		} else {
			pending++
		}
		if !strings.EqualFold(card.Capabilities.OS, "darwin") {
			if !card.Capabilities.SupportsAttachedWorkspace {
				act = settingsui.SystemPermActionNone
			} else {
				act = settingsui.SystemPermActionNone
			}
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
	snap.Items = items
	snap.PendingCount = pending
	return snap
}

func permissionActionForState(id, state string) string {
	switch id {
	case "local_network":
		return settingsui.SystemPermActionOpenSettings
	case "fskit":
		if state == settingsui.SystemPermStateGranted {
			return settingsui.SystemPermActionOpenSettings
		}
		return settingsui.SystemPermActionGuide
	}
	switch state {
	case settingsui.SystemPermStateNotDetermined:
		return settingsui.SystemPermActionRequest
	case settingsui.SystemPermStateDenied:
		if id == "notifications" {
			return settingsui.SystemPermActionOpenSettings
		}
		return settingsui.SystemPermActionGuide
	case settingsui.SystemPermStateGranted:
		return settingsui.SystemPermActionOpenSettings
	default:
		return settingsui.SystemPermActionNone
	}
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
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		switch permID {
		case "fskit":
			var out kongproto.WSFSOpenSettingsOutput
			_ = h.a.gwMgr().CallServerNode(ctx, target, "wsfs.open_settings", nil, &out)
		case "screen_recording", "accessibility":
			method := "remotehost.guide"
			if action == settingsui.SystemPermActionOpenSettings {
				method = "remotehost.open_settings"
			}
			_ = h.a.gwMgr().CallServerNode(ctx, target, method, map[string]any{"permission": permID}, nil)
		}
		h.a.gwMgr().RefreshServerStatus()
		mygo.RunOnMain(func() {
			h.InvalidateSettingsWindow()
		})
	}()
}

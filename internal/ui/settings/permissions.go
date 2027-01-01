package settings

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

const (
	SystemPermGroupRemote  = "remote"
	SystemPermGroupMedia   = "media"
	SystemPermGroupNotices = "notices"
)

const (
	SystemPermStateGranted       = "granted"
	SystemPermStateNotDetermined = "not_determined"
	SystemPermStateDenied        = "denied"
	SystemPermStateMissing       = "missing"
	SystemPermStateOnDemand      = "on_demand"
	SystemPermStateUnsupported   = "unsupported"
)

const (
	SystemPermActionRequest      = "request"
	SystemPermActionGuide        = "guide"
	SystemPermActionOpenSettings = "open_settings"
	SystemPermActionInstall      = "install"
	// SystemPermActionOnDevice is for what only the person at that device can
	// allow: its Kong Server refuses to start it for another device.
	SystemPermActionOnDevice = "on_device"
	SystemPermActionNone     = "none"
)

// SystemPermissionItem describes one OS permission row displayed on the
// unified System Permissions settings page (for local or a remote Mac).
type SystemPermissionItem struct {
	ID           string
	Group        string
	OS           string
	DetailCode   string
	State        string
	Action       string
	NeedsRestart bool
	Busy         bool
	Err          string
}

// SystemPermissionsSnapshot holds the permission inventory for targetServerID.
type SystemPermissionsSnapshot struct {
	TargetServerID string
	TargetLabel    string
	IsRemote       bool
	PendingCount   int
	Loading        bool
	Items          []SystemPermissionItem
}

func (s *page) generalPermissionsSummaryCard(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	kit.SettingsCardGap()
	kit.SettingsCard(card, func() {
		kit.SettingsDrillRow("general-permissions-row", p, tx.PermTitle(), tx.PermRowDesc(), func() string {
			return permissionsSummary(tx, s.host.SystemPermissionsForTarget(kit.LocalServerID))
		}, func() {
			s.NavigateSubpage("permissions")
			s.host.RefreshSystemPermissionsAsync(s.permissionsTarget())
		})
	})
}

// permissionsTarget is the device whose permissions the page lists.
func (s *Controller) permissionsTarget() string {
	if !s.isNodeScopedPage("general", "permissions") {
		return kit.LocalServerID
	}
	return kit.NormalizeServerID(s.EffectiveSettingsTarget())
}

func (s *page) generalPermissionsSubpage(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	target := kit.LocalServerID
	if s.isNodeScopedPage("general", "permissions") {
		target = kit.NormalizeServerID(s.target)
	}
	snap := live.Memo(func() SystemPermissionsSnapshot { return s.host.SystemPermissionsForTarget(target) })

	ui.Row().Key("perm-subpage-header").Style(style.Width(style.Fill), style.Margin(0, 0, 12, 0), style.Gap(10)).Children(func() {
		ui.Text(func() string { return permissionsSummary(tx, snap()) }).
			Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Muted), style.Grow(1), style.MinWidth(0))
		kit.SettingsButton("perm-refresh-all", p, tx.PermRefreshBtn()).Disabled(func() bool { return snap().Loading }).
			OnClick(func() { s.host.RefreshSystemPermissionsAsync(target) })
	})

	s.permissionGroup(p, card, snap, target, SystemPermGroupRemote, func() string { return tx.PermGroupRemote() }, true)
	ui.Show(func() bool { return !snap().IsRemote }, func() {
		s.permissionGroup(p, card, snap, target, SystemPermGroupMedia, func() string { return permissionMediaHeading(tx, snap()) }, false)
		s.permissionGroup(p, card, snap, target, SystemPermGroupNotices, func() string { return tx.PermGroupNotices() }, false)
	})
}

// permissionsSummary is the one-line state of every permission, or that it is
// still being checked: before the first probe ends there is nothing to count.
func permissionsSummary(tx locales.Messages, snap SystemPermissionsSnapshot) string {
	switch {
	case snap.PendingCount > 0:
		return tx.PermSummaryPendingFmt(strconv.Itoa(snap.PendingCount))
	case snap.Loading && len(snap.Items) == 0:
		return tx.PermSummaryChecking()
	default:
		return tx.PermSummaryAllReady()
	}
}

// permissionMediaHeading names the group by what it holds: a computer asks for
// the microphone only.
func permissionMediaHeading(tx locales.Messages, snap SystemPermissionsSnapshot) string {
	for _, item := range snap.Items {
		if item.ID == "camera" {
			return tx.PermGroupMedia()
		}
	}
	return tx.PermMicTitle()
}

// permissionGroup is a card with the permissions that belong together, while
// there are any.
func (s *page) permissionGroup(p kit.Palette, card style.Color, snap func() SystemPermissionsSnapshot, target, group string, heading func() string, first bool) {
	items := live.Memo(func() (items []SystemPermissionItem) {
		for _, item := range snap().Items {
			if item.Group == group && item.State != SystemPermStateUnsupported {
				items = append(items, item)
			}
		}
		return items
	})
	ui.Show(func() bool { return len(items()) > 0 }, func() {
		live.From(heading, func(heading string) { kit.SettingsHeading(p, heading, first) })
		kit.SettingsCard(card, func() {
			ruled(p, items, func(item SystemPermissionItem) string { return item.ID }, func(id string, item func() SystemPermissionItem) {
				live.From(func() permissionRow {
					now := snap()
					return permissionRow{item(), target, now.TargetLabel, now.IsRemote}
				}, func(r permissionRow) {
					s.permissionRow(p, r)
				})
			})
		})
	})
}

// permissionRow is a permission on target, which is another device or this one.
type permissionRow struct {
	SystemPermissionItem
	target, device string
	remote         bool
}

func (s *page) permissionRow(p kit.Palette, r permissionRow) {
	tx := s.host.Tx()
	title, about := permissionCopy(tx, r.SystemPermissionItem)
	state, ground, color := permissionStatusBadge(p, tx, r.SystemPermissionItem)
	ui.Row().Key("perm-row-"+r.ID).Style(style.MinHeight(kit.Metrics(false).SettingsRowHeight), style.Padding(10, 0), style.Gap(16)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
			ui.Row().Style(style.Gap(8), style.Wrap(true)).Children(func() {
				ui.Text(title).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text))
				ui.Row().Style(style.Padding(2, 7), style.Radius(999), style.Background(ground)).Children(func() {
					ui.Text(state).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightMedium), style.TextColor(color))
				})
			})
			kit.SomeText(about, style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
			kit.SomeText(r.Err, style.FontSize(kit.FontCaption), style.TextColor(p.Danger))
		})
		s.permissionAction(p, r)
	})
}

func (s *page) permissionAction(p kit.Palette, r permissionRow) {
	tx := s.host.Tx()
	// A missing component cannot be enabled or requested; the one thing that
	// helps is installing it, and only where Kong ships the installer.
	if r.Action == "" || r.Action == SystemPermActionNone || r.State == SystemPermStateMissing && r.Action != SystemPermActionInstall {
		return
	}
	device := strings.TrimSpace(r.device)
	if r.Action == SystemPermActionOnDevice {
		if device != "" {
			ui.Text(tx.SettingsTargetLocalMacOnly(device)).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
		}
		return
	}
	label := permissionActionLabel(tx, r)
	if label == "" {
		return
	}
	button := kit.SettingsPrimaryButton[string]
	if r.Action == SystemPermActionOpenSettings {
		button = kit.SettingsButton[string]
	}
	button("perm-act-"+r.target+"-"+r.ID, p, label).Disabled(r.Busy).
		OnClick(func() { s.host.TriggerSystemPermission(r.target, r.ID, r.Action) })
}

func permissionStatusBadge(p kit.Palette, tx locales.Messages, item SystemPermissionItem) (string, style.Color, style.Color) {
	switch item.State {
	case SystemPermStateGranted:
		return tx.PermStatusGranted(), p.SuccessContainer, p.Success
	case SystemPermStateNotDetermined:
		return tx.PermStatusNotDetermined(), p.SurfaceSubtle, p.Muted
	case SystemPermStateMissing:
		return tx.PermStatusMissing(), p.WarningContainer, p.Warning
	case SystemPermStateOnDemand:
		return tx.PermStatusOnDemand(), p.InfoContainer, p.Info
	default:
		return tx.PermStatusDenied(), p.WarningContainer, p.Warning
	}
}

func permissionActionLabel(tx locales.Messages, item permissionRow) string {
	if item.remote && item.ID == "fskit" {
		dev := strings.TrimSpace(item.device)
		switch {
		case item.Action == SystemPermActionInstall && dev != "":
			return tx.DevicePlacementInstallRemoteWinFspFmt(dev)
		case dev != "":
			return tx.DevicePlacementOpenRemoteFSKitFmt(dev)
		default:
			return tx.DevicePlacementOpenFSKitSettings()
		}
	}
	switch item.Action {
	case SystemPermActionInstall:
		return tx.PermActionInstallWinFsp()
	case SystemPermActionRequest:
		return tx.PermActionRequest()
	case SystemPermActionGuide:
		return tx.PermActionGuide()
	case SystemPermActionOpenSettings:
		return tx.PermActionOpenSettings()
	default:
		return ""
	}
}

func permissionCopy(tx locales.Messages, item SystemPermissionItem) (string, string) {
	switch item.ID {
	case "fskit":
		if item.State == SystemPermStateMissing {
			if strings.EqualFold(item.OS, "windows") {
				return tx.PermFSKitTitle(), tx.PermFSKitDescWinMissing()
			}
			if strings.EqualFold(item.OS, "linux") {
				return tx.PermFSKitTitle(), tx.PermFSKitDescLinuxMissing()
			}
			return tx.PermFSKitTitle(), tx.PermFSKitDescMacMissing()
		}
		desc := tx.PermFSKitDescMac()
		if strings.EqualFold(item.OS, "windows") || item.DetailCode == kongproto.AttachedWorkspaceStatusWinFspMissing {
			desc = tx.PermFSKitDescWin()
		} else if strings.EqualFold(item.OS, "linux") || item.DetailCode == kongproto.AttachedWorkspaceStatusFuseUnavailable {
			desc = tx.PermFSKitDescLinux()
		} else if item.State == SystemPermStateDenied {
			// The button opens the sheet that holds the switch, so the text
			// names the switch the user has to turn on there.
			desc = tx.PermFSKitDescMacOff()
		}
		return tx.PermFSKitTitle(), desc
	case "screen_recording":
		desc := tx.PermScreenRecDesc()
		if item.NeedsRestart {
			desc = tx.RemoteHostNeedsRestart()
		}
		return tx.PermScreenRecTitle(), desc
	case "accessibility":
		return tx.PermAccessTitle(), tx.PermAccessDesc()
	case "local_network":
		if strings.EqualFold(item.OS, "darwin") {
			return tx.PermLocalNetTitle(), tx.PermLocalNetDescMac()
		}
		return tx.PermLocalNetTitle(), tx.PermLocalNetDesc()
	case "microphone":
		return tx.PermMicTitle(), tx.PermMicDesc()
	case "camera":
		return tx.PermCamTitle(), tx.PermCamDesc()
	case "notifications":
		return tx.PermNotifTitle(), tx.PermNotifDesc()
	default:
		return item.ID, ""
	}
}

// MountPermissionState maps the mount status a device reports to a permission
// state: a missing component is "missing", a component that exists but is off
// is "denied", and a working mount is "granted".
func MountPermissionState(status string, ready bool) string {
	if ready {
		return SystemPermStateGranted
	}
	switch status {
	case kongproto.AttachedWorkspaceStatusFSKitMissing,
		kongproto.AttachedWorkspaceStatusWinFspMissing,
		kongproto.AttachedWorkspaceStatusFuseUnavailable:
		return SystemPermStateMissing
	default:
		return SystemPermStateDenied
	}
}

// PermissionActionForState picks the button for a permission row from its state and
// the detail code the device reported.
func PermissionActionForState(id, state, detail string) string {
	switch id {
	case "local_network":
		return SystemPermActionOpenSettings
	case "fskit":
		if state == SystemPermStateMissing {
			// Only WinFsp can be installed from Kong, with the installer that
			// ships in the Windows package. A build without the file system
			// extension or a Linux box without FUSE needs a different Kong
			// build or the system's package manager.
			if detail == kongproto.AttachedWorkspaceStatusWinFspMissing {
				return SystemPermActionInstall
			}
			return SystemPermActionNone
		}
		if state == SystemPermStateGranted {
			return SystemPermActionOpenSettings
		}
		return SystemPermActionGuide
	}
	switch state {
	case SystemPermStateNotDetermined:
		return SystemPermActionRequest
	case SystemPermStateDenied:
		if id == "notifications" {
			return SystemPermActionOpenSettings
		}
		return SystemPermActionGuide
	case SystemPermStateGranted:
		return SystemPermActionOpenSettings
	default:
		return SystemPermActionNone
	}
}

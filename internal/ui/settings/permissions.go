package settings

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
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

func (s *Controller) generalPermissionsSummaryCard(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	snap := s.host.SystemPermissionsForTarget(kit.LocalServerID)
	summary := permissionsSummary(tx, snap)
	kit.SettingsCardGap(c)
	kit.SettingsCard(c, card, func() {
		kit.SettingsDrillRow(c, "general-permissions-row", p, tx.PermTitle(), tx.PermRowDesc(), summary, func() {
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

func (s *Controller) generalPermissionsSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	target := s.permissionsTarget()
	snap := s.host.SystemPermissionsForTarget(target)

	// Summary + refresh bar cleanly aligned to SettingsHeadingRow conventions.
	summary := permissionsSummary(tx, snap)
	ui.Row(c.Key("perm-subpage-header")).FillWidth().Margin(0, 0, 12, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, summary).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Muted).Grow(1).MinWidth(0)
		kit.SettingsButton(c, "perm-refresh-all", p, tx.PermRefreshBtn()).
			Disabled(snap.Loading).
			OnClick(func() { s.host.RefreshSystemPermissionsAsync(target) })
	})

	s.renderPermissionGroupCard(c, permissionGroupCardOpts{
		p: p, card: card, tx: tx, target: target, snap: snap,
		group: SystemPermGroupRemote, heading: tx.PermGroupRemote(), first: true,
	})
	if !snap.IsRemote {
		s.renderPermissionGroupCard(c, permissionGroupCardOpts{
			p: p, card: card, tx: tx, target: target, snap: snap,
			group: SystemPermGroupMedia, heading: permissionMediaHeading(tx, snap), first: false,
		})
		s.renderPermissionGroupCard(c, permissionGroupCardOpts{
			p: p, card: card, tx: tx, target: target, snap: snap,
			group: SystemPermGroupNotices, heading: tx.PermGroupNotices(), first: false,
		})
	}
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

type permissionGroupCardOpts struct {
	p       kit.Palette
	card    ui.Color
	tx      locales.Messages
	target  string
	snap    SystemPermissionsSnapshot
	group   string
	heading string
	first   bool
}

func (s *Controller) renderPermissionGroupCard(c *ui.Context, opts permissionGroupCardOpts) {
	var items []SystemPermissionItem
	for _, item := range opts.snap.Items {
		if item.Group == opts.group && item.State != SystemPermStateUnsupported {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		return
	}
	kit.SettingsHeading(c, opts.p, opts.heading, opts.first)
	kit.SettingsCard(c, opts.card, func() {
		for idx, item := range items {
			if idx > 0 {
				kit.SettingsRule(c, opts.p)
			}
			s.renderSystemPermissionRow(c, opts.p, opts.tx, opts.target, opts.snap, item)
		}
	})
}

func (s *Controller) renderSystemPermissionRow(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	target string,
	snap SystemPermissionsSnapshot,
	item SystemPermissionItem,
) {
	title, desc := permissionCopy(tx, item)
	badgeText, badgeBg, badgeFg := permissionStatusBadge(p, tx, item)

	ui.Row(c.Key("perm-row-"+item.ID)).MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(10, 0).Gap(16).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text)
				ui.Row(c).Padding(2, 7).Radius(999).Background(badgeBg).Children(func() {
					ui.Text(c, badgeText).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(badgeFg)
				})
			})
			if desc != "" {
				ui.Text(c, desc).FontSize(kit.FontLabel).TextColor(p.Muted)
			}
			if item.Err != "" {
				ui.Text(c, item.Err).FontSize(kit.FontCaption).TextColor(p.Danger)
			}
		})
		s.renderPermissionActionButton(c, p, tx, target, snap, item)
	})
}

func (s *Controller) renderPermissionActionButton(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	target string,
	snap SystemPermissionsSnapshot,
	item SystemPermissionItem,
) {
	if item.Action == "" || item.Action == SystemPermActionNone {
		return
	}
	// A missing component cannot be enabled or requested; the one thing that
	// helps is installing it, and only where Kong ships the installer.
	if item.State == SystemPermStateMissing && item.Action != SystemPermActionInstall {
		return
	}
	if item.Action == SystemPermActionOnDevice {
		if dev := strings.TrimSpace(snap.TargetLabel); dev != "" {
			ui.Text(c, tx.SettingsTargetLocalMacOnly(dev)).FontSize(kit.FontLabel).TextColor(p.Muted)
		}
		return
	}
	label := permissionActionLabel(tx, snap, item)
	if label == "" {
		return
	}
	key := "perm-act-" + target + "-" + item.ID
	switch item.Action {
	case SystemPermActionRequest, SystemPermActionGuide, SystemPermActionInstall:
		kit.SettingsPrimaryButton(c, key, p, label).
			Disabled(item.Busy).
			OnClick(func() { s.host.TriggerSystemPermission(target, item.ID, item.Action) })
		return
	}
	kit.SettingsButton(c, key, p, label).
		Disabled(item.Busy).
		OnClick(func() { s.host.TriggerSystemPermission(target, item.ID, item.Action) })
}

func permissionStatusBadge(p kit.Palette, tx locales.Messages, item SystemPermissionItem) (string, ui.Color, ui.Color) {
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

func permissionActionLabel(tx locales.Messages, snap SystemPermissionsSnapshot, item SystemPermissionItem) string {
	if snap.IsRemote && item.ID == "fskit" {
		dev := strings.TrimSpace(snap.TargetLabel)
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

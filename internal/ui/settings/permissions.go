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
	SystemPermStateOnDemand      = "on_demand"
	SystemPermStateUnsupported   = "unsupported"
)

const (
	SystemPermActionRequest      = "request"
	SystemPermActionGuide        = "guide"
	SystemPermActionOpenSettings = "open_settings"
	SystemPermActionNone         = "none"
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
	summary := tx.PermSummaryAllReady()
	if snap.PendingCount > 0 {
		summary = tx.PermSummaryPendingFmt(strconv.Itoa(snap.PendingCount))
	}
	kit.SettingsCardGap(c)
	kit.SettingsCard(c, card, func() {
		kit.SettingsDrillRow(c, "general-permissions-row", p, tx.PermTitle(), tx.PermRowDesc(), summary, func() {
			s.NavigateSubpage("permissions")
			s.host.RefreshSystemPermissionsAsync(s.EffectiveSettingsTarget())
		})
	})
}

func (s *Controller) generalPermissionsSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	target := kit.NormalizeServerID(s.EffectiveSettingsTarget())
	snap := s.host.SystemPermissionsForTarget(target)

	// Summary + refresh bar cleanly aligned to SettingsHeadingRow conventions.
	summary := tx.PermSummaryAllReady()
	if snap.PendingCount > 0 {
		summary = tx.PermSummaryPendingFmt(strconv.Itoa(snap.PendingCount))
	}
	ui.Row(c.Key("perm-subpage-header")).FillWidth().Margin(0, 0, 12, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, summary).FontSize(12.5).FontWeight(500).TextColor(p.Muted).Grow(1).MinWidth(0)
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
			group: SystemPermGroupMedia, heading: tx.PermGroupMedia(), first: false,
		})
		s.renderPermissionGroupCard(c, permissionGroupCardOpts{
			p: p, card: card, tx: tx, target: target, snap: snap,
			group: SystemPermGroupNotices, heading: tx.PermGroupNotices(), first: false,
		})
	}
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
				ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(p.Text)
				ui.Row(c).Padding(2, 7).Radius(999).Background(badgeBg).Children(func() {
					ui.Text(c, badgeText).FontSize(11).FontWeight(500).TextColor(badgeFg)
				})
			})
			if desc != "" {
				ui.Text(c, desc).FontSize(11.5).TextColor(p.Muted)
			}
			if item.Err != "" {
				ui.Text(c, item.Err).FontSize(11).TextColor(p.Danger)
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
	label := permissionActionLabel(tx, snap, item)
	if label == "" {
		return
	}
	key := "perm-act-" + target + "-" + item.ID
	if item.Action == SystemPermActionRequest || item.Action == SystemPermActionGuide {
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
	case SystemPermStateOnDemand:
		return tx.PermStatusOnDemand(), p.InfoContainer, p.Info
	default:
		return tx.PermStatusDenied(), p.WarningContainer, p.Warning
	}
}

func permissionActionLabel(tx locales.Messages, snap SystemPermissionsSnapshot, item SystemPermissionItem) string {
	if snap.IsRemote && item.ID == "fskit" {
		if dev := strings.TrimSpace(snap.TargetLabel); dev != "" {
			return tx.DevicePlacementOpenRemoteFSKitFmt(dev)
		}
		return tx.DevicePlacementOpenFSKitSettings()
	}
	switch item.Action {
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
		desc := tx.PermFSKitDescMac()
		if strings.EqualFold(item.OS, "windows") || item.DetailCode == kongproto.AttachedWorkspaceStatusWinFspMissing {
			desc = tx.PermFSKitDescWin()
		} else if strings.EqualFold(item.OS, "linux") || item.DetailCode == kongproto.AttachedWorkspaceStatusFuseUnavailable {
			desc = tx.PermFSKitDescLinux()
		}
		return tx.PermFSKitTitle(), desc
	case "screen_recording":
		desc := tx.PermScreenRecDesc()
		if item.NeedsRestart {
			desc = tx.RemoteDesktopNeedsRestart()
		}
		return tx.PermScreenRecTitle(), desc
	case "accessibility":
		return tx.PermAccessTitle(), tx.PermAccessDesc()
	case "local_network":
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

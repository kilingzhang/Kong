package chat

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	sidebarui "kong/internal/ui/chat/sidebar"
	"kong/internal/ui/kit"
	"kong/locales"
)

// whereChipArgs is the pane whose chip says where its chat works.
type whereChipArgs struct {
	T     *ui.Theme
	P     kit.Palette
	Tones kit.AgentTones
	Tx    locales.Messages
	Blk   *kit.UIBlock
	Pv    *PaneView
	Proj  agentproto.Project
}

// renderWhereChip is the one place a chat says where it works
// (docs/specs/devices.md 3.8): {device} › {project} under the message box,
// the device left out when it is this one, and "· on {device}" when another
// device runs the agent. A new chat's chip opens the project picker and,
// from it, Run on Another Device; an existing chat's chip shows its
// device on hover.
func (a *Controller) renderWhereChip(c *ui.Context, args whereChipArgs) ui.Element {
	t, p, tones, tx, blk, pv, proj := args.T, args.P, args.Tones, args.Tx, args.Blk, args.Pv, args.Proj
	if proj.ID == "" {
		return a.renderWhereChipFolder(c, tones, tx, proj)
	}
	projSID, _ := kit.SplitServerEntityID(proj.ID)
	draft := blk.SessionID == ""
	full := whereChipText(a.whereDeviceName(tx, p, projSID, proj), kit.ProjectDisplayName(tx, proj), a.whereRunner(tx, blk, pv))
	maxLabelW := float32(280)
	if a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompact() {
		maxLabelW = 168
	}

	surf := a.Host.AgentSurfaces(t, p)
	disableMotion := a.Host.AgentMotionDisabled(c)
	open := ui.Local(c.Root(), agentBottomSheetOpenKey{"bottom-project-sheet", &pv.ProjectPickerVal}, func() bool { return false })
	hover := a.whereHover(c, blk.ID)
	b := ui.ButtonBase(c).
		Height(a.composerMetaControlHeight(c)).Padding(0, 4).Radius(6).Gap(3).AlignItems(ui.Center).
		Shrink(1).MinWidth(kit.WorkspaceControlSize(c, 0)).Label(full)
	if draft {
		b.Role(ui.RolePopUpButton).Tooltip(pathfmt.ShortenHome(proj.RootPath))
	}
	switch {
	case b.Pressed():
		b.Background(p.Pressed)
	case *open || pv.DevicePlacement.Open || hover.open:
		b.Background(surf.RowSelected)
	case kit.TouchHover(c, b):
		b.Background(p.Hover)
	}
	kit.ApplyTouchPressScale(c, b, 0.96, disableMotion)
	b.Children(func() {
		kit.AgentFolderIcon.StandardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, full).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(maxLabelW).MinWidth(0)
		if draft {
			kit.WSChevronDownIcon.DrawView(c, 9, tones.Tertiary, 0, true).Shrink(0)
		}
	})
	a.attachWhereChipActions(c, p, tx, b, proj, full)
	if !draft {
		runnerSID := ""
		if sess, ok := a.AgentFindSession(blk.SessionID); ok {
			if server := kit.AgentSessionServerID(sess); server != projSID {
				runnerSID = server
			}
		}
		b.OnClick(func() {
			a.Host.TouchHapticSelection(c)
			if hover.open && !hover.pinned {
				hover.pinned = true
				return
			}
			hover.open = !hover.open
			hover.pinned = hover.open
		})
		a.renderWhereHoverCard(c, b, whereHoverArgs{p: p, tones: tones, tx: tx, blockID: blk.ID, projSID: projSID, runnerSID: runnerSID})
		return b
	}
	b.OnClick(func() {
		a.Host.TouchHapticSelection(c)
		*open = !*open
	})
	var onRunElsewhere func()
	if *open && a.hasOtherDevices() {
		onRunElsewhere = func() { pv.DevicePlacement.Open = true }
	}
	a.Host.SidebarUI().RenderProjectPickerPopover(c, t, p, tones, tx, b, sidebarui.ProjectPickerProps{
		KeyID:          fmt.Sprintf("bottom-proj-sheet-%p", &pv.ProjectPickerVal),
		SheetTitle:     full,
		Selected:       &pv.ProjectPickerVal,
		Open:           open,
		CurrentProjID:  proj.ID,
		AttachFrom:     ui.AnchorTopStart,
		AttachTo:       ui.AnchorBottomStart,
		OnOpenSheet:    func() { a.Host.BlurFocusedInputs(c) },
		OnRunElsewhere: onRunElsewhere,
	})
	a.renderRunElsewherePanel(c, p, tx, blk, pv, projSID, b)
	return b
}

// whereChipText is the chip's words: {device} › {project} · {runner}, each
// part left out when empty.
func whereChipText(device, project, runner string) string {
	text := project
	if device != "" {
		text = device + " › " + text
	}
	if runner != "" {
		text += " · " + runner
	}
	return text
}

// renderWhereChipFolder is the chip of a chat in a folder that is not a
// project yet.
func (a *Controller) renderWhereChipFolder(c *ui.Context, tones kit.AgentTones, tx locales.Messages, proj agentproto.Project) ui.Element {
	dirName := strings.TrimSpace(proj.Name)
	if dirName == "" {
		dirName = strings.TrimSpace(proj.RootPath)
	}
	tip := tx.WorkbenchModeTempDirTag()
	if root := pathfmt.ShortenHome(proj.RootPath); root != "" {
		tip += " · " + root
	}
	b := ui.ButtonBase(c).
		Height(a.composerMetaControlHeight(c)).Padding(0, 4).Radius(6).Gap(3).AlignItems(ui.Center).
		Shrink(1).MinWidth(kit.WorkspaceControlSize(c, 0)).Label(dirName).Tooltip(tip)
	b.Children(func() {
		kit.AgentFolderIcon.StandardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, dirName).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(210).MinWidth(0)
	})
	return b
}

// whereDeviceName is the chip's device: empty for this device, else its
// name. A phone has no projects of its own, so it always names the device.
func (a *Controller) whereDeviceName(tx locales.Messages, p kit.Palette, projSID string, proj agentproto.Project) string {
	if proj.IsCreation() || (projSID == kit.LocalServerID && a.Host.IsDesktopPlatform()) {
		return ""
	}
	return a.deviceName(tx, p, projSID)
}

// deviceName is a device's name by the server ID requests go to.
func (a *Controller) deviceName(tx locales.Messages, p kit.Palette, serverID string) string {
	if sum, ok := a.Host.DeviceSummary(tx, p, serverID); ok && sum.Name != "" {
		return sum.Name
	}
	return kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), a.gwMgr.ServerLabelOrEmpty(serverID))
}

// whereRunner is the chip's "on {device}" when another device than the
// project's runs the agent, empty otherwise.
func (a *Controller) whereRunner(tx locales.Messages, blk *kit.UIBlock, pv *PaneView) string {
	if blk.SessionID != "" {
		sess, ok := a.AgentFindSession(blk.SessionID)
		if !ok {
			return ""
		}
		if devices := a.SessionDevices(tx, sess); devices.Sent() {
			return tx.ChatChipOn(devices.Agent)
		}
		return ""
	}
	if pv.DevicePlacement.Requirements == nil && pv.DevicePlacement.Target() == "" {
		return ""
	}
	return kit.DevicePlacementRunner(tx, &pv.DevicePlacement, a.gwMgr.DeviceNodeCards())
}

// renderRunElsewherePanel is Run on Another Device for a new chat,
// anchored to its chip.
func (a *Controller) renderRunElsewherePanel(c *ui.Context, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, pv *PaneView, projSID string, chip ui.Element) {
	key := "run-elsewhere-" + blk.ID
	if !pv.DevicePlacement.Open && !kit.PhoneSheetShown(c, key) {
		return
	}
	hostLabel := ""
	if projSID != kit.LocalServerID || !a.Host.IsDesktopPlatform() {
		hostLabel = a.deviceName(tx, p, projSID)
	}
	localHostID := ""
	if a.Host.IsDesktopPlatform() {
		localHostID = a.gwMgr.DeviceForServer(gateway.LocalServerID)
	}
	kit.RenderDevicePlacementPanel(c, key, p, tx, &pv.DevicePlacement, chip, kit.DevicePlacementOptions{
		HostLabel: hostLabel, Cards: a.gwMgr.DeviceNodeCards, Disabled: pv.Creating.CreatingSession,
		HideLocalDevice: !a.Host.IsDesktopPlatform(), LocalHostID: localHostID,
		Online: func(hostID string) bool {
			sid := a.gwMgr.ServerIDForDevice(hostID)
			if sum, ok := a.Host.DeviceSummary(tx, p, sid); ok {
				return sum.Online
			}
			conn, ok := a.gwMgr.RemoteConnSnapshot(sid)
			return ok && conn.Connected
		},
		OnSetUp:      func(serverID string) { a.requestMountSetup(tx, &pv.DevicePlacement, serverID) },
		OnCheckAgain: a.checkFileAccess,
		Surface:      a.Host.AgentSurfaces(c.Theme(), p),
	})
}

// attachWhereChipActions is the chip's context menu: show the project's
// folder and copy its path.
func (a *Controller) attachWhereChipActions(c *ui.Context, p kit.Palette, tx locales.Messages, b ui.Element, proj agentproto.Project, title string) {
	projSID, _ := kit.SplitServerEntityID(proj.ID)
	folderServices := c.Services()
	revealIc := kit.FolderIcon
	copyPathIc := kit.CopyIcon
	var items []kit.ActionSheetItem
	if !proj.IsCreation() && a.gwMgr.CanOpenInLocalHostShell(projSID) {
		rootPath := proj.RootPath
		items = append(items, kit.ActionSheetItem{
			Label: tx.FilePreviewRevealInFinder(),
			Icon:  &revealIc,
			Run: func() {
				if a.Host.RuntimeReady() && rootPath != "" {
					go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(rootPath)
				}
			},
		})
	}
	if proj.RootPath != "" {
		rootPath := proj.RootPath
		items = append(items, kit.ActionSheetItem{
			Label: tx.AgentCopyPath(),
			Icon:  &copyPathIc,
			Run:   func() { folderServices.WriteClipboard(rootPath) },
		})
	}
	a.Host.AttachAdaptiveContextMenu(c, p, b, "hdr-proj-actions-"+proj.ID, title, items)
}

const (
	// whereHoverDelay is how long the pointer rests on an existing chat's
	// chip before its device shows.
	whereHoverDelay = 350 * time.Millisecond
	// whereLeaveGrace lets the pointer cross from the chip to the card.
	whereLeaveGrace = 180 * time.Millisecond
)

type whereHoverKey struct{ blockID string }

type whereHoverState struct {
	open bool
	// pinned is a click's open, which moving the pointer away leaves open.
	pinned      bool
	enteredAt   time.Time
	leftAt      time.Time
	cardHovered bool
}

func (a *Controller) whereHover(c *ui.Context, blockID string) *whereHoverState {
	return ui.Local(c.Root(), whereHoverKey{blockID}, func() whereHoverState { return whereHoverState{} })
}

type whereHoverArgs struct {
	p                  kit.Palette
	tones              kit.AgentTones
	tx                 locales.Messages
	blockID            string
	projSID, runnerSID string
}

// trackWhereHover opens the card once the pointer rested on the chip and
// closes it once the pointer left both the chip and the card. It returns
// how long until the next change, zero when none is due.
func trackWhereHover(st *whereHoverState, now time.Time, chipHovered bool) time.Duration {
	if !st.open {
		st.pinned, st.cardHovered = false, false
	}
	if st.pinned {
		st.enteredAt, st.leftAt = time.Time{}, time.Time{}
		return 0
	}
	switch {
	case chipHovered || st.cardHovered:
		st.leftAt = time.Time{}
		if st.open {
			return 0
		}
		if st.enteredAt.IsZero() {
			st.enteredAt = now
		}
		if left := whereHoverDelay - now.Sub(st.enteredAt); left > 0 {
			return left
		}
		st.open = true
	case st.open:
		if st.leftAt.IsZero() {
			st.leftAt = now
		}
		if left := whereLeaveGrace - now.Sub(st.leftAt); left > 0 {
			return left
		}
		st.open, st.enteredAt, st.leftAt = false, time.Time{}, time.Time{}
	default:
		st.enteredAt = time.Time{}
	}
	return 0
}

// renderWhereHoverCard shows an existing chat's device: its status and
// hardware, the device that runs the agent when that is another one, and
// Open Device Page.
func (a *Controller) renderWhereHoverCard(c *ui.Context, chip ui.Element, args whereHoverArgs) {
	p, tones, tx := args.p, args.tones, args.tx
	st := a.whereHover(c, args.blockID)
	if !kit.EffectiveNoHover(c) {
		if wait := trackWhereHover(st, c.Now(), chip.Hovered()); wait > 0 {
			c.After(wait)
		}
	}
	key := "where-hover-" + args.blockID
	if !st.open && !kit.PhoneSheetShown(c, key) {
		return
	}
	summary := func(sid string) (kit.DeviceSummary, bool) {
		if sum, ok := a.Host.DeviceSummary(tx, p, sid); ok {
			return sum, true
		}
		return kit.DeviceSummary{Name: a.deviceName(tx, p, sid)}, false
	}
	project, hasProject := summary(args.projSID)
	kit.PhonePopoverOrSheet(c, chip, kit.PhonePopoverSheetOpts{
		Key: key, Open: &st.open, Title: project.Name, SheetBg: p.SurfaceRaised, BorderCol: p.Border,
	}, func(panel ui.Element, sheet bool) {
		st.cardHovered = panel.Hovered()
		if !sheet {
			panel.Width(288).Padding(12, 12).Radius(12).Gap(10).
				Background(p.SurfaceRaised).Border(1, p.Border).Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.18)).
				AttachTo(chip, ui.AnchorBottomStart, ui.AnchorTopStart).AttachEdgeMargin(6).Margin(0, 0, 6, 0).
				Label(project.Name)
		}
		c.OnWindowShortcut(0, ui.KeyEscape, func() { st.open = false })
		filesRole := ""
		if args.runnerSID != "" {
			filesRole = tx.ChatWhereFiles()
		}
		renderWhereDevice(c, p, tones, project, filesRole)
		if args.runnerSID != "" {
			runner, _ := summary(args.runnerSID)
			ui.Box(c).FillWidth().Height(0.5).Background(p.Border)
			renderWhereDevice(c, p, tones, runner, tx.ChatWhereAgent())
		}
		if hasProject {
			sid := args.projSID
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				kit.SettingsButton(c, key+"-device-page", p, tx.ChatOpenDevicePage()).OnClick(func() {
					st.open = false
					a.Host.OpenDevicePage(sid)
				})
			})
		}
	})
}

// renderWhereDevice is one device of the hover card: what it does for the
// chat when two devices share it, its name, its status, and its hardware.
func renderWhereDevice(c *ui.Context, p kit.Palette, tones kit.AgentTones, d kit.DeviceSummary, role string) {
	ui.Column(c).FillWidth().Gap(3).Children(func() {
		if role != "" {
			ui.Text(c, role).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
		}
		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			kit.SidebarMachineIcon.StandardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, d.Name).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		if d.Status != "" {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(d.Dot).Shrink(0)
				ui.Text(c, d.Status).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
		}
		if d.Hardware != "" {
			ui.Text(c, d.Hardware).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
		}
	})
}

// chatOwnerServerID is the device that holds a chat: its session's, or,
// before the session exists, its pane's.
func chatOwnerServerID(blk *kit.UIBlock, sess agentproto.Session) string {
	ownerSID, _ := kit.SplitServerEntityID(sess.ID)
	if (ownerSID == "" || ownerSID == kit.LocalServerID) && strings.TrimSpace(blk.ServerID) != "" {
		ownerSID = kit.NormalizeServerID(blk.ServerID)
	}
	return ownerSID
}

// hasOtherDevices reports whether a new chat could run on another device
// than its project's: one more of the user's devices has a card here. A
// phone's cards include the computer it goes through, which holds the
// projects, so it needs one more.
func (a *Controller) hasOtherDevices() bool {
	local := a.gwMgr.DeviceForServer(gateway.LocalServerID)
	need := 1
	if !a.Host.IsDesktopPlatform() {
		need, local = 2, ""
	}
	for _, card := range a.gwMgr.DeviceNodeCards() {
		hid := strings.TrimSpace(card.HostID)
		if hid == "" || hid == kit.LocalServerID || (local != "" && strings.EqualFold(hid, local)) {
			continue
		}
		if need--; need == 0 {
			return true
		}
	}
	return false
}

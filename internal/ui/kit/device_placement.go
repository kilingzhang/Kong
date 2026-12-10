package kit

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/locales"
)

type DevicePlacementState struct {
	Requirements        *kongproto.DeviceRequirements
	TargetServerID      string
	WorkspaceAttachMode string
	Open                bool
	NoMatch             bool
	hardwareOpen        bool
	hostID              string
}

func (state *DevicePlacementState) SelectHost(serverID string) {
	serverID = NormalizeServerID(serverID)
	if state.hostID != "" && state.hostID != serverID {
		*state = DevicePlacementState{}
	}
	state.hostID = serverID
}

func ExecutionDeviceServerID(session agentproto.Session) string {
	if serverID := strings.TrimSpace(session.UserSelection.ServerID); serverID != "" && serverID != LocalServerID {
		return serverID
	}
	serverID, _ := SplitServerEntityID(session.ID)
	return serverID
}

func DevicePlacementLabels(cards []kongproto.NodeCard, selected []string) []string {
	labels := slices.Clone(selected)
	for _, card := range cards {
		labels = append(labels, card.Labels...)
	}
	for index := range labels {
		labels[index] = strings.TrimSpace(labels[index])
	}
	slices.Sort(labels)
	labels = slices.Compact(labels)
	return slices.DeleteFunc(labels, func(label string) bool { return label == "" })
}

type DevicePlacementOptions struct {
	HostLabel           string
	Cards               func() []kongproto.NodeCard
	Disabled            bool
	HideLocalDevice     bool
	LocalHostID         string // Real host ID of the machine running this UI; never offered as a remote target.
	OnOpenFSKitSettings func(serverID string)
	OnRefreshDevices    func()
}

func RenderDevicePlacement(c *ui.Context, key string, p Palette, tx locales.Messages, state *DevicePlacementState, options DevicePlacementOptions) {
	disabled := options.Disabled
	localHostID := strings.TrimSpace(options.LocalHostID)
	// A target saved before local cards were filtered must fall back to this device.
	if localHostID != "" && strings.EqualFold(strings.TrimSpace(state.TargetServerID), localHostID) {
		state.TargetServerID = ""
		state.WorkspaceAttachMode = ""
	}
	label := tx.DevicePlacementThisDevice()
	resolved := ""
	if options.Cards != nil {
		lookupHost := state.hostID
		if strings.TrimSpace(state.TargetServerID) != "" {
			lookupHost = state.TargetServerID
		}
		resolved = devicePlacementCardLabel(options.Cards(), lookupHost, options.HostLabel)
		if resolved == "" && strings.TrimSpace(state.TargetServerID) != "" {
			resolved = state.TargetServerID
		}
	}
	if resolved == "" {
		resolved = DisplayHostLabel(options.HostLabel)
	}
	if strings.EqualFold(resolved, tx.DevicesPairedUnnamed()) || strings.EqualFold(resolved, tx.GatewayIngressTitle()) {
		resolved = ""
	}
	if resolved != "" {
		label = resolved
	} else if options.HideLocalDevice {
		label = tx.DevicePlacementAutomatic()
	}
	if state.Requirements != nil {
		label = tx.DevicePlacementAutomatic()
	}
	pillH := max(float32(30), WorkspaceControlSize(c, 28))
	anchor := ui.ButtonBase(c.Key(key+"-open")).Height(pillH).Padding(0, 12).Radius(pillH/2).Gap(6).
		AlignItems(ui.Center).Justify(ui.Center).KeepFocus().
		Background(p.SurfaceSubtle).Border(0.5, p.Border).
		Label(tx.DevicePlacementTitle() + ": " + label).Disabled(disabled)
	if anchor.Pressed() {
		anchor.Background(p.Pressed)
	} else if TouchHover(c, anchor) {
		anchor.Background(p.Hover)
	}
	anchor.Children(func() {
		SidebarMachineIcon.DrawView(c, 13, p.Muted, 0, true).Shrink(0)
		ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(220)
		WSChevronDownIcon.DrawView(c, 10, p.Muted, 0, true).Shrink(0)
	})
	anchor.OnClick(func() {
		PlayTouchHapticSelection(c)
		state.Open = !state.Open
		state.NoMatch = false
	})
	if state.NoMatch && !disabled {
		ui.Text(c.Key(key+"-no-match"), tx.DevicePlacementNoMatch()).FillWidth().FontSize(12).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
	}
	PhonePopoverOrSheet(c, anchor, PhonePopoverSheetOpts{
		Key: key, Open: &state.Open, Title: tx.DevicePlacementTitle(), SheetBg: p.SurfaceRaised, BorderCol: p.Border,
		DragHeaderHeight: 56,
	}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.Width(380).Padding(14, 16).Radius(13).Background(p.SurfaceRaised).Border(1, p.Border).
				AttachTo(anchor, ui.AnchorBottom, ui.AnchorTop).Margin(6, 0, 0, 0)
		}
		ui.Scroll(c.Key(key + "-scroll")).FillWidth().MaxHeight(360).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Gap(10).Children(func() {
				if !sheet {
					ui.Text(c, tx.DevicePlacementTitle()).FontSize(13.5).FontWeight(600).TextColor(p.Text)
				}
				automatic := state.Requirements != nil
				SettingsRow(c, p, tx.DevicePlacementAutomatic(), "", func() {
					SettingsSwitchKeyed(c.Key(key+"-automatic"), &automatic).Label(tx.DevicePlacementAutomatic()).Disabled(disabled).OnChange(func() {
						if automatic {
							state.Requirements = &kongproto.DeviceRequirements{}
						} else {
							state.Requirements = nil
						}
					})
				})
				SettingsRule(c, p)
				if state.Requirements != nil {
					var cards []kongproto.NodeCard
					if options.Cards != nil {
						cards = options.Cards()
					}
					renderDeviceRequirements(c, key, p, tx, state.Requirements, cards, disabled)
					ui.Button(c.Key(key+"-hardware"), tx.DevicePlacementHardware()).Expanded(state.hardwareOpen).Disabled(disabled).OnClick(func() {
						state.hardwareOpen = !state.hardwareOpen
					})
					if state.hardwareOpen {
						renderDeviceHardwareFilters(c, key, p, tx, state.Requirements, cards, disabled)
					}
				} else {
					var cards []kongproto.NodeCard
					if options.Cards != nil {
						cards = options.Cards()
					}
					if len(cards) > 0 {
						targetOpts := []SelectOption{{Value: "", Label: tx.DevicePlacementThisDevice()}}
						var selectedCard *kongproto.NodeCard
						for i := range cards {
							card := cards[i]
							hid := strings.TrimSpace(card.HostID)
							if hid == "" || strings.EqualFold(hid, state.hostID) || (localHostID != "" && strings.EqualFold(hid, localHostID)) {
								continue
							}
							lbl := FirstDisplayHostLabel(card.Label, card.Capabilities.Hostname)
							if lbl == "" {
								lbl = hid
							}
							if !card.Capabilities.SupportsAttachedWorkspace && card.Capabilities.AttachedWorkspaceStatus != "" {
								lbl = lbl + " (" + attachedWorkspaceStatusLabel(tx, card.Capabilities.AttachedWorkspaceStatus) + ")"
							}
							targetOpts = append(targetOpts, SelectOption{Value: hid, Label: lbl})
							if strings.EqualFold(hid, strings.TrimSpace(state.TargetServerID)) {
								selectedCard = &cards[i]
							}
						}
						if len(targetOpts) > 1 {
							curTarget := strings.TrimSpace(state.TargetServerID)
							sel := SettingsSelect(c.Key(key+"-remote-target"), &curTarget, targetOpts).FillWidth().Label(tx.DevicePlacementTitle()).Disabled(disabled)
							if sel.Changed() {
								state.TargetServerID = curTarget
								if curTarget != "" {
									state.WorkspaceAttachMode = kongproto.WorkspaceAttachModeAttach
								} else {
									state.WorkspaceAttachMode = ""
								}
							}
							if state.TargetServerID == "" {
								ui.Text(c, tx.DevicePlacementKeepHost()).FontSize(12).TextColor(p.Muted)
							} else {
								renderAttachedPlacementStatusCard(c, key, p, tx, selectedCard, options)
							}
						} else {
							ui.Text(c, tx.DevicePlacementKeepHost()).FontSize(12).TextColor(p.Muted)
						}
					} else {
						ui.Text(c, tx.DevicePlacementKeepHost()).FontSize(12).TextColor(p.Muted)
					}
				}
				ui.Row(c.Key(key+"-footer")).FillWidth().Justify(ui.End).Margin(2, 0, 0, 0).Children(func() {
					SettingsButton(c, key+"-done", p, tx.DialogOK()).MinWidth(72).OnClick(func() { state.Open = false })
				})
			})
		})
	})
}

func attachedWorkspaceStatusLabel(tx locales.Messages, raw string) string {
	switch strings.TrimSpace(raw) {
	case kongproto.AttachedWorkspaceStatusFSKitDisabled:
		return tx.DevicePlacementStatusFSKitDisabled()
	case kongproto.AttachedWorkspaceStatusFSKitMissing:
		return tx.DevicePlacementStatusFSKitMissing()
	case kongproto.AttachedWorkspaceStatusWinFspMissing:
		return tx.DevicePlacementStatusWinFspMissing()
	case kongproto.AttachedWorkspaceStatusFuseUnavailable:
		return tx.DevicePlacementStatusFuseUnavailable()
	case kongproto.AttachedWorkspaceStatusUnsupportedOS:
		return tx.DevicePlacementStatusRequiresMacOS26()
	default:
		return raw
	}
}

func renderAttachedPlacementStatusCard(c *ui.Context, key string, p Palette, tx locales.Messages, selectedCard *kongproto.NodeCard, options DevicePlacementOptions) {
	ui.Column(c.Key(key+"-attach-info")).FillWidth().Padding(10, 12).Radius(9).Gap(8).
		Background(p.SurfaceSubtle).Border(1, p.Border).Children(func() {
		ui.Text(c, tx.DevicePlacementAttachRemote()).FontSize(12).TextColor(p.Muted)
		if selectedCard == nil {
			return
		}
		if selectedCard.Capabilities.SupportsAttachedWorkspace {
			ui.Row(c.Key(key+"-ready-badge")).FillWidth().Padding(6, 10).Radius(7).
				Background(p.SuccessContainer).Children(func() {
				ui.Text(c, tx.DevicePlacementMountReady()).FontSize(12).FontWeight(500).TextColor(p.Success)
			})
			return
		}
		if selectedCard.Capabilities.AttachedWorkspaceStatus == kongproto.AttachedWorkspaceStatusFSKitDisabled {
			ui.Column(c.Key(key+"-fskit-warn")).FillWidth().Padding(8, 10).Radius(7).Gap(8).
				Background(p.DangerContainer).Border(1, p.Danger.Alpha(0.22)).Children(func() {
				ui.Text(c, tx.DevicePlacementFSKitDisabled()).FontSize(11.5).TextColor(p.Danger)
				if options.OnOpenFSKitSettings != nil || options.OnRefreshDevices != nil {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
						if options.OnOpenFSKitSettings != nil {
							devName := FirstDisplayHostLabel(selectedCard.Label, selectedCard.Capabilities.Hostname)
							openLabel := tx.DevicePlacementOpenFSKitSettings()
							if devName != "" {
								openLabel = tx.DevicePlacementOpenRemoteFSKitFmt(devName)
							}
							sid := strings.TrimSpace(selectedCard.HostID)
							SettingsPrimaryButton(c, key+"-open-fskit", p, openLabel).
								OnClick(func() { options.OnOpenFSKitSettings(sid) })
						}
						if options.OnRefreshDevices != nil {
							SettingsButton(c, key+"-refresh-fskit", p, tx.DevicePlacementRefreshStatus()).
								OnClick(options.OnRefreshDevices)
						}
					})
				}
			})
			return
		}
		if st := selectedCard.Capabilities.AttachedWorkspaceStatus; st != "" {
			ui.Row(c.Key(key+"-unavail-warn")).FillWidth().Padding(7, 10).Radius(7).
				Background(p.DangerContainer).Border(1, p.Danger.Alpha(0.22)).Children(func() {
				ui.Text(c, tx.DevicePlacementMountUnavailableFmt(attachedWorkspaceStatusLabel(tx, st))).FontSize(11.5).TextColor(p.Danger)
			})
		}
	})
}

func devicePlacementCardLabel(cards []kongproto.NodeCard, hostID, rawLabel string) string {
	for _, card := range cards {
		matchesHost := hostID != "" && strings.EqualFold(strings.TrimSpace(card.HostID), strings.TrimSpace(hostID))
		matchesRaw := rawLabel != "" && strings.EqualFold(strings.TrimSpace(card.HostID), strings.TrimSpace(rawLabel))
		if !matchesHost && !matchesRaw {
			continue
		}
		if label := FirstDisplayHostLabel(card.Label, card.Capabilities.Hostname); label != "" {
			return label
		}
	}
	return ""
}

func renderDeviceRequirements(c *ui.Context, key string, p Palette, tx locales.Messages, req *kongproto.DeviceRequirements, cards []kongproto.NodeCard, disabled bool) {
	ui.Text(c, tx.DevicePlacementHint()).FontSize(12).TextColor(p.Muted)
	ui.Text(c, tx.DeviceLabelsTitle()).FontSize(13).TextColor(p.Text)
	labels := DevicePlacementLabels(cards, req.Labels)
	if len(labels) == 0 {
		ui.Text(c, tx.DevicePlacementNoLabels()).FontSize(12).TextColor(p.Muted)
	}
	for _, label := range labels {
		selected := slices.Contains(req.Labels, label)
		SettingsRow(c, p, label, "", func() {
			SettingsSwitchKeyed(c.Key(key+"-label-"+label), &selected).Label(label).Disabled(disabled).OnChange(func() {
				if selected {
					req.Labels = append(req.Labels, label)
				} else {
					req.Labels = slices.DeleteFunc(req.Labels, func(value string) bool { return value == label })
				}
			})
		})
	}
	renderDeviceMemoryMinimum(c, key+"-memory", p, tx.DevicePlacementMinMemory(), tx.DevicePlacementAny(), &req.MinMemoryBytes, disabled)
	renderDeviceMemoryMinimum(c, key+"-available", p, tx.DevicePlacementMinAvailableMemory(), tx.DevicePlacementAny(), &req.MinAvailableMemoryBytes, disabled)
}

func renderDeviceMemoryMinimum(c *ui.Context, key string, p Palette, title, anyLabel string, value *uint64, disabled bool) {
	ui.Text(c, title).FontSize(12).TextColor(p.Text)
	options := []SelectOption{{Value: "0", Label: anyLabel}}
	for _, gib := range []uint64{4, 8, 16, 32, 64, 128} {
		options = append(options, SelectOption{Value: strconv.FormatUint(gib<<30, 10), Label: strconv.FormatUint(gib, 10) + " GiB"})
	}
	selected := strconv.FormatUint(*value, 10)
	if !slices.ContainsFunc(options, func(option SelectOption) bool { return option.Value == selected }) {
		options = append(options, SelectOption{Value: selected, Label: FormatDeviceMemory(*value)})
	}
	SettingsSelect(c.Key(key), &selected, options).FillWidth().Label(title).Disabled(disabled).OnChange(func() {
		*value, _ = strconv.ParseUint(selected, 10, 64)
	})
}

func FormatDeviceMemory(bytes uint64) string {
	return strconv.FormatFloat(float64(bytes)/(1<<30), 'f', -1, 64) + " GiB"
}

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
	Requirements *kongproto.DeviceRequirements
	Open         bool
	NoMatch      bool
	hardwareOpen bool
	hostID       string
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
	HostLabel       string
	Cards           func() []kongproto.NodeCard
	Disabled        bool
	HideLocalDevice bool
}

func RenderDevicePlacement(c *ui.Context, key string, p Palette, tx locales.Messages, state *DevicePlacementState, options DevicePlacementOptions) {
	disabled := options.Disabled
	label := tx.DevicePlacementThisDevice()
	resolved := ""
	if options.Cards != nil {
		resolved = devicePlacementCardLabel(options.Cards(), state.hostID, options.HostLabel)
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
			panel.Width(320).Padding(12).Radius(13).Background(p.SurfaceRaised).Border(1, p.Border)
		}
		ui.Scroll(c.Key(key + "-scroll")).FillWidth().MaxHeight(340).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				ui.Text(c, tx.DevicePlacementTitle()).FontWeight(600).TextColor(p.Text)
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
					ui.Text(c, tx.DevicePlacementKeepHost()).FontSize(12).TextColor(p.Muted)
				}
				ui.Button(c.Key(key+"-done"), tx.DialogOK()).MinHeight(WorkspaceControlSize(c, 28)).OnClick(func() { state.Open = false })
			})
		})
	})
}

func devicePlacementCardLabel(cards []kongproto.NodeCard, hostID, rawLabel string) string {
	for _, card := range cards {
		matchesHost := hostID != "" && strings.EqualFold(strings.TrimSpace(card.HostID), strings.TrimSpace(hostID))
		matchesRaw := rawLabel != "" && strings.EqualFold(strings.TrimSpace(card.HostID), strings.TrimSpace(rawLabel))
		if !matchesHost && !matchesRaw {
			continue
		}
		if label := DisplayHostLabel(card.Label); label != "" {
			return label
		}
		if label := DisplayHostLabel(card.Capabilities.Hostname); label != "" {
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

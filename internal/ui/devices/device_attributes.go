package devices

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type deviceLabelsDraft struct {
	Labels []string
	Input  string
	Dirty  bool
	Saving bool
	Err    string
}

func (d *Controller) deviceNodeCard(view deviceNodeView) *kongproto.NodeCard {
	for _, node := range d.host.MeshNodesSnapshot() {
		if strings.EqualFold(strings.TrimSpace(node.ID), strings.TrimSpace(view.serverID)) ||
			strings.EqualFold(strings.TrimSpace(node.HostID), strings.TrimSpace(view.serverID)) ||
			(view.isIngress && node.IsIngress) {
			if node.NodeCard != nil {
				return node.NodeCard
			}
		}
	}
	if view.status.NodeCard != nil {
		return view.status.NodeCard
	}
	for _, host := range d.host.RemoteHostsSnapshot() {
		if (strings.EqualFold(strings.TrimSpace(host.ID), strings.TrimSpace(view.serverID)) ||
			strings.EqualFold(strings.TrimSpace(host.HostID), strings.TrimSpace(view.serverID))) &&
			host.Card != nil {
			return host.Card
		}
	}
	return nil
}

func (d *Controller) renderDeviceAttributes(c *ui.Context, p kit.Palette, cardColor ui.Color, tx locales.Messages, view deviceNodeView) {
	card := d.deviceNodeCard(view)
	kit.SettingsCardGap(c)
	kit.SettingsCard(c, cardColor, func() {
		if card == nil {
			kit.SettingsRow(c, p, tx.DeviceAttributesTitle(), tx.DeviceAttributesUnavailable(), nil)
			return
		}
		open := ui.Local(c.Root(), "device-attributes-open-"+view.serverID, func() bool { return false })
		kit.SettingsExpandCustomRow(c, "device-attributes-toggle-"+view.serverID, p, tx.DeviceAttributesTitle(), *open, func() { *open = !*open }, func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.DeviceAttributesTitle()).FontSize(13).TextColor(p.Text).SingleLine().Ellipsis("…")
				if summary := deviceAttributeSummary(card); summary != "" {
					ui.Text(c, summary).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
				}
			})
		})
		if *open {
			d.renderDeviceAttributeGrid(c, p, tx, card)
		}
		kit.SettingsRule(c, p)
		d.renderDeviceLabels(c, p, tx, view, card)
	})
}

func deviceAttributeRows(tx locales.Messages, card *kongproto.NodeCard) [][2]string {
	hardware := kongproto.DeviceHardware{}
	if card.Hardware != nil {
		hardware = *card.Hardware
	}
	rows := [][2]string{
		{tx.DeviceAttributeOS(), formatDeviceAttributeOS(kit.FirstNonEmptyString(card.Capabilities.OS, card.Platform))},
		{tx.DeviceAttributeArch(), card.Capabilities.Arch},
		{tx.DeviceAttributeModel(), hardware.Model},
		{tx.DeviceAttributeChip(), hardware.Chip},
		{tx.DeviceAttributeGPU(), hardware.GPU},
	}
	if hardware.CPUCores > 0 {
		rows = append(rows, [2]string{tx.DeviceAttributeCPUCores(), strconv.Itoa(hardware.CPUCores)})
	}
	if hardware.MemoryBytes > 0 {
		rows = append(rows, [2]string{tx.DeviceAttributeMemory(), kit.FormatDeviceMemory(hardware.MemoryBytes)})
	}
	return rows
}

func deviceAttributeSummary(card *kongproto.NodeCard) string {
	identity := card.Capabilities.Arch
	if card.Hardware != nil {
		identity = kit.FirstNonEmptyString(card.Hardware.Chip, card.Hardware.Model, identity)
	}
	parts := []string{identity}
	if card.Hardware != nil && card.Hardware.MemoryBytes > 0 {
		parts = append(parts, kit.FormatDeviceMemory(card.Hardware.MemoryBytes))
	}
	parts = append(parts, formatDeviceAttributeOS(kit.FirstNonEmptyString(card.Capabilities.OS, card.Platform)))
	summary := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			summary = append(summary, part)
		}
	}
	return strings.Join(summary, " · ")
}

func formatDeviceAttributeOS(raw string) string {
	s := strings.TrimSpace(raw)
	switch strings.ToLower(s) {
	case "darwin", "macos":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	case "ios":
		return "iOS"
	default:
		return s
	}
}

func (d *Controller) renderDeviceAttributeGrid(c *ui.Context, p kit.Palette, tx locales.Messages, card *kongproto.NodeCard) {
	rows := deviceAttributeRows(tx, card)
	cols := 2
	labelWidth := float32(100)
	if kit.IsPhoneWorkspace(c) {
		cols = 1
		labelWidth = 104
	}
	ui.Column(c).FillWidth().Padding(0, 10, 8, 10).Children(func() {
		for start := 0; start < len(rows); start += cols {
			if start > 0 {
				kit.SettingsRule(c, p)
			}
			ui.Row(c).FillWidth().MinHeight(30).Gap(16).AlignItems(ui.Center).Children(func() {
				for _, row := range rows[start:min(start+cols, len(rows))] {
					value := row[1]
					if value == "" {
						value = tx.DeviceAttributesUnknown()
					}
					ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, row[0]).Width(labelWidth).Shrink(0).SingleLine().Ellipsis("…").FontSize(12).TextColor(p.Muted)
						ui.Text(c, value).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(13).FontWeight(500).TextColor(p.Text).Selectable()
					})
				}
			})
		}
	})
}

func (d *Controller) renderDeviceLabels(c *ui.Context, p kit.Palette, tx locales.Messages, view deviceNodeView, card *kongproto.NodeCard) {
	draft := ui.Local(c.Root(), "device-labels-"+view.serverID, func() deviceLabelsDraft { return deviceLabelsDraft{} })
	if !draft.Dirty && !draft.Saving && !slices.Equal(draft.Labels, card.Labels) {
		draft.Labels = slices.Clone(card.Labels)
	}
	locked := draft.Saving || !view.connected
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(c.Theme())
	if kit.IsPhoneWorkspace(c) {
		ui.Column(c).FillWidth().Padding(10, 0).Gap(8).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Text(c, tx.DeviceLabelsTitle()).FontSize(13.5).FontWeight(500).TextColor(p.Text)
				ui.Text(c, tx.DeviceLabelsHint()).FontSize(11.5).TextColor(p.Muted)
			})
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				kit.SettingsTextField(c, "device-label-input", &draft.Input, tx.DeviceLabelsNew(), tx.DeviceLabelsNew(), 0).
					Grow(1).MinWidth(0).
					Disabled(locked).
					OnSubmit(func() { addDeviceLabel(draft) })
				renderMobileCompactGhostAction(c, mobileCompactActionOpts{
					key: "device-label-add", p: p, label: tx.DeviceLabelsAdd(),
					accent: true, softFill: true,
					disabled: locked || strings.TrimSpace(draft.Input) == "",
					onClick:  func() { addDeviceLabel(draft) },
				})
			})
			if draft.Dirty {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
					renderMobileCompactGhostAction(c, mobileCompactActionOpts{
						key: "device-label-cancel", p: p, label: tx.DeviceLabelsCancel(),
						disabled: draft.Saving,
						onClick: func() {
							draft.Dirty = false
							draft.Input = ""
							draft.Err = ""
						},
					})
					renderMobileCompactGhostAction(c, mobileCompactActionOpts{
						key: "device-label-save", p: p, label: tx.DeviceLabelsSave(),
						accent: true, softFill: true, disabled: locked,
						onClick: func() { d.saveDeviceLabels(view.serverID, draft) },
					})
				})
			}
		})
	} else {
		kit.SettingsRow(c, p, tx.DeviceLabelsTitle(), tx.DeviceLabelsHint(), func() {
			ui.Column(c).Shrink(0).Gap(8).AlignItems(ui.End).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					kit.SettingsTextField(c, "device-label-input", &draft.Input, tx.DeviceLabelsNew(), tx.DeviceLabelsNew(), 200).
						Disabled(locked).
						OnSubmit(func() { addDeviceLabel(draft) })
					kit.SettingsButton(c, "device-label-add", p, tx.DeviceLabelsAdd()).
						Height(28).
						Disabled(locked || strings.TrimSpace(draft.Input) == "").
						OnClick(func() { addDeviceLabel(draft) })
				})
				if draft.Dirty {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						kit.SettingsButton(c, "device-label-cancel", p, tx.DeviceLabelsCancel()).
							Disabled(draft.Saving).
							OnClick(func() {
								draft.Dirty = false
								draft.Input = ""
								draft.Err = ""
							})
						kit.SettingsPrimaryButton(c, "device-label-save", p, tx.DeviceLabelsSave()).
							Disabled(locked).
							OnClick(func() { d.saveDeviceLabels(view.serverID, draft) })
					})
				}
			})
		})
	}
	if len(draft.Labels) > 0 {
		d.renderDeviceLabelChips(c, p, trackColor, tx, view, draft)
	}
	if draft.Saving {
		ui.Text(c, tx.DeviceLabelsSaving()).FontSize(11.5).TextColor(p.Muted).Padding(0, 0, 8, 0)
	}
	if draft.Err != "" {
		ui.Text(c, draft.Err).FontSize(11.5).TextColor(p.Danger).Selectable().Padding(0, 0, 8, 0)
	}
}

func addDeviceLabel(draft *deviceLabelsDraft) {
	if strings.TrimSpace(draft.Input) == "" {
		return
	}
	draft.Labels = kongproto.NormalizeDeviceLabels(append(draft.Labels, draft.Input))
	draft.Input = ""
	draft.Dirty = true
}

func (d *Controller) renderDeviceLabelChips(c *ui.Context, p kit.Palette, trackColor ui.Color, tx locales.Messages, view deviceNodeView, draft *deviceLabelsDraft) {
	t := c.Theme()
	ui.Row(c.Key("device-label-chips-"+view.serverID)).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Padding(0, 0, 8, 0).Children(func() {
		for _, label := range draft.Labels {
			label := label
			ui.Row(c.Key("device-label-chip-"+label)).Height(24).Radius(6).Padding(0, 4, 0, 8).Gap(4).
				Background(trackColor).Border(1, t.Text.Alpha(.12)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, label).FontSize(12).TextColor(p.Text).SingleLine()
				if draft.Saving || !view.connected {
					return
				}
				remove := ui.ButtonBase(c.Key("device-label-remove-"+label)).Size(16, 16).Radius(4).Center().
					Label(tx.DeviceLabelsRemove()).Tooltip(tx.DeviceLabelsRemove())
				if remove.Hovered() {
					remove.Background(t.Text.Alpha(.10))
				}
				remove.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
				remove.OnClick(func() {
					draft.Labels = slices.DeleteFunc(draft.Labels, func(value string) bool { return value == label })
					draft.Dirty = true
				})
			})
		}
	})
}

func (d *Controller) saveDeviceLabels(serverID string, draft *deviceLabelsDraft) {
	if draft.Saving {
		return
	}
	draft.Saving = true
	draft.Err = ""
	labels := append([]string{}, draft.Labels...)
	go func() {
		ctx := context.Background()
		var card kongproto.NodeCard
		err := d.host.CallServerNode(ctx, serverID, "mesh.device.labels.set", map[string]any{"labels": labels}, &card)
		d.host.RunHubUIUpdate(func() {
			draft.Saving = false
			if err != nil {
				draft.Err = d.host.FormatAppError(err)
			} else {
				d.host.AcceptDeviceNodeCard(serverID, card)
				draft.Labels = slices.Clone(card.Labels)
				draft.Dirty = false
			}
			d.host.InvalidateAllWindows()
		})
	}()
}

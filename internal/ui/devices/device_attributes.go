package devices

import (
	"context"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

func (d *Controller) renderDeviceAttributes(p kit.Palette, cardColor s.Color, tx locales.Messages, view deviceNodeView) {
	card := live.Of(func() *kongproto.NodeCard { return d.deviceNodeCard(view) })
	kit.SettingsCardGap()
	kit.SettingsCard(cardColor, func() {
		live.Show(func() bool { return card() == nil }, func() {
			kit.SettingsRow(p, tx.DeviceAttributesTitle(), tx.DeviceAttributesUnavailable(), nil)
		}, func() {
			open := live.Keep[bool]("device-attributes-open-" + view.serverID)
			kit.SettingsExpandCustomRow("device-attributes-toggle-"+view.serverID, p, tx.DeviceAttributesTitle(), live.Of(func() bool { return *open }), func() { *open = !*open }, func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(tx.DeviceAttributesTitle()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
					live.View(func() {
						if summary := live.Read(func() string { return kit.DeviceHardwareSummary(card()) }); summary != "" {
							ui.Text(summary).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
						}
					})
				})
			})
			live.Show(func() bool { return *open }, func() { d.renderDeviceAttributeGrid(p, tx, card) })
			kit.SettingsRule(p)
			d.renderDeviceLabels(p, tx, view, card)
		})
	})
}

func deviceAttributeRows(tx locales.Messages, card *kongproto.NodeCard) [][2]string {
	hardware := kongproto.DeviceHardware{}
	if card.Hardware != nil {
		hardware = *card.Hardware
	}
	rows := [][2]string{
		{tx.DeviceAttributeOS(), kit.DeviceOSName(kit.FirstNonEmptyString(card.Capabilities.OS, card.Platform))},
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

func (d *Controller) renderDeviceAttributeGrid(p kit.Palette, tx locales.Messages, card func() *kongproto.NodeCard) {
	live.From(func() [][2]string { return deviceAttributeRows(tx, card()) }, func(rows [][2]string) {
		cols := 2
		labelWidth := float32(100)
		if kit.IsPhoneWorkspace() {
			cols = 1
			labelWidth = 104
		}
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, 10, 8, 10)).Children(func() {
			for start := 0; start < len(rows); start += cols {
				if start > 0 {
					kit.SettingsRule(p)
				}
				ui.Row().Style(s.Width(s.Fill), s.MinHeight(30), s.Gap(16), s.Align(s.Center)).Children(func() {
					for _, row := range rows[start:min(start+cols, len(rows))] {
						value := row[1]
						if value == "" {
							value = tx.DeviceAttributesUnknown()
						}
						ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.Text(row[0]).Style(s.Width(labelWidth), s.NoShrink(true), s.SingleLine(true), s.Ellipsis("…"), s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
							ui.Text(value).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text)).Selectable()
						})
					}
				})
			}
		})
	})
}

func (d *Controller) renderDeviceLabels(p kit.Palette, tx locales.Messages, view deviceNodeView, card func() *kongproto.NodeCard) {
	draft := live.Keep[deviceLabelsDraft]("device-labels-" + view.serverID)
	live.Sync(func() {
		if !draft.Dirty && !draft.Saving && !slices.Equal(draft.Labels, card().Labels) {
			draft.Labels = slices.Clone(card().Labels)
		}
	})
	locked := live.Of(func() bool { return draft.Saving || !view.connected() })
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	if kit.IsPhoneWorkspace() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(8)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.Text(tx.DeviceLabelsTitle()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
				ui.Text(tx.DeviceLabelsHint()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				kit.SettingsTextField("device-label-input", live.Field(func() *string { return &draft.Input }), tx.DeviceLabelsNew(), tx.DeviceLabelsNew(), 0).
					OnSubmit(func() { addDeviceLabel(draft) }).
					Style(s.Grow(1), s.MinWidth(0)).
					Disabled(locked)
				renderMobileCompactGhostAction(mobileCompactActionOpts{
					key: "device-label-add", p: p, label: tx.DeviceLabelsAdd(),
					accent: true, softFill: true,
					disabled: live.Of(func() bool { return locked() || strings.TrimSpace(draft.Input) == "" }),
					onClick:  func() { addDeviceLabel(draft) },
				})
			})
			live.Show(func() bool { return draft.Dirty }, func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.End)).Children(func() {
					renderMobileCompactGhostAction(mobileCompactActionOpts{
						key: "device-label-cancel", p: p, label: tx.DeviceLabelsCancel(),
						disabled: live.Of(func() bool { return draft.Saving }),
						onClick: func() {
							draft.Dirty = false
							draft.Input = ""
							draft.Err = ""
						},
					})
					renderMobileCompactGhostAction(mobileCompactActionOpts{
						key: "device-label-save", p: p, label: tx.DeviceLabelsSave(),
						accent: true, softFill: true, disabled: locked,
						onClick: func() { d.saveDeviceLabels(view.serverID, draft) },
					})
				})
			})
		})
	} else {
		kit.SettingsRow(p, tx.DeviceLabelsTitle(), tx.DeviceLabelsHint(), func() {
			ui.Column().Style(s.NoShrink(true), s.Gap(8), s.Align(s.End)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					kit.SettingsTextField("device-label-input", live.Field(func() *string { return &draft.Input }), tx.DeviceLabelsNew(), tx.DeviceLabelsNew(), 200).
						OnSubmit(func() { addDeviceLabel(draft) }).
						Disabled(locked)
					kit.SettingsButton("device-label-add", p, tx.DeviceLabelsAdd()).
						Style(s.Height(28)).
						Disabled(live.Of(func() bool { return locked() || strings.TrimSpace(draft.Input) == "" })).
						OnClick(func() { addDeviceLabel(draft) })
				})
				live.Show(func() bool { return draft.Dirty }, func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						kit.SettingsButton("device-label-cancel", p, tx.DeviceLabelsCancel()).
							Disabled(live.Of(func() bool { return draft.Saving })).
							OnClick(func() {
								draft.Dirty = false
								draft.Input = ""
								draft.Err = ""
							})
						kit.SettingsPrimaryButton("device-label-save", p, tx.DeviceLabelsSave()).
							Disabled(locked).
							OnClick(func() { d.saveDeviceLabels(view.serverID, draft) })
					})
				})
			})
		})
	}
	live.Show(func() bool { return len(draft.Labels) > 0 }, func() {
		d.renderDeviceLabelChips(p, trackColor, tx, view, draft)
	})
	live.Show(func() bool { return draft.Saving }, func() {
		ui.Text(tx.DeviceLabelsSaving()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.Padding(0, 0, 8, 0))
	})
	live.Show(func() bool { return draft.Err != "" }, func() {
		ui.Text(live.Of(func() string { return draft.Err })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Danger), s.Padding(0, 0, 8, 0)).Selectable()
	})
}

func addDeviceLabel(draft *deviceLabelsDraft) {
	if strings.TrimSpace(draft.Input) == "" {
		return
	}
	draft.Labels = kongproto.NormalizeDeviceLabels(append(draft.Labels, draft.Input))
	draft.Input = ""
	draft.Dirty = true
}

func (d *Controller) renderDeviceLabelChips(p kit.Palette, trackColor s.Color, tx locales.Messages, view deviceNodeView, draft *deviceLabelsDraft) {
	ui.Row().Key("device-label-chips-"+view.serverID).Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center), s.Padding(0, 0, 8, 0)).Children(func() {
		live.View(func() {
			for _, label := range live.Read(func() []string { return draft.Labels }) {
				label := label
				ui.Row().Key("device-label-chip-"+label).Style(s.Height(24), s.Radius(6), s.Padding(0, 4, 0, 8), s.Gap(4), s.Background(trackColor), s.BorderWidth(1), s.BorderColor(s.Palette.
					Text.Alpha(.12)), s.Align(s.Center)).Children(func() {
					ui.Text(label).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.SingleLine(true))
					live.Show(func() bool { return !draft.Saving && view.connected() }, func() {
						remove := ui.ButtonBase().Key("device-label-remove-"+label).Style(s.Width(16), s.Height(16), s.Radius(4), s.Align(s.Center), s.Justify(s.Center)).
							Label(tx.DeviceLabelsRemove()).Tooltip(tx.DeviceLabelsRemove())
						remove.Style(s.Hover(s.Background(s.Palette.Text.Alpha(.10))))
						remove.Children(func() { kit.CloseIcon.StandardView(p.Muted) })
						remove.OnClick(func() {
							draft.Labels = slices.DeleteFunc(draft.Labels, func(value string) bool { return value == label })
							draft.Dirty = true
						})
					})
				})
			}
		})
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

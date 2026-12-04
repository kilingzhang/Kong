package devices

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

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
	kit.SettingsHeading(c, p, tx.DeviceAttributesTitle())
	kit.SettingsCard(c, cardColor, func() {
		if card == nil {
			ui.Text(c, tx.DeviceAttributesUnavailable()).FontSize(12).TextColor(p.Muted)
			return
		}
		hardware := kongproto.DeviceHardware{}
		if card.Hardware != nil {
			hardware = *card.Hardware
		}
		rows := [][2]string{
			{tx.DeviceAttributeOS(), kit.FirstNonEmptyString(card.Capabilities.OS, card.Platform)},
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
		for _, row := range rows {
			value := row[1]
			if value == "" {
				value = tx.DeviceAttributesUnknown()
			}
			kit.SettingsRow(c, p, row[0], value, nil)
		}
		kit.SettingsRule(c, p)
		d.renderDeviceLabels(c, p, tx, view, card)
	})
}

func (d *Controller) renderDeviceLabels(c *ui.Context, p kit.Palette, tx locales.Messages, view deviceNodeView, card *kongproto.NodeCard) {
	draft := ui.Local(c.Root(), "device-labels-"+view.serverID, func() deviceLabelsDraft { return deviceLabelsDraft{} })
	if !draft.Dirty && !draft.Saving && !slices.Equal(draft.Labels, card.Labels) {
		draft.Labels = slices.Clone(card.Labels)
	}
	ui.Text(c, tx.DeviceLabelsTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
	ui.Text(c, tx.DeviceLabelsHint()).FontSize(12).TextColor(p.Muted)
	if len(draft.Labels) == 0 {
		ui.Text(c, tx.DeviceLabelsEmpty()).FontSize(12).TextColor(p.Muted)
	}
	for _, label := range draft.Labels {
		kit.SettingsRow(c, p, label, "", func() {
			ui.Button(c.Key("device-label-remove-"+label), tx.DeviceLabelsRemove()).Label(tx.DeviceLabelsRemove() + ": " + label).
				Disabled(draft.Saving || !view.connected).OnClick(func() {
				draft.Labels = slices.DeleteFunc(draft.Labels, func(value string) bool { return value == label })
				draft.Dirty = true
			})
		})
	}
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		kit.SettingsTextField(c, "device-label-input", &draft.Input, tx.DeviceLabelsNew(), tx.DeviceLabelsNew(), 0).FillWidth().Disabled(draft.Saving || !view.connected)
		ui.Row(c).Wrap().Gap(8).Children(func() {
			ui.Button(c.Key("device-label-add"), tx.DeviceLabelsAdd()).Disabled(draft.Saving || !view.connected || strings.TrimSpace(draft.Input) == "").OnClick(func() {
				draft.Labels = kongproto.NormalizeDeviceLabels(append(draft.Labels, draft.Input))
				draft.Input = ""
				draft.Dirty = true
			})
			ui.Button(c.Key("device-label-save"), tx.DeviceLabelsSave()).Disabled(draft.Saving || !view.connected || !draft.Dirty).OnClick(func() {
				d.saveDeviceLabels(view.serverID, draft)
			})
			ui.Button(c.Key("device-label-cancel"), tx.DeviceLabelsCancel()).Disabled(draft.Saving || !draft.Dirty).OnClick(func() {
				draft.Dirty = false
				draft.Input = ""
				draft.Err = ""
			})
		})
	})
	if draft.Saving {
		ui.Text(c, tx.DeviceLabelsSaving()).FontSize(12).TextColor(p.Muted)
	}
	if draft.Err != "" {
		ui.Text(c, draft.Err).FontSize(12).TextColor(p.Danger).Selectable()
	}
}

func (d *Controller) saveDeviceLabels(serverID string, draft *deviceLabelsDraft) {
	if draft.Saving {
		return
	}
	draft.Saving = true
	draft.Err = ""
	labels := append([]string{}, draft.Labels...)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var card kongproto.NodeCard
		_, err := d.host.CallServerNode(ctx, serverID, "mesh.device.labels.set", map[string]any{"labels": labels}, &card)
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

package issues

import (
	"slices"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// moveState is the task being given another home.
type moveState struct {
	open bool
	id   string
	// to is the host ID of the device picked.
	to string
	// numbers are what the task would be called on each device, once it said so.
	numbers map[string]int64
	busy    bool
	err     string
}

// askMove opens the dialog that moves a task to another device, and asks each
// one for the number the task would get.
func (ctl *Controller) askMove(id string) {
	st := &ctl.move
	e, ok := ctl.issues().Get(id)
	if !ok || st.busy {
		return
	}
	numbers := map[string]int64{}
	*st = moveState{open: true, id: id, numbers: numbers}
	for _, dev := range ctl.host.Devices() {
		if dev.Host == e.Home || !dev.Online {
			continue
		}
		if st.to == "" {
			st.to = dev.Host
		}
		ctl.issues().NumberOn(dev.ServerID, id, func(n int64, err error) {
			if err == nil {
				numbers[dev.Host] = n
			}
		})
	}
}

func (d *pen) moveIt(e *agentchat.IssueEntry) {
	ctl, st, tx := d.ctl, &d.ctl.move, d.tx
	if st.to == "" || st.busy {
		return
	}
	st.busy, st.err = true, ""
	ctl.issues().Move(e.ID, st.to, func(moved *agentchat.IssueEntry, err error) {
		st.busy = false
		if err != nil {
			st.err = ctl.host.FormatError(err)
			return
		}
		st.open = false
		ctl.host.QueueToast("success", tx.IssueMoved(ctl.name(moved)), "")
	})
}

// moveDialog is where a task is sent to another device.
func (d *pen) moveDialog(c *ui.Context) {
	p, ctl, tx, st := d.p, d.ctl, d.tx, &d.ctl.move
	e, ok := ctl.issues().Get(st.id)
	if !ok {
		st.open = false
	}
	shut := func() { st.open = false }
	d.dialog(c, "issues-move", &st.open, 480, shut, func(sheet bool, maxH float32) {
		c.OnShortcut(0, ui.KeyEnter, func() { d.moveIt(e) })
		bottom := float32(16)
		ui.Column(c.Key("body")).FillWidth().Padding(18, 18, bottom, 18).Gap(6).Shrink(1).MinHeight(0).Children(func() {
			d.text(c, tx.IssueMoveTitle(ctl.name(e)), kit.FontHeading, kit.WeightStrong, p.Text)
			d.text(c, tx.IssueMoveText(), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).LineHeight(1.55)
			ui.Scroll(c.Key("list")).FillWidth().MaxHeight(max(120, maxH-170)).Margin(8, 0, 0, 0).Children(func() {
				ui.Column(c.Key("col")).FillWidth().Gap(6).Children(func() {
					others := slices.DeleteFunc(slices.Clone(ctl.host.Devices()), func(o Device) bool { return o.Host == e.Home })
					for _, dev := range others {
						d.moveRow(c, dev)
					}
					if len(others) == 0 {
						d.text(c, tx.IssueMoveNowhere(), kit.FontBody, kit.WeightRegular, d.tones.Secondary).Padding(10, 0)
					}
				})
			})
			if st.err != "" {
				d.text(c, st.err, kit.FontLabel, kit.WeightRegular, p.Danger).LineHeight(1.5).Margin(6, 0, 0, 0).Selectable()
			}
		})
		ui.Box(c.Key("line")).FillWidth().Height(0.5).Background(p.Text.Alpha(.10)).Shrink(0)
		foot := ui.Row(c.Key("foot")).FillWidth().Padding(10, 12, 10, 14).Gap(8).AlignItems(ui.Center).Justify(ui.End).Shrink(0)
		if sheet {
			foot.Padding(12, 14, 20, 14)
		}
		foot.Children(func() {
			d.quiet(c, "cancel", tx.IssueCancel()).OnClick(shut)
			label := tx.IssueMove()
			if st.to != "" {
				label = tx.IssueMoveGo(ctl.host.DeviceLabel(st.to))
			}
			d.accent(c, "move", label, "", st.busy, st.to != "").OnClick(func() { d.moveIt(e) })
		})
	})
}

func (d *pen) moveRow(c *ui.Context, dev Device) {
	p, st := d.p, &d.ctl.move
	on := st.to == dev.Host
	row := ui.ButtonBase(c.Key(dev.Host)).FillWidth().Height(44).Padding(0, 12).Radius(10).Gap(10).AlignItems(ui.Center).Shrink(0).
		KeepFocus().Label(dev.Label).AccessSelected(on).Disabled(!dev.Online || st.busy)
	edge := p.Text.Alpha(.3)
	switch {
	case on:
		row.Background(p.Accent.Alpha(.08)).Border(1, p.Accent.Alpha(.5))
		edge = p.Accent
	case kit.TouchHover(c, row):
		row.Background(p.Text.Alpha(.03)).Border(1, p.Text.Alpha(.16))
	default:
		row.Border(1, p.Text.Alpha(.10))
	}
	note := d.tx.IssueDeviceAway()
	if dev.Online {
		if note = ""; st.numbers[dev.Host] > 0 {
			note = d.tx.IssueMoveBecomes(agentproto.TaskName(st.numbers[dev.Host], dev.Label))
		}
	} else {
		row.Opacity(.5)
	}
	row.Children(func() {
		ui.Box(c.Key("radio")).Size(16, 16).Radius(8).Center().Shrink(0).Border(1.5, edge).Children(func() {
			if on {
				ui.Box(c.Key("in")).Size(8, 8).Radius(4).Background(p.Accent)
			}
		})
		computerIcon.DrawView(c, 14, d.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
		d.line(c, dev.Label, kit.FontBody, kit.WeightMedium, p.Text).Shrink(1).MinWidth(0)
		ui.Spacer(c)
		d.line(c, note, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").Shrink(0)
	})
	row.OnClick(func() { st.to = dev.Host })
}

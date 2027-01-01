package issues

import (
	"slices"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

func (d *pen) moveIt() {
	ctl, st, tx := d.ctl, &d.ctl.move, d.tx
	if st.to == "" || st.busy {
		return
	}
	st.busy, st.err = true, ""
	ctl.issues().Move(st.id, st.to, func(moved *agentchat.IssueEntry, err error) {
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
func (d *pen) moveDialog() {
	ctl, tx, st := d.ctl, d.tx, &d.ctl.move
	live.Sync(func() {
		if _, ok := ctl.issues().Get(st.id); !ok {
			st.open = false
		}
	})
	d.dialog("issues-move", 480, &st.open, func(o opened) {
		e, ok := ctl.issues().Get(st.id)
		if !ok {
			return
		}
		home := e.Home
		others := func() []Device {
			return slices.DeleteFunc(slices.Clone(ctl.host.Devices()), func(o Device) bool { return o.Host == home })
		}
		o.panel.OverlayShortcut(0, ui.KeyEnter, d.moveIt)
		ui.Column().Style(wide, s.Padding(18, 18, 16, 18), s.Gap(6), s.Shrink(1), s.MinHeight(0)).Children(func() {
			d.asks(o, tx.IssueMoveTitle(ctl.name(e)), tx.IssueMoveText())
			ui.ScrollView().Style(wide, s.MaxHeight(func() float32 { return max(120, o.room()-170) }), s.MarginTop(8)).Children(func() {
				ui.Column().Style(wide, s.Gap(6)).Children(func() {
					live.Each(others, func(dev Device) string { return dev.Host }, func(_ string, now func() Device) { d.moveRow(live.Read(now)) })
					live.Show(func() bool { return len(others()) == 0 }, func() {
						d.text(tx.IssueMoveNowhere(), kit.FontBody, kit.WeightRegular, d.tones.Secondary).Style(s.Padding(10, 0))
					})
				})
			})
			d.fault(func() string { return st.err }, s.MarginTop(6))
		})
		d.foot(o, 14, func() {
			d.quiet("cancel", tx.IssueCancel()).OnClick(func() { st.open = false })
			live.From(func() string {
				if st.to == "" {
					return tx.IssueMove()
				}
				return tx.IssueMoveGo(ctl.host.DeviceLabel(st.to))
			}, func(label string) {
				d.accent("move", label, "", func() bool { return st.busy }, func() bool { return st.to != "" }).OnClick(d.moveIt)
			})
		})
	})
}

func (d *pen) moveRow(dev Device) {
	p, st := d.p, &d.ctl.move
	on := live.Of(func() bool { return st.to == dev.Host })
	row := ui.ButtonBase().Key(dev.Host).Style(wide, s.Height(44), s.Padding(0, 12), s.Radius(10), s.Gap(10), middle, stays, s.BorderWidth(1), s.BorderColor(p.Text.Alpha(.10)),
		kit.Hovered(s.Background(p.Text.Alpha(.03)), s.BorderColor(p.Text.Alpha(.16))), kit.Holds(on, s.Background(p.Accent.Alpha(.08)), s.BorderColor(p.Accent.Alpha(.5)))).
		KeepFocus().Label(dev.Label).AccessSelected(on).Disabled(live.Of(func() bool { return !dev.Online || st.busy }))
	if !dev.Online {
		row.Style(s.Disabled(s.Opacity(.25)))
	}
	row.Children(func() {
		ui.Box().Style(square(16), s.Radius(8), s.BorderWidth(1.5), s.BorderColor(p.Text.Alpha(.3)), s.When(on, s.BorderColor(p.Accent))).Children(func() {
			ui.Show(on, func() { kit.RenderStatusDot(8, p.Accent) })
		})
		computerIcon.DrawView(14, d.tones.Secondary, sfsymbols.Medium, true).Style(stays)
		d.line(dev.Label, kit.FontBody, kit.WeightMedium, p.Text).Style(gives)
		ui.Spacer()
		d.line(live.Of(func() string {
			switch {
			case !dev.Online:
				return d.tx.IssueDeviceAway()
			case st.numbers[dev.Host] > 0:
				return d.tx.IssueMoveBecomes(agentproto.TaskName(st.numbers[dev.Host], dev.Label))
			}
			return ""
		}), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(digits, stays)
	})
	row.OnClick(func() { st.to = dev.Host })
}

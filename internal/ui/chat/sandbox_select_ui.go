package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// SandboxSelect is a button that picks what an agent may do.
type SandboxSelect struct {
	Key string
	// Server runs Engine in the folder Cwd, which is empty where that says
	// nothing on the computer.
	Server, Engine, Cwd func() string
	// Mode is what it may do now.
	Mode func() string
	// IconOnly leaves the name of the mode out. Labeled keeps it on a narrow
	// screen, for a form that has room for it.
	IconOnly, Labeled bool
	Pick              func(mode string)
}

// sandboxPicker is a SandboxSelect as it is drawn.
type sandboxPicker struct {
	look
	SandboxSelect
	mode    func() string
	choices func() []sandboxChoice
}

// RenderSandboxSelect is the button o. Nobody picks RuntimeModeReviewed, which
// Kong runs the turns of a Bot with on a computer it may not use by itself: a
// caller shows no button for it.
func (a *Controller) RenderSandboxSelect(o SandboxSelect) ui.Element {
	d := sandboxPicker{look: a.lookHere(), SandboxSelect: o, mode: live.Of(func() string { return agentproto.NormalizeRuntimeMode(o.Mode()) })}
	d.choices = live.Memo(func() []sandboxChoice { return d.sandboxChoices(d.Tx, o.Server(), o.Engine(), o.Cwd(), o.Mode()) })
	if kit.IsPhoneWorkspace() {
		return d.onPhone()
	}
	return d.onComputer()
}

// asks looks for what the computer allows.
func (d sandboxPicker) asks() { d.ensureRuntimeModeLimitsAsync(d.Server(), d.Engine(), d.Cwd()) }

// button is the look of the button, which has no words where there is no room.
func (d sandboxPicker) button(btn ui.Element) {
	small := live.Of(func() bool {
		vp := d.Host.Viewport()
		return d.IconOnly || !d.Labeled && vp.DockedComposer && vp.IsCompact() && vp.UsableW < 460
	})
	label := live.Of(func() string { return sandboxModeLabel(d.Tx, d.choices(), d.mode()) })
	btn.Key(d.Key).Label(label).Style(s.Height(live.Of(d.composerMetaControlHeight)), s.Radius(6), s.Align(s.Center), s.NoShrink(true),
		s.PaddingX(live.Of(func() float32 { return kit.MapBoolFloat(small(), 5, 7) })), s.Gap(live.Of(func() float32 { return kit.MapBoolFloat(small(), 3, 5) })))
	if d.IconOnly {
		btn.Tooltip(label)
	}
	btn.Children(func() {
		live.From(d.mode, func(mode string) { d.sign(mode, d.Tones.Secondary) })
		live.Show(func() bool { return !small() }, func() {
			ui.Text(label).Style(s.FontSize(kit.FontLabel), s.TextColor(d.Tones.Secondary), s.SingleLine(true))
		})
	})
}

// sign is the icon of mode, which warns of full access.
func (d sandboxPicker) sign(mode string, color s.Color) {
	if mode == agentproto.RuntimeModeFullAccess {
		color = d.P.Warning
	}
	agentSandboxIcon(mode).StandardView(color).Style(s.NoShrink(true))
}

func (d sandboxPicker) onComputer() ui.Element {
	surf, picked := d.surf(), ui.NewSignal(ui.Untrack(d.mode))
	ui.Watch(d.mode, func(mode, _ string) { picked.Set(mode) })
	sel := ui.SelectBaseOpen(picked, kit.KeptOpen("sandbox-"+d.Key))
	sel.Trigger.Style(kit.Hovered(s.Background(surf.RowHover)), s.Pressed(s.Background(d.P.Pressed)))
	d.button(sel.Trigger)
	sel.Trigger.OnChange(func() {
		if mode := picked.Peek(); mode != d.mode() {
			d.Pick(mode)
		}
	})
	sel.Popup(func(panel ui.Element) {
		d.asks()
		panel.Style(s.Padding(4), s.Radius(8), s.MinWidth(172), s.MaxWidth(280), s.Background(surf.PopoverBg), s.BorderWidth(1), s.BorderColor(surf.PopoverBorder),
			s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: s.RGBA(0, 0, 0, .22)}))
		kit.ApplyAttachedPopoverMotion(panel)
		live.Each(d.choices, func(choice sandboxChoice) string { return choice.Mode }, func(mode string, choice func() sandboxChoice) {
			live.From(choice, func(choice sandboxChoice) { d.item(sel.Item(mode), choice) })
		})
	}, ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 4})
	return sel.Trigger
}

// item is a line of the menu on a computer.
func (d sandboxPicker) item(line ui.Element, choice sandboxChoice) {
	line.Label(choice.Label).Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(4, 10), s.Radius(5), s.Height(kit.WorkspaceControlSize(26)))
	if choice.Off {
		line.Disabled(true).Style(s.Disabled(s.Opacity(.5)))
		if choice.Reason != "" {
			line.Tooltip(d.Tx.AgentSandboxModeRestricted(choice.Reason)).Style(s.Height(s.Auto), s.MinHeight(kit.WorkspaceControlSize(38)))
		}
	} else {
		line.Style(s.Focused(s.Background(d.surf().RowSelected)))
	}
	line.Children(func() {
		d.sign(choice.Mode, d.Tones.Secondary)
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(choice.Label).Style(s.FontSize(kit.FontLabel), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
			if choice.Reason != "" {
				ui.Text(d.Tx.AgentSandboxModeRestricted(choice.Reason)).Style(s.FontSize(kit.FontCaption), s.TextColor(d.Tones.Tertiary),
					s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(210), s.MinWidth(0))
			}
		})
		ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			live.Show(func() bool { return d.mode() == choice.Mode }, func() { kit.CheckIcon.StandardView(d.P.Accent) })
		})
	})
}

func (d sandboxPicker) onPhone() ui.Element {
	surf, sheet := d.surf(), "sandbox-sheet-"+d.Key
	open := kit.SheetOpen(sheet)
	btn := ui.ButtonBase().Role(ui.RolePopUpButton).Style(s.When(open.Get, s.Background(surf.RowSelected)), s.Pressed(s.Background(d.P.Pressed)))
	d.button(btn)
	kit.ApplyTouchPressScale(btn, .95, kit.MotionContextDisabled())
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection()
		open.Set(!open.Peek())
	})
	kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{
		Key: sheet, Open: open, Title: sandboxModeLabel(d.Tx, ui.Untrack(d.choices), ui.Untrack(d.mode)),
		SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, OnOpenSheet: d.Host.BlurFocusedInputs,
	}, func(ui.Element, bool) {
		d.asks()
		ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(4, 0, 8, 0)).Children(func() {
			live.Each(d.choices, func(choice sandboxChoice) string { return choice.Mode }, func(_ string, choice func() sandboxChoice) {
				live.From(choice, func(choice sandboxChoice) { d.row(choice, func() { open.Set(false) }) })
			})
		})
	})
	return btn
}

// row is a line of the sheet on a phone.
func (d sandboxPicker) row(choice sandboxChoice, shut func()) {
	is := live.Of(func() bool { return d.mode() == choice.Mode })
	row := ui.ButtonBase().Key("sandbox-opt-"+choice.Mode).Label(choice.Label).AccessSelected(is).Disabled(choice.Off).
		Style(s.Width(s.Fill), s.MinHeight(46), s.Padding(6, 14), s.Radius(10), s.Gap(10), s.Align(s.Center), s.Justify(s.Start), s.Disabled(s.Opacity(.5)))
	if !choice.Off {
		row.Style(s.When(is, s.Background(d.surf().RowSelected)), s.Pressed(s.Background(d.P.Pressed)))
		kit.ApplyTouchPressScale(row, .98, kit.MotionContextDisabled())
	}
	row.Children(func() {
		live.From(is, func(is bool) {
			color := d.Tones.Secondary
			if is {
				color = d.P.Accent
			}
			d.sign(choice.Mode, color)
		})
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(choice.Label).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightMedium), s.TextColor(d.P.Text), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
			if choice.Reason != "" {
				ui.Text(d.Tx.AgentSandboxModeRestricted(choice.Reason)).Style(s.FontSize(kit.FontLabel), s.TextColor(d.Tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
			}
		})
		live.Show(is, func() { kit.CheckIcon.StandardView(d.P.Accent).Style(s.NoShrink(true)) })
	})
	row.OnClick(func() {
		kit.PlayTouchHapticSelection()
		d.Pick(choice.Mode)
		shut()
	})
}

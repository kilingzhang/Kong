package usage

import (
	"cmp"
	"context"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// magpieAddressForm is the dialog that says where a device's Magpie is, for
// one that Kong does not find by itself.
type magpieAddressForm struct {
	open         bool
	host         string // the device whose fields are shown
	address, key string // as typed
	saving       bool
	err          string
}

// magpieShortAddress leaves out what every address starts with.
func magpieShortAddress(endpoint string) string { return strings.TrimPrefix(endpoint, "http://") }

// magpieReason says why a Magpie gives no numbers.
func magpieReason(tx locales.Messages, usage kongproto.MagpieUsage) string {
	at := magpieShortAddress(usage.Endpoint)
	switch {
	case usage.Problem != "":
		return usage.Problem
	case usage.State == kongproto.MagpieMissing:
		return tx.UsageMagpieNotFound()
	case usage.State == kongproto.MagpieOther:
		return tx.UsageMagpieOther(at)
	case usage.State == kongproto.MagpieLocked && usage.HasKey:
		return tx.UsageMagpieWrongKey()
	case usage.State == kongproto.MagpieLocked:
		return tx.UsageMagpieNeedsKey()
	case usage.Chosen:
		return tx.UsageMagpieSilent(at)
	}
	return tx.UsageMagpieStopped()
}

// magpieSetAddress is the address the user gave a device's Magpie, if any.
func (u *Controller) magpieSetAddress(sid string) string {
	if about := u.Magpie.newest[sid].usage; about.Chosen {
		return about.Endpoint
	}
	return ""
}

// magpieSettable reports whether a device can be told where its Magpie is: it
// is there, and its Kong knows about Magpies.
func (u *Controller) magpieSettable(sid string) bool {
	conn, _, _ := u.host.HostReady(sid)
	return conn && u.Magpie.newest[sid].usage.State != ""
}

// openMagpieAddress opens the dialog at a device; without one, at the only one
// there is to choose.
func (u *Controller) openMagpieAddress(sid string) {
	if ids := u.host.AllHostIDs(); sid == "" && len(ids) == 1 {
		sid = ids[0]
	}
	if u.Magpie.address.saving {
		u.Magpie.address.open = true // closed too early to see what came of it
		return
	}
	u.showMagpieAddressOf(sid)
	u.fetchMagpie(false)
}

func (u *Controller) showMagpieAddressOf(sid string) {
	u.Magpie.address = magpieAddressForm{open: true, host: sid, address: u.magpieSetAddress(sid)}
	u.host.InvalidateAllWindows()
}

// closeMagpieAddress reports whether the dialog was open.
func (u *Controller) closeMagpieAddress() bool {
	open := &u.Magpie.address.open
	if !*open {
		return false
	}
	*open = false
	u.host.InvalidateAllWindows()
	return true
}

// saveMagpieAddress tells the device where its Magpie is, or to look for it
// when address is empty, and asks right away what is there. Without a key, one
// that the device has for the same address stays.
func (u *Controller) saveMagpieAddress(address string, key *string) {
	form := &u.Magpie.address
	if form.saving {
		return
	}
	endpoint, err := kongproto.NormalizeMagpieEndpoint(address)
	if err != nil {
		form.err = u.host.Msg().UsageMagpieAddressWrong(kongproto.MagpieDefaultEndpoint)
		return
	}
	patch := kongproto.UsageSettingsPatch{MagpieEndpoint: &endpoint, MagpieKey: key}
	form.saving, form.err = true, ""
	sid, question := form.host, u.magpieQuestion()
	u.host.RunRPC(func() {
		var settings kongproto.UsageSettings
		var usage kongproto.MagpieUsage
		ctx := context.Background()
		err := u.host.CallUsageRPC(ctx, sid, "usage.settings.update", patch, &settings)
		saved := err == nil
		if saved {
			err = u.host.CallUsageRPC(ctx, sid, "usage.magpie", question, &usage)
		}
		u.host.PublishUI(func() { u.magpieAddressSaved(magpieAsk{question, sid}, saved, usage, err) })
	})
	u.host.InvalidateAllWindows()
}

func (u *Controller) magpieAddressSaved(ask magpieAsk, saved bool, usage kongproto.MagpieUsage, err error) {
	sid, form := ask.host, &u.Magpie.address
	if !form.saving || form.host != sid {
		return // the devices were switched meanwhile
	}
	form.saving = false
	defer u.host.InvalidateAllWindows()
	if err != nil {
		form.err = u.host.FormatAppError(u.host.Msg(), err)
	}
	if !saved {
		return
	}
	form.key = ""
	u.forgetMagpieAnswers(sid)
	u.keepMagpieAnswer(u.Magpie.gen, ask, usage, err)
	u.fetchMagpie(false)
	u.requestLimits(sid, false) // with the accounts of that Magpie
	if err != nil {
		return
	}
	form.address = u.magpieSetAddress(sid)
	if usage.State != kongproto.MagpieRunning || !u.closeMagpieAddress() {
		return
	}
	// It is there: show what went through it.
	if u.HostData.SelectedHosts != nil {
		u.HostData.SelectedHosts[sid] = true
	}
	u.selectUsageMetric("magpie")
}

// forgetMagpieAnswers drops the numbers of the Magpie a device had before, and
// everything still on its way: all devices are to be asked again. How the
// device was stays known until it answers.
func (u *Controller) forgetMagpieAnswers(sid string) {
	m := &u.Magpie
	m.gen++
	clear(m.waiting)
	for _, answers := range m.answers {
		delete(answers, sid)
	}
}

func (u *Controller) renderMagpieAddressDialog(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) {
	form := &u.Magpie.address
	if !form.open {
		return
	}
	popBg, popBorder := u.host.PopoverSurface(t, p)
	ui.DialogBase(c.Key("usage-magpie-address"), &form.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		sheet, bodyMaxH := u.host.ConfigureAdaptiveDialog(c, backdrop, panel, 460)
		panel.Clip().Background(popBg).Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.35))
		u.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: popBorder, DesktopRadius: 13})
		if u.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: "usage-magpie-address", Sheet: sheet, Open: &form.open, BaseAlpha: 0.45, BorderColor: popBorder,
		}) {
			return
		}
		closeSize := u.host.TouchControlSize(c, 28)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() { form.open = false })
			// The lines light up under the pointer, a little wider than their text.
			ui.Column(c).FillWidth().Padding(18, 20-magpieRowInset, 14, 20-magpieRowInset).Gap(10).Children(func() {
				ui.Row(c).FillWidth().Padding(0, magpieRowInset).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, tx.UsageMagpieAddress()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1).MinWidth(0)
					closeBtn := ui.ButtonBase(c.Key("usage-magpie-address-close")).Size(closeSize, closeSize).Radius(7).Center().
						Label(tx.UsageClose())
					if kit.TouchHover(c, closeBtn) {
						closeBtn.Background(p.Hover)
					}
					closeBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
					closeBtn.OnClick(func() { form.open = false })
				})
				ui.Text(c, tx.UsageMagpieAddressHint()).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted).Padding(0, magpieRowInset)
				ui.Scroll(c.Key("usage-magpie-address-scroll")).FillWidth().MaxHeight(bodyMaxH).Shrink(1).Children(func() {
					ids := u.host.AllHostIDs()
					if len(ids) == 1 {
						u.renderMagpieAddressFields(c, p, tx, ids[0])
						return
					}
					ui.Column(c).FillWidth().Children(func() {
						for i, sid := range ids {
							u.renderMagpieAddressDevice(c, p, tx, sid, i > 0)
						}
					})
				})
			})
		})
	})
}

// renderMagpieAddressDevice is the line of a device, and its fields below it
// once it was clicked.
func (u *Controller) renderMagpieAddressDevice(c *ui.Context, p kit.Palette, tx locales.Messages, sid string, line bool) {
	form := &u.Magpie.address
	settable, shown := u.magpieSettable(sid), form.host == sid
	name := u.host.ServerLabel(sid)
	about, answered := u.Magpie.newest[sid]
	state, running := u.magpieStateOf(tx, sid, about, answered)
	if running {
		state = magpieShortAddress(about.usage.Endpoint)
	}
	if line {
		ui.Box(c).Height(1).Margin(0, magpieRowInset).Shrink(0).Background(p.Border)
	}
	row := ui.ButtonBase(c.Key("usage-magpie-address-"+sid)).FillWidth().Height(u.host.TouchControlSize(c, 40)).Margin(2, 0).
		Padding(0, magpieRowInset).Radius(6).Gap(10).AlignItems(ui.Center).Label(name + " " + state).Disabled(!settable || form.saving)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if settable && kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	row.Children(func() {
		label := ui.Text(c, name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).MaxWidth(220)
		if !settable {
			label.TextColor(p.Muted)
		}
		note := ui.Text(c, state).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").TextAlign(ui.End).Grow(1).Shrink(1).MinWidth(0)
		if shown {
			note.Opacity(0) // it stands with the fields
		} else if settable && !running && about.usage.Chosen {
			note.TextColor(p.Warning)
		}
		if !settable {
			ui.Box(c).Width(11).Shrink(0) // in line with the arrows
			return
		}
		turn := float32(0)
		if shown {
			turn = 90
		}
		if u.host.MotionDisabled(c) {
			turn = row.Jump("turn", turn)
		} else {
			turn = row.AnimateTo("turn", turn, kit.MotionDisclosureAnimForMode(u.host.MotionMode()))
		}
		kit.RenderAgentTraceChevron(c, turn, p.Tertiary)
	})
	row.OnClick(func() {
		u.host.TouchHapticSelection(c)
		if shown {
			sid = ""
		}
		u.showMagpieAddressOf(sid)
	})
	var fields func()
	if shown && settable {
		fields = func() { u.renderMagpieAddressFields(c, p, tx, sid) }
	}
	kit.Reveal(c, "usage-magpie-fields-"+sid, u.host.MotionDisabled(c), fields)
}

func (u *Controller) renderMagpieAddressFields(c *ui.Context, p kit.Palette, tx locales.Messages, sid string) {
	form := &u.Magpie.address
	about, answered := u.Magpie.newest[sid]
	settable := u.magpieSettable(sid)
	save := func() {
		var key *string
		if typed := strings.TrimSpace(form.key); typed != "" {
			key = &typed
		}
		u.saveMagpieAddress(form.address, key)
	}
	changed := func() { form.err = "" }
	field := func(label string, value *string, hint string) ui.Element {
		var in ui.Element
		ui.Column(c).FillWidth().MinWidth(0).Gap(6).Children(func() {
			ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text)
			in = kit.SettingsTextField(c, "usage-magpie-"+label, value, label, hint, 0).FillWidth().OnChange(changed).OnSubmit(save).Disabled(!settable)
		})
		return in
	}
	ui.Column(c.Key("usage-magpie-address-fields")).FillWidth().MinWidth(0).Padding(4, magpieRowInset, 10, magpieRowInset).Gap(12).Children(func() {
		found := kongproto.MagpieDefaultEndpoint
		if !about.usage.Chosen {
			found = cmp.Or(about.usage.Endpoint, found)
		}
		address := field(tx.UsageMagpieAddressField(), &form.address, tx.UsageMagpieAddressAuto(magpieShortAddress(found)))
		if !u.host.UsesTouchUI(c) {
			address.AutoFocus()
		}
		hint := tx.UsageMagpieKeyHint()
		if about.usage.HasKey {
			hint = tx.UsageMagpieKeyKept()
		}
		field(tx.UsageMagpieKey(), &form.key, hint).Password()

		text, color, dot := form.err, p.Danger, p.Danger
		if text == "" {
			state, running := u.magpieStateOf(tx, sid, about, answered)
			text, color, dot = state, p.Muted, p.Tertiary
			switch {
			case form.saving:
				text = tx.UsageMagpieLooking()
			case running:
				text, dot = state+" · "+magpieShortAddress(about.usage.Endpoint), p.Success
			case settable && about.usage.State != kongproto.MagpieMissing:
				dot = p.Warning
			}
		}
		ui.Row(c.Key("usage-magpie-address-state")).FillWidth().MinWidth(0).Gap(8).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Margin(6, 0, 0, 0).Shrink(0).Background(dot)
			ui.Text(c, text).FontSize(kit.FontLabel).LineHeight(1.45).TextColor(color).Grow(1).Shrink(1).MinWidth(0)
		})
		ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
			if about.usage.Chosen || about.usage.HasKey {
				kit.SettingsButton(c, "usage-magpie-automatic", p, tx.UsageMagpieAutomatic()).Disabled(form.saving).OnClick(func() {
					none := ""
					u.saveMagpieAddress("", &none)
				})
			}
			kit.SettingsPrimaryButton(c, "usage-magpie-save", p, tx.UsagePriceSave()).Disabled(form.saving || !settable).OnClick(save)
		})
	})
}

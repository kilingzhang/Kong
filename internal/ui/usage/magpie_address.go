package usage

import (
	"cmp"
	"context"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
		form.err = u.host.Tx().UsageMagpieAddressWrong(kongproto.MagpieDefaultEndpoint)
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
		form.err = u.host.FormatAppError(u.host.Tx(), err)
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

func (pg page) magpieAddressDialog() {
	u, p, tx := pg.Controller, pg.p, pg.tx
	inset := s.Padding(0, magpieRowInset)
	pg.dialog(dialog{
		key: "usage-magpie-address", title: tx.UsageMagpieAddress(), width: 460, open: &u.Magpie.address.open,
		// The lines light up under the pointer, a little wider than their text.
		look: s.Of(s.Padding(18, 20-magpieRowInset, 14, 20-magpieRowInset), s.Gap(10)),
	}, func(dl dialog) {
		ui.Box().Style(s.Width(s.Fill), inset, s.NoShrink(true)).Children(func() { dl.head(pg, dl.heading) })
		ui.Text(tx.UsageMagpieAddressHint()).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(p.Muted), inset)
		ui.ScrollView().Key("usage-magpie-address-scroll").Style(s.Width(s.Fill), s.MaxHeight(dl.Height), s.Shrink(1)).Children(func() {
			live.From(u.host.AllHostIDs, func(ids []string) {
				if len(ids) == 1 {
					pg.magpieAddressFields(ids[0])
					return
				}
				ui.Column().Style(s.Width(s.Fill)).Children(func() {
					for i, sid := range ids {
						if i > 0 {
							ui.Box().Style(s.Height(1), s.Margin(0, magpieRowInset), s.NoShrink(true), s.Background(p.Border))
						}
						pg.magpieAddressDevice(sid)
					}
				})
			})
		})
	})
}

// magpieAddressDevice is the line of a device, and its fields below it once it
// was clicked.
func (pg page) magpieAddressDevice(sid string) {
	u, p, tx := pg.Controller, pg.p, pg.tx
	form := &u.Magpie.address
	settable := live.Of(func() bool { return u.magpieSettable(sid) })
	shown := live.Of(func() bool { return form.host == sid })
	type words struct {
		name, state string
		off, silent bool // it cannot be told, or was told an address where nothing answers
	}
	now := func() words {
		about, answered := u.Magpie.newest[sid]
		state, running := u.magpieStateOf(tx, sid, about, answered)
		if running {
			state = magpieShortAddress(about.usage.Endpoint)
		}
		return words{u.host.ServerLabel(sid), state, !settable(), settable() && !running && about.usage.Chosen}
	}
	row := ui.ButtonBase().Key("usage-magpie-address-"+sid).Style(s.Width(s.Fill), s.Height(kit.WorkspaceControlSize(40)), s.Margin(2, 0), s.Padding(0, magpieRowInset), s.Radius(6), s.Gap(10), s.Direction(s.Horizontal), s.Align(s.Center),
		s.When(settable, kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)))).
		Label(live.Of(func() string { w := now(); return w.name + " " + w.state })).Disabled(live.Of(func() bool { return !settable() || form.saving }))
	row.OnClick(func() {
		kit.PlayTouchHapticSelection()
		if shown() {
			u.showMagpieAddressOf("")
		} else {
			u.showMagpieAddressOf(sid)
		}
	})
	row.Children(func() {
		live.From(now, func(w words) {
			name, note := p.Text, p.Muted
			if w.off {
				name = p.Muted
			} else if w.silent {
				note = p.Warning
			}
			line := s.Of(s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
			ui.Text(w.name).Style(line, s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(name), s.MaxWidth(220))
			// While the fields show, it stands with them.
			ui.Text(w.state).Style(line, s.FontSize(kit.FontLabel), s.TextColor(note), s.TextAlign(s.End), s.Grow(1), s.When(shown, s.Opacity(0)))
		})
		live.Show(settable, func() {
			kit.RenderAgentTraceChevron(shown, live.Just(p.Tertiary))
		}, func() {
			ui.Box().Style(s.Width(11), s.NoShrink(true)) // in line with the arrows
		})
	})
	kit.Reveal("usage-magpie-fields-"+sid, kit.MotionContextDisabled(), func() bool { return shown() && settable() }, func() { pg.magpieAddressFields(sid) })
}

func (pg page) magpieAddressFields(sid string) {
	u, p, tx := pg.Controller, pg.p, pg.tx
	form := &u.Magpie.address
	about := func() kongproto.MagpieUsage { return u.Magpie.newest[sid].usage }
	fixed := live.Of(func() bool { return !u.magpieSettable(sid) })
	save := func() {
		var key *string
		if typed := strings.TrimSpace(form.key); typed != "" {
			key = &typed
		}
		u.saveMagpieAddress(form.address, key)
	}
	field := func(label string, value func() *string, hint func() string) *ui.TextInputElement {
		var in *ui.TextInputElement
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
			in = kit.SettingsTextField("usage-magpie-"+label, live.Field(value), label, "", 0).Placeholder(live.Of(hint)).OnSubmit(save)
			in.OnChange(func() { form.err = "" }).Style(s.Width(s.Fill)).Disabled(fixed)
		})
		return in
	}
	ui.Column().Key("usage-magpie-address-fields").Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(4, magpieRowInset, 10, magpieRowInset), s.Gap(12)).Children(func() {
		address := field(tx.UsageMagpieAddressField(), func() *string { return &form.address }, func() string {
			found := kongproto.MagpieDefaultEndpoint
			if at := about(); !at.Chosen {
				found = cmp.Or(at.Endpoint, found)
			}
			return tx.UsageMagpieAddressAuto(magpieShortAddress(found))
		})
		if !kit.UsesTouchControls() {
			address.AutoFocus()
		}
		field(tx.UsageMagpieKey(), func() *string { return &form.key }, func() string {
			if about().HasKey {
				return tx.UsageMagpieKeyKept()
			}
			return tx.UsageMagpieKeyHint()
		}).Password(true)

		type words struct {
			text       string
			color, dot s.Color
		}
		live.From(func() words {
			if form.err != "" {
				return words{form.err, p.Danger, p.Danger}
			}
			newest, answered := u.Magpie.newest[sid]
			state, running := u.magpieStateOf(tx, sid, newest, answered)
			switch {
			case form.saving:
				return words{tx.UsageMagpieLooking(), p.Muted, p.Tertiary}
			case running:
				return words{state + " · " + magpieShortAddress(newest.usage.Endpoint), p.Muted, p.Success}
			case u.magpieSettable(sid) && newest.usage.State != kongproto.MagpieMissing:
				return words{state, p.Muted, p.Warning}
			}
			return words{state, p.Muted, p.Tertiary}
		}, func(now words) {
			ui.Row().Key("usage-magpie-address-state").Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8)).Children(func() {
				kit.RenderStatusDot(6, now.dot).Style(s.Margin(6, 0, 0, 0))
				ui.Text(now.text).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.45), s.TextColor(now.color), s.Grow(1), s.Shrink(1), s.MinWidth(0))
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End)).Children(func() {
			live.Show(func() bool { return about().Chosen || about().HasKey }, func() {
				kit.SettingsButton("usage-magpie-automatic", p, tx.UsageMagpieAutomatic()).Disabled(live.Of(func() bool { return form.saving })).OnClick(func() {
					none := ""
					u.saveMagpieAddress("", &none)
				})
			})
			kit.SettingsPrimaryButton("usage-magpie-save", p, tx.UsagePriceSave()).Disabled(live.Of(func() bool { return form.saving || fixed() })).OnClick(save)
		})
	})
}

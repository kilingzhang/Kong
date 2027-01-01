package remotedesktop

import (
	"slices"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The row over the phone's bar: the keys of the app on the screen, or of the
// whole computer, by their names. While the phone's keyboard is up they are in
// the row over it instead.

// rdPhoneAppKeysH is the row's height.
const rdPhoneAppKeysH = float32(40)

// rdAppKeysState is about changing the row.
type rdAppKeysState struct {
	app  string // whose row it is
	held int    // the key whose menu is open, by its place in the kept row
	form rdKeyForm
}

// rdKeyForm is a key the user adds.
type rdKeyForm struct {
	open bool
	app  string
	name string
	key  string
	text string // the letter as typed
	mods map[string]bool
}

// phoneKeysApp names the app whose keys belong to the picture, or "" where no
// keys do: on the list of all apps, and before there is a picture.
func (r *Controller) phoneKeysApp(st *remoteDesktopState) string {
	if st.phase != remoteDesktopStreaming || st.target.Kind != "display" {
		return ""
	}
	if !r.remoteDesktopIsAppMode(st) {
		return rdComputerKeysFor
	}
	if st.appLib.appModeHome || st.appLib.activeAppWindow == nil {
		return ""
	}
	w := st.appLib.activeAppWindow
	if w.BundleID == "" && w.AppName != "" {
		return rdAppKey(w.AppName, 0)
	}
	return rdAppKey(w.BundleID, w.PID)
}

func (r *Controller) phoneKeysAppName(st *remoteDesktopState, tx locales.Messages) string {
	if w := st.appLib.activeAppWindow; w != nil && r.remoteDesktopIsAppMode(st) {
		return w.AppName
	}
	return kit.FirstDisplayHostLabelOr(tx.RemoteDesktopTitle(), st.label)
}

// remoteKeys is the row as it is kept: the user's, or Kong's own.
func (r *Controller) remoteKeys(app string) (keys []kongproto.RemoteKey, changed bool) {
	if row, ok := r.host.RemoteKeys(app); ok {
		return row, true
	}
	for _, id := range rdKeySetFor(app) {
		keys = append(keys, kongproto.RemoteKey{ID: id})
	}
	return keys, false
}

func (r *Controller) phoneAppKeyRow(st *remoteDesktopState, tx locales.Messages) []rdAppKeyItem {
	app := r.phoneKeysApp(st)
	if app == "" {
		return nil
	}
	keys, _ := r.remoteKeys(app)
	return rdAppKeyRow(tx, keys, r.remoteIsMac(st))
}

// phoneKeysRowH is the room the row takes. An app keeps it on the list of all
// apps too, so that its window does not change its shape on the way.
func (r *Controller) phoneKeysRowH(st *remoteDesktopState, a rdPhoneArgs) float32 {
	if a.sideways || st.phase != remoteDesktopStreaming || st.target.Kind != "display" && !r.remoteDesktopIsAppMode(st) {
		return 0
	}
	return rdPhoneAppKeysH
}

func (r *Controller) renderPhoneAppKeys(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	app := r.phoneKeysApp(st)
	if app == "" {
		return
	}
	ui.ScrollHorizontal(c.Key("rd-app-keys-"+app)).FillWidth().Height(rdPhoneAppKeysH).Shrink(0).Scrollbars(false).
		Background(a.ch.barBg).BorderWidth(0.5, 0, 0, 0).BorderColor(a.ch.pillBorder).Children(func() {
		// On a wide screen the keys stand over the middle of the bar.
		ui.Row(c).FillHeight().MinWidth(a.w).Justify(ui.Center).Padding(0, 8).Gap(6).AlignItems(ui.Center).Children(func() {
			row := r.phoneAppKeyRow(st, a.tx)
			for _, k := range row {
				r.renderPhoneAppKey(c, st, a, app, k)
			}
			if len(row) == 0 {
				// The user removed every key, so none is left to hold.
				r.phoneRowKey(c, a, "rd-app-key-again", a.tx.RdKeyReset(), false, func() {
					ui.Text(c, a.tx.RdKeyReset()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(a.ch.fgMuted).SingleLine()
				}).OnClick(func() { r.host.SetRemoteKeys(app, nil) })
			}
			r.phoneRowKey(c, a, "rd-app-key-add", a.tx.RdKeyAdd(), !a.controlling, func() {
				kit.AddIcon.DrawView(c, 14, a.ch.fgMuted, kit.AddIcon.Weight, true)
			}).OnClick(func() { r.openKeyForm(st, app) })
		})
	})
}

func (r *Controller) phoneRowKey(c *ui.Context, a rdPhoneArgs, key, label string, disabled bool, content func()) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(30).MinWidth(34).Padding(0, 11).Radius(9).Center().Shrink(0).KeepFocus().
		Background(a.ch.pillBg).Label(label).Disabled(disabled)
	if b.Pressed() {
		b.Background(a.ch.pillHover)
	}
	return b.Children(content)
}

func (r *Controller) renderPhoneAppKey(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs, app string, k rdAppKeyItem) {
	fg := a.ch.fgPrimary
	if !a.controlling {
		fg = a.ch.fgFaint
	}
	b := r.phoneRowKey(c, a, "rd-app-key-"+itoa(uint64(k.at)), k.name, !a.controlling, func() {
		ui.Text(c, k.name).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
	})
	b.OnClick(func() {
		kit.PlayTouchHapticLight(c)
		r.remoteDesktopSendKeyTap(k.combo.key, k.combo.mods...)
		r.refocusPhoneKeyboard(c, st)
	})
	if b.LongPressed() && !st.softKB.keyboardOpen {
		kit.PlayTouchHapticSelection(c)
		st.phone.appKeys.app, st.phone.appKeys.held = app, k.at
		r.openPhonePanel(st, rdPhoneKeyMenu)
	}
}

// renderPhoneKeyMenu is what a held key offers.
func (r *Controller) renderPhoneKeyMenu(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	state := &st.phone.appKeys
	keys, changed := r.remoteKeys(state.app)
	row := rdAppKeyRow(a.tx, keys, r.remoteIsMac(st))
	i := slices.IndexFunc(row, func(k rdAppKeyItem) bool { return k.at == state.held })
	if i < 0 || state.app != r.phoneKeysApp(st) {
		r.closePhonePanel(st)
		return
	}
	held := row[i]
	keep := func(keys []kongproto.RemoteKey) {
		r.host.SetRemoteKeys(state.app, keys)
		r.closePhonePanel(st)
	}
	r.renderPhoneDim(c, st)
	r.phoneBox(c, a, "rd-app-key-menu").Padding(4, 16).Children(func() {
		combo := rdComboText(a.tx, held.combo, r.remoteIsMac(st))
		ui.Row(c).FillWidth().MinHeight(46).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, held.name).Grow(1).MinWidth(0).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(a.ch.fgMuted).SingleLine().Ellipsis("…")
			if combo != held.name {
				ui.Text(c, combo).FontSize(kit.FontLabel).TextColor(a.ch.fgMuted).SingleLine().Shrink(0)
			}
		})
		line := func(key, title string, col ui.Color, onClick func()) {
			ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(a.ch.pillBorder)
			b := ui.ButtonBase(c.Key(key)).FillWidth().Height(50).Justify(ui.Start).AlignItems(ui.Center).Label(title)
			if b.Pressed() {
				b.Opacity(0.6)
			}
			b.Children(func() {
				ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightMedium).TextColor(col).SingleLine()
			})
			b.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				onClick()
			})
		}
		line("rd-app-key-new", a.tx.RdKeyAdd(), a.ch.fgPrimary, func() { r.openKeyForm(st, state.app) })
		if i > 0 {
			line("rd-app-key-first", a.tx.RdKeyMoveFirst(), a.ch.fgPrimary, func() {
				next := slices.Delete(slices.Clone(keys), held.at, held.at+1)
				keep(slices.Insert(next, 0, keys[held.at]))
			})
		}
		line("rd-app-key-remove", a.tx.RdKeyRemove(), a.ch.danger, func() {
			keep(slices.Delete(slices.Clone(keys), held.at, held.at+1))
		})
		if changed {
			line("rd-app-key-reset", a.tx.RdKeyReset(), a.ch.fgPrimary, func() { keep(nil) })
		}
	})
}

func (r *Controller) openKeyForm(st *remoteDesktopState, app string) {
	st.phone.closePanel()
	st.phone.appKeys.form = rdKeyForm{open: true, app: app, mods: map[string]bool{}}
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

func (r *Controller) closeKeyForm(st *remoteDesktopState) {
	st.phone.appKeys.form = rdKeyForm{}
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

// take reads the one letter typed into the form. The last one counts.
func (f *rdKeyForm) take() {
	f.key = ""
	if last, _ := utf8.DecodeLastRuneInString(f.text); last != utf8.RuneError && last > ' ' {
		f.text = string(last)
		if base, shifted := shiftedSymbolToBaseKey[last]; shifted {
			f.key, f.mods["shift"] = base, true
			f.text = base
			return
		}
		f.key = f.text
		return
	}
	f.text = ""
}

func (f *rdKeyForm) remoteKey() (kongproto.RemoteKey, bool) {
	k := kongproto.RemoteKey{Name: f.name, Key: f.key}
	for mod, on := range f.mods {
		if on {
			k.Mods = append(k.Mods, mod)
		}
	}
	return k.Clean()
}

// rdFormKeys are the keys no letter stands for.
var rdFormKeys = []string{"return", "escape", "tab", "space", "backspace", "arrowleft", "arrowright", "arrowup", "arrowdown", "pageup", "pagedown",
	"f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8", "f9", "f10", "f11", "f12"}

func (r *Controller) renderKeyForm(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := r.remoteDesktopState()
	f := &st.phone.appKeys.form
	if !f.open {
		return
	}
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	mac := r.remoteIsMac(st)
	key, ok := f.remoteKey()
	add := func() {
		if !ok {
			return
		}
		keys, _ := r.remoteKeys(f.app)
		// The newest key comes first, where it is seen.
		r.host.SetRemoteKeys(f.app, append([]kongproto.RemoteKey{key}, keys...))
		r.closeKeyForm(st)
	}
	kit.DialogBase(c.Key("rd-key-form"), &f.open, func(backdrop, panel ui.Element) {
		const scrim = float32(.62)
		backdrop.Background(ui.Hex("#000000").Alpha(scrim))
		_, _, dismissed := r.host.BindAdaptiveDialog(c, backdrop, panel, AdaptiveDialogConfig{
			Key: "rd-key-form", MaxWidth: 400, BorderColor: t.Text.Alpha(.2), DesktopRadius: 12,
			TopPad: 18, HorizPad: 18, BottomPad: 18, Open: &f.open, OnDismiss: func() { r.closeKeyForm(st) }, BaseAlpha: scrim,
		})
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(.58)).Gap(14).Clip()
		if dismissed {
			return
		}
		chip := func(id, label string, on bool, onClick func()) {
			b := ui.ButtonBase(c.Key(id)).Height(36).MinWidth(44).Padding(0, 10).Radius(9).Center().Shrink(0).KeepFocus().
				Background(p.Text.Alpha(.08)).Label(label).AccessSelected(on)
			fg := p.Text
			if on {
				b.Background(p.Accent)
				fg = ui.Hex("#FFFFFF")
			}
			b.Children(func() {
				ui.Text(c, label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
			})
			b.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				onClick()
				r.host.InvalidateAllWindows()
			})
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() { r.closeKeyForm(st) })
			title := tx.RdKeyAdd()
			if f.app != rdComputerKeysFor {
				title = tx.RdKeyAddNamed(r.phoneKeysAppName(st, tx))
			}
			ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
			ui.Column(c).FillWidth().Gap(8).Shrink(0).Children(func() {
				ui.Text(c, tx.RdKeyShortcut()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text)
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					mods := []string{"ctrl", "alt", "shift", "cmd"}
					if mac {
						mods = []string{"cmd", "shift", "alt", "ctrl"}
					}
					for _, mod := range mods {
						chip("rd-key-form-"+mod, r.remoteDesktopModifierSymbol(st, tx, mod), f.mods[mod], func() { f.mods[mod] = !f.mods[mod] })
					}
					kit.SettingsTextField(c, "rd-key-form-letter", &f.text, tx.RdKeyLetter(), tx.RdKeyLetter(), 0).
						Grow(1).MinWidth(64).AutoFocus().OnChange(f.take)
				})
				ui.ScrollHorizontal(c.Key("rd-key-form-more")).FillWidth().Height(38).Scrollbars(false).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						for _, id := range rdFormKeys {
							chip("rd-key-form-key-"+id, rdComboText(tx, rdCombo{key: id}, mac), f.key == id, func() {
								f.key, f.text = id, ""
							})
						}
					})
				})
			})
			ui.Column(c).FillWidth().Gap(5).Shrink(0).Children(func() {
				ui.Text(c, tx.RdKeyName()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text)
				hint := ""
				if ok {
					hint = rdComboText(tx, rdCombo{key: key.Key, mods: key.Mods}, mac)
				}
				kit.SettingsTextField(c, "rd-key-form-name", &f.name, tx.RdKeyName(), hint, 0).FillWidth().OnSubmit(add)
			})
			btnH := r.host.TouchControlSize(c, 30)
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).AlignItems(ui.Center).Shrink(0).Children(func() {
				kit.SettingsButton(c, "rd-key-form-cancel", p, tx.ServerCancel()).MinHeight(btnH).OnClick(func() { r.closeKeyForm(st) })
				kit.SettingsPrimaryButton(c, "rd-key-form-add", p, tx.RdKeyAddDone()).MinHeight(btnH).Disabled(!ok).OnClick(add)
			})
		})
	})
}

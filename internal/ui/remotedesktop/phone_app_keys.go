package remotedesktop

import (
	"slices"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func (r *Controller) phoneKeysRowH(st *remoteDesktopState, m rdPhoneRoom) float32 {
	if m.sideways || st.phase != remoteDesktopStreaming || st.target.Kind != "display" && !r.remoteDesktopIsAppMode(st) {
		return 0
	}
	return rdPhoneAppKeysH
}

func (r *Controller) renderPhoneAppKeys(st *remoteDesktopState, a rdPhoneArgs) {
	live.From(func() string { return r.phoneKeysApp(st) }, func(app string) {
		if app == "" {
			return
		}
		watching := func() bool { return !a.room().controlling }
		rdAcross("rd-app-keys-"+app).Style(s.Width(s.Fill), s.Height(rdPhoneAppKeysH), s.NoShrink(true), s.Background(a.ch.barBg),
			s.BorderColor(a.ch.pillBorder), s.BorderWidth(0.5, 0, 0, 0)).Children(func() {
			// On a wide screen the keys stand over the middle of the bar.
			ui.Row().Style(s.Height(s.Fill), s.MinWidth(func() float32 { return a.room().w }), s.Padding(0, 8), s.Gap(6), rdCenter()).Children(func() {
				live.From(func() []rdAppKeyItem { return r.phoneAppKeyRow(st, a.tx) }, func(row []rdAppKeyItem) {
					for _, k := range row {
						b := phoneRowKey(a, "rd-app-key-"+itoa(uint64(k.at)), k.name, watching)
						b.Style(s.TextColor(a.ch.fgPrimary), s.Disabled(s.TextColor(a.ch.fgFaint))).Children(func() { rdLabel(k.name) })
						b.OnClick(func() {
							kit.PlayTouchHapticLight()
							r.remoteDesktopSendKeyTap(k.combo.key, k.combo.mods...)
						}).OnLongPress(func() {
							if st.softKB.keyboardOpen {
								return
							}
							kit.PlayTouchHapticSelection()
							st.phone.appKeys.app, st.phone.appKeys.held = app, k.at
							r.openPhonePanel(st, rdPhoneKeyMenu)
						})
					}
					if len(row) == 0 {
						// The user removed every key, so none is left to hold.
						phoneRowKey(a, "rd-app-key-again", a.tx.RdKeyReset(), live.Just(false)).
							OnClick(func() { r.host.SetRemoteKeys(app, nil) }).Children(func() { rdLabel(a.tx.RdKeyReset()) })
					}
				})
				phoneRowKey(a, "rd-app-key-add", a.tx.RdKeyAdd(), watching).OnClick(func() { r.openKeyForm(st, app) }).Children(func() {
					kit.AddIcon.DrawView(14, s.Color{}, kit.AddIcon.Weight, true)
				})
			})
		})
	})
}

func phoneRowKey(a rdPhoneArgs, key, label string, disabled func() bool) ui.Element {
	return ui.ButtonBase().Key(key).KeepFocus().Label(label).Disabled(live.Of(disabled)).Style(s.Height(30), s.MinWidth(34), s.Padding(0, 11), s.Radius(9), rdCenter(), s.NoShrink(true),
		s.Background(a.ch.pillBg), s.Pressed(s.Background(a.ch.pillHover)), rdInk(kit.FontLabel, kit.WeightMedium, a.ch.fgMuted))
}

// heldKey is the key whose menu is open.
type heldKey struct {
	item    rdAppKeyItem
	first   bool // it stands first in the row
	changed bool // the row is the user's own
	ok      bool
}

func (r *Controller) heldKey(st *remoteDesktopState, tx locales.Messages) heldKey {
	state := &st.phone.appKeys
	keys, changed := r.remoteKeys(state.app)
	row := rdAppKeyRow(tx, keys, r.remoteIsMac(st))
	i := slices.IndexFunc(row, func(k rdAppKeyItem) bool { return k.at == state.held })
	if i < 0 || state.app != r.phoneKeysApp(st) {
		return heldKey{}
	}
	return heldKey{item: row[i], first: i == 0, changed: changed, ok: true}
}

// renderPhoneKeyMenu is what a held key offers.
func (r *Controller) renderPhoneKeyMenu(st *remoteDesktopState, a rdPhoneArgs) {
	held := func() heldKey { return r.heldKey(st, a.tx) }
	live.Sync(func() {
		if st.phone.panel == rdPhoneKeyMenu && !held().ok {
			r.closePhonePanel(st)
		}
	})
	r.renderPhoneDim(st)
	live.From(held, func(held heldKey) {
		if !held.ok {
			return
		}
		app, at := st.phone.appKeys.app, held.item.at
		keep := func(change func(keys []kongproto.RemoteKey) []kongproto.RemoteKey) func() {
			return func() {
				keys, _ := r.remoteKeys(app)
				r.host.SetRemoteKeys(app, change(slices.Clone(keys)))
				r.closePhonePanel(st)
			}
		}
		r.phoneBox(a, "rd-app-key-menu").Children(func() {
			combo := rdComboText(a.tx, held.item.combo, r.remoteIsMac(st))
			ui.Row().Style(s.Width(s.Fill), s.MinHeight(46), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Text(held.item.name).Style(s.Grow(1), s.MinWidth(0), rdWords(kit.FontLabel, kit.WeightMedium, a.ch.fgMuted), s.Ellipsis("…"))
				if combo != held.item.name {
					ui.Text(combo).Style(s.FontSize(kit.FontLabel), s.TextColor(a.ch.fgMuted), s.SingleLine(true), s.NoShrink(true))
				}
			})
			line := func(key, title string, col s.Color, press func()) {
				rdSheetLine(a.ch)
				ui.ButtonBase().Key(key).Label(title).Style(s.Width(s.Fill), s.Height(50), s.Justify(s.Start), s.Align(s.Center), rdInk(kit.FontHeading, kit.WeightMedium, col), s.Pressed(s.Opacity(0.6))).
					OnClick(func() {
						kit.PlayTouchHapticSelection()
						press()
					}).Children(func() { rdLabel(title) })
			}
			line("rd-app-key-new", a.tx.RdKeyAdd(), a.ch.fgPrimary, func() { r.openKeyForm(st, app) })
			if !held.first {
				line("rd-app-key-first", a.tx.RdKeyMoveFirst(), a.ch.fgPrimary, keep(func(keys []kongproto.RemoteKey) []kongproto.RemoteKey {
					key := keys[at]
					return slices.Insert(slices.Delete(keys, at, at+1), 0, key)
				}))
			}
			line("rd-app-key-remove", a.tx.RdKeyRemove(), a.ch.danger, keep(func(keys []kongproto.RemoteKey) []kongproto.RemoteKey {
				return slices.Delete(keys, at, at+1)
			}))
			if held.changed {
				line("rd-app-key-reset", a.tx.RdKeyReset(), a.ch.fgPrimary, keep(func([]kongproto.RemoteKey) []kongproto.RemoteKey { return nil }))
			}
		})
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

func (r *Controller) renderKeyForm(p kit.Palette, tx locales.Messages, st *remoteDesktopState) {
	f := &st.phone.appKeys.form
	shut := func() { r.closeKeyForm(st) }
	kit.Dialog(live.Field(func() *bool { return &f.open }), rdFormOpts("rd-key-form", tx.RdKeyAdd(), shut), func(ui.Element, kit.DialogRoom) {
		mac := r.remoteIsMac(st)
		ready := func() bool {
			_, ok := f.remoteKey()
			return ok
		}
		add := func() {
			key, ok := f.remoteKey()
			if !ok {
				return
			}
			keys, _ := r.remoteKeys(f.app)
			// The newest key comes first, where it is seen.
			r.host.SetRemoteKeys(f.app, append([]kongproto.RemoteKey{key}, keys...))
			shut()
		}
		chip := func(id, label string, on func() bool, press func()) {
			on = live.Of(on)
			ui.ButtonBase().Key(id).KeepFocus().Label(label).AccessSelected(on).Style(s.Height(36), s.MinWidth(44), s.Padding(0, 10), s.Radius(9), rdCenter(), s.NoShrink(true),
				s.Background(p.Text.Alpha(.08)), rdInk(kit.FontBody, kit.WeightMedium, p.Text), kit.Holds(on, s.Background(p.Accent), s.TextColor(rdWhite))).
				OnClick(func() {
					kit.PlayTouchHapticSelection()
					press()
				}).Children(func() { rdLabel(label) })
		}
		heading := func(words string) {
			ui.Text(words).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
		}
		title := tx.RdKeyAdd()
		if f.app != rdComputerKeysFor {
			title = tx.RdKeyAddNamed(r.phoneKeysAppName(st, tx))
		}
		ui.Text(title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
		ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
			heading(tx.RdKeyShortcut())
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				mods := []string{"ctrl", "alt", "shift", "cmd"}
				if mac {
					mods = []string{"cmd", "shift", "alt", "ctrl"}
				}
				for _, mod := range mods {
					chip("rd-key-form-"+mod, r.remoteDesktopModifierSymbol(st, tx, mod), func() bool { return f.mods[mod] }, func() { f.mods[mod] = !f.mods[mod] })
				}
				letter := kit.SettingsTextField("rd-key-form-letter", live.Field(func() *string { return &f.text }), tx.RdKeyLetter(), tx.RdKeyLetter(), 0).OnChange(f.take)
				letter.Style(s.Grow(1), s.MinWidth(64)).Focus()
			})
			rdAcross("rd-key-form-more").Style(s.Width(s.Fill), s.Height(38)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					for _, id := range rdFormKeys {
						chip("rd-key-form-key-"+id, rdComboText(tx, rdCombo{key: id}, mac), func() bool { return f.key == id }, func() { f.key, f.text = id, "" })
					}
				})
			})
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(5), s.NoShrink(true)).Children(func() {
			heading(tx.RdKeyName())
			hint := live.Of(func() string {
				key, ok := f.remoteKey()
				if !ok {
					return ""
				}
				return rdComboText(tx, rdCombo{key: key.Key, mods: key.Mods}, mac)
			})
			kit.SettingsTextField("rd-key-form-name", live.Field(func() *string { return &f.name }), tx.RdKeyName(), "", 0).Placeholder(hint).OnSubmit(add).Style(s.Width(s.Fill))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			tall := s.MinHeight(kit.WorkspaceControlSize(30))
			kit.SettingsButton("rd-key-form-cancel", p, tx.ServerCancel()).Style(tall).OnClick(shut)
			kit.SettingsPrimaryButton("rd-key-form-add", p, tx.RdKeyAddDone()).Disabled(live.Of(func() bool { return !ready() })).Style(tall).OnClick(add)
		})
	})
}

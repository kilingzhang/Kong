package shortcuts

import (
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// ClosePaneMenuItemID names File > Close Pane, which binds client.close without closing the main window while panes remain.
const ClosePaneMenuItemID = "close-pane"

// Register has the window run the actions of the shortcuts, but for while one is
// being recorded, whose keys go to its recorder (record).
func (s *Controller) Register() {
	c := ui.Current()
	live.Show(func() bool { return s.Recording == "" }, func() {
		live.Part(func() []any { _, round := s.Bindings(); return []any{round} }, func() {
			bindings, _ := s.Bindings()
			for _, b := range bindings {
				listen := func() { ui.Shortcut(b.mods, b.key, func() { s.press(c, b.id) }) }
				switch b.id {
				case "client.tasks.copy_name", "client.tasks.delete":
					// Without a task at hand these keys keep what they do elsewhere.
					live.Show(s.host.TaskAtHand, listen)
				default:
					listen()
				}
			}
		})
	})
}

// recordable are the names of the keys a shortcut can have.
var recordable = func() map[ui.Key]string {
	names := make(map[ui.Key]string, len(shortcutKeys))
	for name, key := range shortcutKeys {
		names[key] = name
	}
	return names
}()

// record takes the key pressed as the shortcut being recorded. Escape leaves it
// as it was.
func (s *Controller) record(k ui.KeyEvent) bool {
	name, ok := recordable[k.Key]
	if !ok || s.Recording == "" {
		return false
	}
	if k.Key == ui.KeyEscape && k.Mods == 0 {
		s.SetRecording("")
		return true
	}
	var parts []string
	for _, m := range []struct {
		mod  ui.Modifiers
		name string
	}{{ui.Cmd, "cmd"}, {ui.Ctrl, "ctrl"}, {ui.Alt, "alt"}, {ui.Super, "cmd"}, {ui.Shift, "shift"}} {
		if k.Mods&m.mod != 0 && !slices.Contains(parts, m.name) && !(m.mod == ui.Ctrl && ui.Cmd == ui.Ctrl) {
			parts = append(parts, m.name)
		}
	}
	id := s.Recording
	s.SetRecording("")
	s.host.Prefs().Shortcuts.Set(id, strings.Join(append(parts, name), "+"))
	s.host.PreferencesChanged()
	s.SyncMenu()
	return true
}

// ConfigurationMenu renders the shortcuts settings action menu button.
func (s *Controller) ConfigurationMenu() {
	_, p, _ := s.host.WindowTheme()
	tx := locales.In(s.host.EffectiveLocale())
	btn := kit.SettingsIconButton("shortcuts-configuration", p, tx.ShortcutsConfigButton(), kit.SettingsIcon).
		Tooltip(tx.ShortcutsConfigButton())
	resetIc := kit.AgentResetIcon
	items := []MenuActionItem{
		{
			Label:       tx.ShortcutsResetRecorded(),
			Icon:        &resetIc,
			Destructive: true,
			Run: func() {
				s.SetRecording("")
				sp := &s.host.Prefs().Shortcuts
				if len(sp.Recorded) == 0 {
					s.host.ActionBlockedToast(tx.ShortcutsResetRecorded(), tx.ShortcutsResetBlocked())
					return
				}
				sp.Recorded, sp.Order = map[string]string{}, nil
				s.host.PreferencesChanged()
				s.SyncMenu()
			},
		},
	}
	s.host.BindConfigurationMenuButton(p, btn, "shortcuts-configuration-sheet", tx.ShortcutsConfigButton(), items)
}

// group is a category of the list with its actions.
type group struct {
	category string
	actions  []Action
}

// groups are the actions found, by category.
func (s *Controller) groups() (out []group) {
	for _, a := range SortedIn(s.host.Prefs().Shortcuts, s.Query, s.host.EffectiveLocale()) {
		if !Supported(a.ID) {
			continue
		}
		if len(out) == 0 || out[len(out)-1].category != a.Category {
			out = append(out, group{category: a.Category})
		}
		g := &out[len(out)-1]
		g.actions = append(g.actions, a)
	}
	return out
}

// RenderSettings renders the searchable shortcuts settings list and recorder rows.
func (s *Controller) RenderSettings(p kit.Palette, card style.Color) {
	_, _, _, searchBg, _, trackColor, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	tx := locales.In(s.host.EffectiveLocale())
	ui.Column().Key("shortcut-settings").Style(style.Gap(0)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(32), style.Radius(8), style.Padding(0, 10), style.Gap(7), style.Align(style.Center),
			style.Background(searchBg), style.BorderWidth(1), style.BorderColor(p.Text.Alpha(.11))).Children(func() {
			kit.SearchIcon.StandardView(p.Muted)
			ui.TextInput(live.Field(func() *string { return &s.Query })).
				Placeholder(tx.ShortcutsFilterPlaceholder()).
				OnChange(s.CancelRecording).Key("shortcut-filter").Label(tx.ShortcutsFilterLabel()).
				Style(style.FontSize(kit.FontBody), style.Grow(1), style.MinWidth(0), style.Background(style.Transparent), style.BorderWidth(0), style.BorderColor(style.Transparent), style.Padding(0))
			live.Show(func() bool { return s.Query != "" }, func() {
				clr := ui.ButtonBase().Key("shortcut-filter-clear").Label(tx.SettingsClearSearch()).OnClick(func() {
					s.Query = ""
					s.CancelRecording()
				})
				clr.Style(style.Width(18), style.Height(18), style.Radius(9), style.Align(style.Center), style.Justify(style.Center), style.Hover(style.Background(p.Text.Alpha(.10))))
				clr.Children(func() { kit.CloseIcon.StandardView(p.Muted) })
			})
		})
		intro := tx.ShortcutsIntro()
		if runtime.GOOS != "darwin" && runtime.GOOS != "ios" {
			intro = tx.ShortcutsIntroCtrl()
		}
		kit.SettingsFootnote(p, intro)
		groups := live.Of(s.groups)
		live.Show(func() bool { return len(groups()) == 0 }, func() {
			kit.SettingsCardGap()
			kit.SettingsCard(card, func() {
				ui.Row().Style(style.Padding(24, 0), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
					ui.Text(tx.ShortcutsNoMatches()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Muted))
				})
			})
		})
		ui.For(groups, func(g group) string { return g.category }, func(g group) {
			ui.Column().Style(style.Gap(0)).Children(func() {
				kit.SettingsHeading(p, CategoryTitle(tx, g.category))
				kit.SettingsCard(card, func() {
					for i, action := range g.actions {
						if i > 0 {
							kit.SettingsRule(p)
						}
						s.shortcutRow(p, trackColor, action)
					}
				})
			})
		})
		kit.SettingsFootnote(p, tx.ShortcutsFooterNote())
	})
}

func (s *Controller) shortcutRow(p kit.Palette, trackColor style.Color, action Action) {
	locale := s.host.EffectiveLocale()
	tx, title := locales.In(locale), ActionTitle(locale, action)
	type state struct {
		recording     bool
		key, conflict string
	}
	live.From(func() state {
		sp := s.host.Prefs().Shortcuts
		now := state{recording: s.Recording == action.ID, key: Key(sp, action.ID)}
		if winner := Winner(sp, now.key); now.key != "" && winner != action.ID {
			now.conflict = winner
			if wa, ok := ActionByID(winner); ok {
				now.conflict = ActionTitle(locale, wa)
			}
		}
		return now
	}, func(now state) {
		ui.Column().Children(func() {
			ui.Row().Style(style.MinHeight(kit.Metrics(false).SettingsRowHeight), style.Padding(6, 0), style.Gap(10), style.Align(style.Center)).Children(func() {
				ui.Text(title).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text), style.Grow(1), style.MinWidth(0))
				if now.recording {
					s.recorder(p, tx, trackColor, action.ID, title, now.key)
				} else {
					s.recordButton(p, tx, trackColor, action.ID, title, Display(now.key))
				}
			})
			if now.conflict != "" {
				ui.Text(tx.ShortcutsConflict(now.conflict)).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Warning), style.Padding(0, 0, 8, 0))
			}
		})
	})
}

// recordButton shows the keys an action has, and starts recording others.
func (s *Controller) recordButton(p kit.Palette, tx locales.Messages, trackColor style.Color, id, title, keys string) {
	text, label := keys, tx.ShortcutsChangeLabel(title)
	if keys == "" {
		text, label = tx.ShortcutsRecordButton(), tx.ShortcutsRecordLabel(title)
	}
	b := ui.Button(text).Label(label).OnClick(func() { s.SetRecording(id) })
	b.Style(style.FontSize(kit.FontLabel), style.MinWidth(118), style.Height(26), style.Radius(7), style.Padding(0, 10), style.BorderWidth(1))
	if keys == "" {
		b.Style(style.TextColor(p.Muted), style.BorderColor(p.Text.Alpha(.12)))
		kit.SettingsControlFill(b)
	} else {
		b.Style(style.TextColor(p.Text), style.BorderColor(p.Text.Alpha(.14)), style.Background(trackColor))
	}
}

// recorder waits for the keys action id is to have.
func (s *Controller) recorder(p kit.Palette, tx locales.Messages, trackColor style.Color, id, title, key string) {
	ui.OnCleanup(func() {
		if s.Recording == id {
			s.CancelRecording()
		}
	})
	ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		ui.Button(tx.ShortcutsTypeShortcut()).AutoFocus().OnKey(s.record).Label(tx.ShortcutsRecordKeysLabel()).
			Style(style.FontSize(kit.FontLabel), style.MinWidth(132), style.Height(26), style.Radius(7), style.Padding(0, 10), style.Background(p.Accent.Alpha(.14)), style.TextColor(p.Accent), style.BorderWidth(1), style.BorderColor(p.Accent))
		small := func(sign, label string, run func()) ui.Element {
			return ui.Button(sign).Label(label).OnClick(run).
				Style(style.FontSize(kit.FontBody), style.Padding(0), style.Width(26), style.Height(26), style.Radius(7), style.Background(trackColor), style.TextColor(p.Text), style.BorderWidth(1), style.BorderColor(p.Text.Alpha(.12)))
		}
		small("↶", tx.ShortcutsCancelRecording(), func() { s.SetRecording("") })
		small("×", tx.ShortcutsRemoveLabel(title), func() {
			s.SetRecording("")
			s.host.Prefs().Shortcuts.Set(id, "")
			s.host.PreferencesChanged()
			s.SyncMenu()
		}).Disabled(key == "")
	})
}

// SettingsMenuItem retains the native Settings menu item so edited bindings update
// both its visible key equivalent and AppKit shortcut dispatch.
func (s *Controller) SettingsMenuItem() *mygo.MenuItem {
	item := &mygo.MenuItem{
		ID:          "settings",
		Label:       s.host.Tx().SettingsEllipsis(),
		Accelerator: s.SettingsMenuAccelerator(),
		Click:       func(_ *mygo.MenuItem, _ *mygo.Window) { s.host.OpenSettings() },
	}
	s.menu = item
	return item
}

// SettingsMenuAccelerator returns the active native menu accelerator for Open Settings.
func (s *Controller) SettingsMenuAccelerator() string { return s.MenuAccelerator("client.settings") }

// MenuAccelerator formats the native menu accelerator for action id, returning empty when suspended or overridden.
func (s *Controller) MenuAccelerator(id string) string {
	if s.Recording != "" {
		return ""
	}
	sp := s.host.Prefs().Shortcuts
	key := Key(sp, id)
	if ExecutableWinner(sp, key) != id {
		return ""
	}
	if _, _, ok := Parse(key); !ok {
		return ""
	}
	parts := strings.Split(prefs.NormalizeShortcut(key), "+")
	for i, p := range parts {
		switch p {
		case "cmd":
			parts[i] = "CmdOrCtrl"
		case "ctrl":
			parts[i] = "Ctrl"
		case "alt":
			parts[i] = "Alt"
		case "shift":
			parts[i] = "Shift"
		default:
			parts[i] = strings.ToUpper(p)
		}
	}
	return strings.Join(parts, "+")
}

// AttachMenu records dynamic menu items inside menu and synchronizes their accelerators.
func (s *Controller) AttachMenu(menu *mygo.Menu) *mygo.Menu {
	s.nativeKeys = nil
	var visit func([]*mygo.MenuItem)
	visit = func(items []*mygo.MenuItem) {
		for _, item := range items {
			if item.ID != "settings" && (item.ID == "screensaver" || item.ID == "usage" || item.ID == "check-updates" || item.ID == "session-overview" || item.ID == ClosePaneMenuItemID || item.Accelerator != "") {
				s.nativeKeys = append(s.nativeKeys, nativeMenuKey{item, item.Accelerator})
			}
			visit(item.Submenu)
		}
	}
	visit(menu.Items())
	s.SyncMenu()
	return menu
}

// SyncMenu updates native menu accelerators to match current shortcut preferences and recording state.
func (s *Controller) SyncMenu() {
	if item := s.menu; item != nil {
		item.SetAccelerator(s.SettingsMenuAccelerator())
	}
	sp := s.host.Prefs().Shortcuts
	for _, native := range s.nativeKeys {
		key := native.accelerator
		if native.item.Role == mygo.RoleClose || native.item.ID == ClosePaneMenuItemID {
			native.item.SetAccelerator(s.MenuAccelerator("client.close"))
			continue
		}
		if native.item.Role == mygo.RoleToggleFullScreen {
			native.item.SetAccelerator(s.MenuAccelerator("client.window.fullscreen.toggle"))
			continue
		}
		if native.item.ID == "screensaver" {
			native.item.SetAccelerator(s.MenuAccelerator("client.screensaver"))
			continue
		}
		if native.item.ID == "check-updates" {
			native.item.SetAccelerator(s.MenuAccelerator("client.update.check"))
			continue
		}
		if native.item.ID == "usage" {
			native.item.SetAccelerator(s.MenuAccelerator("client.usage.open"))
			continue
		}
		if native.item.ID == "session-overview" {
			native.item.SetAccelerator(s.MenuAccelerator("session.overview"))
			continue
		}
		if s.Recording != "" {
			key = ""
		} else {
			normalized := prefs.NormalizeShortcut(strings.ReplaceAll(strings.ToLower(key), "cmdorctrl", "cmd"))
			if winner := ExecutableWinner(sp, normalized); winner != "" && Priority(sp, winner) < 20000 {
				key = ""
			}
		}
		native.item.SetAccelerator(key)
	}
}

// SetRecording switches shortcut capture mode to action id and syncs native menu accelerators.
func (s *Controller) SetRecording(id string) {
	if id != "" && !Supported(id) {
		return
	}
	s.Recording = id
	s.SyncMenu()
}

// CancelRecording must run when the Settings window closes; it restores native accelerators idempotently.
func (s *Controller) CancelRecording() {
	if s.Recording == "" {
		return
	}
	s.Recording = ""
	s.SyncMenu()
}

// SettingsDidNavigate cancels shortcut capture when leaving General -> Shortcuts.
func (s *Controller) SettingsDidNavigate() {
	if !s.host.IsShortcutsSubpageActive() {
		s.CancelRecording()
	}
}

package shortcuts

import (
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

// ClosePaneMenuItemID names File > Close Pane, which binds client.close without closing the main window while panes remain.
const ClosePaneMenuItemID = "close-pane"

// Register binds either active shortcut recording capture or compiled window shortcuts onto c.
func (s *Controller) Register(c *ui.Context) {
	if s.Recording != "" {
		sp := &s.host.Prefs().Shortcuts
		for name, key := range shortcutKeys {
			for bits := 0; bits < 16; bits++ {
				name, key, bits := name, key, bits
				var mods ui.Modifiers
				if bits&1 != 0 {
					mods |= ui.Ctrl
				}
				if bits&2 != 0 {
					mods |= ui.Alt
				}
				if bits&4 != 0 {
					mods |= ui.Super
				}
				if bits&8 != 0 {
					mods |= ui.Shift
				}
				m := mods
				s.recorder.OnShortcut(c, m, key, func() {
					if s.Recording == "" {
						return
					}
					if key == ui.KeyEscape && m == 0 {
						s.SetRecording("")
						return
					}
					parts := []string{}
					if m&ui.Cmd != 0 {
						parts = append(parts, "cmd")
					}
					if ui.Cmd != ui.Ctrl && m&ui.Ctrl != 0 {
						parts = append(parts, "ctrl")
					}
					if m&ui.Alt != 0 {
						parts = append(parts, "alt")
					}
					if ui.Cmd != ui.Super && m&ui.Super != 0 {
						parts = append(parts, "cmd")
					}
					if m&ui.Shift != 0 {
						parts = append(parts, "shift")
					}
					parts = append(parts, name)
					recID := s.Recording
					combo := strings.Join(parts, "+")
					s.SetRecording("")
					sp.Set(recID, combo)
					s.host.PreferencesChanged()
					s.SyncMenu()
				})
			}
		}
		return
	}
	s.EnsureCompiled()
	cc := s.CacheForContext(c.Services())
	for _, entry := range cc.entries {
		c.OnWindowShortcut(entry.mods, entry.key, entry.fn)
	}
	if cc.extraFn != nil {
		c.OnWindowShortcut(ui.Cmd, ui.KeyEqual, cc.extraFn)
	}
}

// ConfigurationMenu renders the shortcuts settings action menu button.
func (s *Controller) ConfigurationMenu(c *ui.Context) {
	_, p, _ := s.host.ApplyTheme(c)
	tx := locales.In(s.host.EffectiveLocale(c))
	sp := &s.host.Prefs().Shortcuts
	btn := kit.SettingsIconButton(c, "shortcuts-configuration", p, tx.ShortcutsConfigButton(), kit.SettingsIcon).
		Tooltip(tx.ShortcutsConfigButton())
	resetIc := kit.AgentResetIcon
	items := []MenuActionItem{
		{
			Label:       tx.ShortcutsResetRecorded(),
			Icon:        &resetIc,
			Destructive: true,
			Run: func() {
				s.SetRecording("")
				if len(sp.Recorded) == 0 {
					s.host.ActionBlockedToast(tx.ShortcutsResetRecorded(), tx.ShortcutsResetBlocked())
					return
				}
				sp.Recorded = map[string]string{}
				sp.Order = nil
				s.host.PreferencesChanged()
				s.SyncMenu()
			},
		},
	}
	s.host.BindConfigurationMenuButton(c, p, btn, "shortcuts-configuration-sheet", tx.ShortcutsConfigButton(), items)
}

// RenderSettings renders the searchable shortcuts settings list and recorder rows.
func (s *Controller) RenderSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	t := c.Theme()
	_, _, _, searchBg, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	locale := s.host.EffectiveLocale(c)
	tx := locales.In(locale)
	sp := s.host.Prefs().Shortcuts
	ui.Column(c.Key("shortcut-settings")).Gap(0).Children(func() {
		ui.Row(c).FillWidth().Height(32).Radius(8).Padding(0, 10).Gap(7).AlignItems(ui.Center).
			Background(searchBg).Border(1, t.Text.Alpha(.11)).Children(func() {
			kit.SearchIcon.StandardView(c, p.Muted)
			ui.TextInput(c.Key("shortcut-filter"), &s.Query).Label(tx.ShortcutsFilterLabel()).
				Placeholder(tx.ShortcutsFilterPlaceholder()).FontSize(12.5).Grow(1).MinWidth(0).
				Background(ui.Color{}).Border(0, ui.Color{}).Padding(0).OnChange(s.CancelRecording)
			if s.Query != "" {
				clr := ui.ButtonBase(c.Key("shortcut-filter-clear")).Size(18, 18).Radius(9).Center().Label(tx.SettingsClearSearch())
				if clr.Hovered() {
					clr.Background(t.Text.Alpha(.10))
				}
				clr.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
				clr.OnClick(func() {
					s.Query = ""
					s.CancelRecording()
				})
			}
		})
		intro := tx.ShortcutsIntro()
		if runtime.GOOS != "darwin" && runtime.GOOS != "ios" {
			intro = tx.ShortcutsIntroCtrl()
		}
		kit.SettingsFootnote(c, p, intro)
		actions := SortedIn(sp, s.Query, locale)
		actions = slices.DeleteFunc(actions, func(action Action) bool {
			return !Supported(action.ID) || action.RequiredArguments
		})
		if len(actions) == 0 {
			kit.SettingsCardGap(c)
			kit.SettingsCard(c, card, func() {
				ui.Row(c).Padding(24, 0).Center().Children(func() {
					ui.Text(c, tx.ShortcutsNoMatches()).FontSize(13).TextColor(p.Muted)
				})
			})
		}
		for start := 0; start < len(actions); {
			end := start + 1
			for end < len(actions) && actions[end].Category == actions[start].Category {
				end++
			}
			rows := actions[start:end]
			ui.Column(c.Key("group-" + rows[0].ID)).Gap(0).Children(func() {
				kit.SettingsHeading(c, p, CategoryTitle(tx, rows[0].Category))
				kit.SettingsCard(c, card, func() {
					for i, action := range rows {
						if i > 0 {
							kit.SettingsRule(c, p)
						}
						s.shortcutRow(c, p, trackColor, action)
					}
				})
				if rows[0].Category == "Global" {
					kit.SettingsFootnote(c, p, tx.ShortcutsGlobalUnavailable())
				}
			})
			start = end
		}
		kit.SettingsFootnote(c, p, tx.ShortcutsFooterNote())
	})
}

func (s *Controller) shortcutRow(c *ui.Context, p kit.Palette, trackColor ui.Color, action Action) {
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := kit.SettingsSurfacesFor(t)
	locale := s.host.EffectiveLocale(c)
	tx := locales.In(locale)
	actionTitle := ActionTitle(locale, action)
	sp := &s.host.Prefs().Shortcuts
	services := c.Services()
	key := Key(*sp, action.ID)
	ui.Column(c.Key(action.ID)).Children(func() {
		ui.Row(c).MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(6, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			title := ui.Text(c, actionTitle).FontSize(13).TextColor(p.Text).Grow(1).MinWidth(0)
			if !Supported(action.ID) {
				title.Tooltip(UnavailableReason(tx, action.ID))
			}
			if action.RequiredArguments {
				ui.Box(c).Size(24, 24).Center().Tooltip(tx.ShortcutsArgsUnavailable()).Children(func() {
					kit.InfoIcon.StandardView(c, p.Muted)
				})
				return
			}
			if s.Recording == action.ID {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Button(c.Key("capture-"+action.ID), tx.ShortcutsTypeShortcut()).Bind(&s.recorder).OnUnmount(func() {
						if s.Recording == action.ID {
							s.CancelRecording()
							services.Invalidate()
						}
					}).AutoFocus().Label(tx.ShortcutsRecordKeysLabel()).FontSize(12).MinWidth(132).Height(26).Radius(7).Padding(0, 10).
						Background(p.Accent.Alpha(.14)).TextColor(p.Accent).Border(1, p.Accent)
					ui.Button(c.Key("cancel-"+action.ID), "↶").Label(tx.ShortcutsCancelRecording()).
						FontSize(13).Padding(0).Size(26, 26).Radius(7).
						Background(trackColor).TextColor(p.Text).Border(1, t.Text.Alpha(.12)).
						OnClick(func() { s.SetRecording("") })
					ui.Button(c.Key("remove-"+action.ID), "×").Label(tx.ShortcutsRemoveLabel(actionTitle)).
						FontSize(13).Padding(0).Size(26, 26).Radius(7).
						Background(trackColor).TextColor(p.Text).Border(1, t.Text.Alpha(.12)).
						Disabled(key == "").OnClick(func() {
						actID := action.ID
						s.SetRecording("")
						sp.Set(actID, "")
						s.host.PreferencesChanged()
						s.SyncMenu()
					})
				})
			} else {
				text := Display(key)
				label := tx.ShortcutsChangeLabel(actionTitle)
				btnBg := trackColor
				btnBorder := t.Text.Alpha(.14)
				btnFg := p.Text
				if text == "" {
					text = tx.ShortcutsRecordButton()
					label = tx.ShortcutsRecordLabel(actionTitle)
					btnBg = kit.SettingsButtonFill(t, segmentColor, false, false)
					btnBorder = t.Text.Alpha(.12)
					btnFg = p.Muted
				}
				button := ui.Button(c.Key("record-"+action.ID), text).Label(label).
					FontSize(12).MinWidth(118).Height(26).Radius(7).Padding(0, 10).
					Background(btnBg).TextColor(btnFg).Border(1, btnBorder).
					Disabled(!Supported(action.ID)).OnClick(func() { s.SetRecording(action.ID) })
				if !Supported(action.ID) {
					button.Tooltip(UnavailableReason(tx, action.ID))
				}
			}
		})
		if winnerID := Winner(*sp, key); key != "" && winnerID != action.ID {
			winnerTitle := winnerID
			if wa, ok := ActionByID(winnerID); ok {
				winnerTitle = ActionTitle(locale, wa)
			}
			ui.Text(c, tx.ShortcutsConflict(winnerTitle)).FontSize(11.5).TextColor(p.Warning).Padding(0, 0, 8, 0)
		}
	})
}

// SettingsMenuItem retains the native Settings menu item so edited bindings update
// both its visible key equivalent and AppKit shortcut dispatch.
func (s *Controller) SettingsMenuItem() *mygo.MenuItem {
	item := &mygo.MenuItem{
		ID:          "settings",
		Label:       s.host.Messages().SettingsEllipsis(),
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
			if item.ID != "settings" && (item.ID == "screensaver" || item.ID == "usage" || item.ID == "check-updates" || item.ID == ClosePaneMenuItemID || item.Accelerator != "") {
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

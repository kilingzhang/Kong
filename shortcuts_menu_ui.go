package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/locales"
	"runtime"
	"slices"
	"strings"
)

func (a *app) registerShortcuts(c *ui.Context) {
	s := &a.subsystems.shortcuts
	if s.recording != "" {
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
					if s.recording == "" {
						return
					}
					if key == ui.KeyEscape && m == 0 {
						a.setShortcutRecording("")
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
					recID := s.recording
					combo := strings.Join(parts, "+")
					a.setShortcutRecording("")
					a.prefs.Shortcuts.Set(recID, combo)
					a.preferencesChanged()
					a.syncShortcutMenu()
				})
			}
		}
		return
	}
	a.ensureCompiledShortcuts(s)
	cc := a.shortcutCacheForContext(s, c.Services())
	for _, entry := range cc.entries {
		c.OnWindowShortcut(entry.mods, entry.key, entry.fn)
	}
	if cc.extraFn != nil {
		c.OnWindowShortcut(ui.Cmd, ui.KeyEqual, cc.extraFn)
	}
}

func (a *app) shortcutConfigurationMenu(c *ui.Context) {
	_, p, _ := a.applyTheme(c)
	tx := a.tx(c)
	btn := kit.SettingsIconButton(c, "shortcuts-configuration", p, tx.ShortcutsConfigButton(), kit.SettingsIcon).
		Tooltip(tx.ShortcutsConfigButton())
	resetIc := kit.AgentResetIcon
	items := []phoneActionSheetItem{
		{
			label:       tx.ShortcutsResetRecorded(),
			icon:        &resetIc,
			destructive: true,
			run: func() {
				a.setShortcutRecording("")
				if len(a.prefs.Shortcuts.Recorded) == 0 {
					a.actionBlockedToast(tx.ShortcutsResetRecorded(), tx.ShortcutsResetBlocked())
					return
				}
				a.prefs.Shortcuts.Recorded = map[string]string{}
				a.prefs.Shortcuts.Order = nil
				a.preferencesChanged()
				a.syncShortcutMenu()
			},
		},
	}
	if kit.IsPhoneWorkspace(c) && a.useTouchUI(c) {
		a.attachAdaptiveMenuButton(c, p, btn, "shortcuts-configuration-sheet", tx.ShortcutsConfigButton(), items)
		return
	}
	btn.PopoverMenuButton(func(m *ui.Menu) {
		populateUIMenuFromActions(m, items)
	})
}

func (a *app) shortcutSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	t := c.Theme()
	_, _, _, searchBg, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	locale := a.effectiveLocale(c)
	tx := locales.In(locale)
	s := &a.subsystems.shortcuts
	ui.Column(c.Key("shortcut-settings")).Gap(0).Children(func() {
		ui.Row(c).FillWidth().Height(32).Radius(8).Padding(0, 10).Gap(7).AlignItems(ui.Center).
			Background(searchBg).Border(1, t.Text.Alpha(.11)).Children(func() {
			kit.SearchIcon.StandardView(c, p.Muted)
			ui.TextInput(c.Key("shortcut-filter"), &s.query).Label(tx.ShortcutsFilterLabel()).
				Placeholder(tx.ShortcutsFilterPlaceholder()).FontSize(12.5).Grow(1).MinWidth(0).
				Background(ui.Color{}).Border(0, ui.Color{}).Padding(0).OnChange(a.cancelShortcutRecording)
			if s.query != "" {
				clr := ui.ButtonBase(c.Key("shortcut-filter-clear")).Size(18, 18).Radius(9).Center().Label(tx.SettingsClearSearch())
				if clr.Hovered() {
					clr.Background(t.Text.Alpha(.10))
				}
				clr.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
				clr.OnClick(func() {
					s.query = ""
					a.cancelShortcutRecording()
				})
			}
		})
		intro := tx.ShortcutsIntro()
		if runtime.GOOS != "darwin" {
			intro = tx.ShortcutsIntroCtrl()
		}
		kit.SettingsFootnote(c, p, intro)
		actions := shortcutSortedIn(a.prefs.Shortcuts, s.query, locale)
		actions = slices.DeleteFunc(actions, func(action shortcutAction) bool {
			return !shortcutSupported(action.ID) || action.RequiredArguments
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
				kit.SettingsHeading(c, p, shortcutCategoryTitle(tx, rows[0].Category))
				kit.SettingsCard(c, card, func() {
					for i, action := range rows {
						if i > 0 {
							kit.SettingsRule(c, p)
						}
						a.shortcutRow(c, p, trackColor, action)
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

func (a *app) shortcutRow(c *ui.Context, p kit.Palette, trackColor ui.Color, action shortcutAction) {
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := kit.SettingsSurfacesFor(t)
	locale := a.effectiveLocale(c)
	tx := locales.In(locale)
	actionTitle := shortcutActionTitle(locale, action)
	s := &a.subsystems.shortcuts
	services := c.Services()
	key := shortcutKey(a.prefs.Shortcuts, action.ID)
	ui.Column(c.Key(action.ID)).Children(func() {
		ui.Row(c).MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(6, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			title := ui.Text(c, actionTitle).FontSize(13).TextColor(p.Text).Grow(1).MinWidth(0)
			if !shortcutSupported(action.ID) {
				title.Tooltip(shortcutUnavailableReason(tx, action.ID))
			}
			if action.RequiredArguments {
				ui.Box(c).Size(24, 24).Center().Tooltip(tx.ShortcutsArgsUnavailable()).Children(func() {
					kit.InfoIcon.StandardView(c, p.Muted)
				})
				return
			}
			if s.recording == action.ID {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Button(c.Key("capture-"+action.ID), tx.ShortcutsTypeShortcut()).Bind(&s.recorder).OnUnmount(func() {
						if s.recording == action.ID {
							a.cancelShortcutRecording()
							services.Invalidate()
						}
					}).AutoFocus().Label(tx.ShortcutsRecordKeysLabel()).FontSize(12).MinWidth(132).Height(26).Radius(7).Padding(0, 10).
						Background(p.Accent.Alpha(.14)).TextColor(p.Accent).Border(1, p.Accent)
					ui.Button(c.Key("cancel-"+action.ID), "↶").Label(tx.ShortcutsCancelRecording()).
						FontSize(13).Padding(0).Size(26, 26).Radius(7).
						Background(trackColor).TextColor(p.Text).Border(1, t.Text.Alpha(.12)).
						OnClick(func() { a.setShortcutRecording("") })
					ui.Button(c.Key("remove-"+action.ID), "×").Label(tx.ShortcutsRemoveLabel(actionTitle)).
						FontSize(13).Padding(0).Size(26, 26).Radius(7).
						Background(trackColor).TextColor(p.Text).Border(1, t.Text.Alpha(.12)).
						Disabled(key == "").OnClick(func() {
						actID := action.ID
						a.setShortcutRecording("")
						a.prefs.Shortcuts.Set(actID, "")
						a.preferencesChanged()
						a.syncShortcutMenu()
					})
				})
			} else {
				text := shortcutDisplay(key)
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
					Disabled(!shortcutSupported(action.ID)).OnClick(func() { a.setShortcutRecording(action.ID) })
				if !shortcutSupported(action.ID) {
					button.Tooltip(shortcutUnavailableReason(tx, action.ID))
				}
			}
		})
		if winnerID := shortcutWinner(a.prefs.Shortcuts, key); key != "" && winnerID != action.ID {
			winnerTitle := winnerID
			if wa, ok := shortcutActionByID(winnerID); ok {
				winnerTitle = shortcutActionTitle(locale, wa)
			}
			ui.Text(c, tx.ShortcutsConflict(winnerTitle)).FontSize(11.5).TextColor(p.Warning).Padding(0, 0, 8, 0)
		}
	})
}

// settingsMenuItem retains the real native menu item so edited bindings update
// both its visible key equivalent and AppKit shortcut dispatch.
func (a *app) settingsMenuItem() *mygo.MenuItem {
	item := &mygo.MenuItem{ID: "settings", Label: a.msg().SettingsEllipsis(), Accelerator: a.settingsMenuAccelerator(), Click: func(_ *mygo.MenuItem, _ *mygo.Window) { a.openSettings() }}
	a.subsystems.shortcuts.menu = item
	return item
}

func (a *app) settingsMenuAccelerator() string { return a.shortcutMenuAccelerator("client.settings") }

func (a *app) shortcutMenuAccelerator(id string) string {
	if a.subsystems.shortcuts.recording != "" {
		return ""
	}
	key := shortcutKey(a.prefs.Shortcuts, id)
	if shortcutExecutableWinner(a.prefs.Shortcuts, key) != id {
		return ""
	}
	if _, _, ok := parseShortcut(key); !ok {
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

// closePaneMenuItemID names File > Close Pane, the item that binds
// client.close, as the native Close role did before.
const closePaneMenuItemID = "close-pane"

type shortcutNativeKey struct {
	item        *mygo.MenuItem
	accelerator string
}

func (a *app) attachShortcutMenu(menu *mygo.Menu) *mygo.Menu {
	a.subsystems.shortcuts.nativeKeys = nil
	var visit func([]*mygo.MenuItem)
	visit = func(items []*mygo.MenuItem) {
		for _, item := range items {
			if item.ID != "settings" && (item.ID == "screensaver" || item.ID == "usage" || item.ID == "check-updates" || item.ID == closePaneMenuItemID || item.Accelerator != "") {
				a.subsystems.shortcuts.nativeKeys = append(a.subsystems.shortcuts.nativeKeys, shortcutNativeKey{item, item.Accelerator})
			}
			visit(item.Submenu)
		}
	}
	visit(menu.Items())
	a.syncShortcutMenu()
	return menu
}

func (a *app) syncShortcutMenu() {
	if item := a.subsystems.shortcuts.menu; item != nil {
		item.SetAccelerator(a.settingsMenuAccelerator())
	}
	for _, native := range a.subsystems.shortcuts.nativeKeys {
		key := native.accelerator
		if native.item.Role == mygo.RoleClose || native.item.ID == closePaneMenuItemID {
			native.item.SetAccelerator(a.shortcutMenuAccelerator("client.close"))
			continue
		}
		if native.item.Role == mygo.RoleToggleFullScreen {
			native.item.SetAccelerator(a.shortcutMenuAccelerator("client.window.fullscreen.toggle"))
			continue
		}
		if native.item.ID == "screensaver" {
			native.item.SetAccelerator(a.shortcutMenuAccelerator("client.screensaver"))
			continue
		}
		if native.item.ID == "check-updates" {
			native.item.SetAccelerator(a.shortcutMenuAccelerator("client.update.check"))
			continue
		}
		if native.item.ID == "usage" {
			native.item.SetAccelerator(a.shortcutMenuAccelerator("client.usage.open"))
			continue
		}
		if a.subsystems.shortcuts.recording != "" {
			key = ""
		} else {
			normalized := prefs.NormalizeShortcut(strings.ReplaceAll(strings.ToLower(key), "cmdorctrl", "cmd"))
			if winner := shortcutExecutableWinner(a.prefs.Shortcuts, normalized); winner != "" && shortcutPriority(a.prefs.Shortcuts, winner) < 20000 {
				key = ""
			}
		}
		native.item.SetAccelerator(key)
	}
}

func (a *app) setShortcutRecording(id string) {
	if id != "" && !shortcutSupported(id) {
		return
	}
	a.subsystems.shortcuts.recording = id
	a.syncShortcutMenu()
}

// cancelShortcutRecording must run when the Settings window closes. It is
// safe to call more than once and restores native accelerators immediately.
func (a *app) cancelShortcutRecording() {
	if a.subsystems.shortcuts.recording == "" {
		return
	}
	a.subsystems.shortcuts.recording = ""
	a.syncShortcutMenu()
}

// shortcutSettingsDidNavigate must run after settings navigation or history.
func (a *app) shortcutSettingsDidNavigate() {
	if a.settings.Nav.Selected != settingsui.CategoryIndex("general") || a.settings.Nav.Subpage != "shortcuts" {
		a.cancelShortcutRecording()
	}
}

func (a *app) windowSupportsFullScreen(target *mygo.Window) bool {
	return target != nil && target != a.winLifecycle.settingsWin && target != a.settings.ThemeEditor.Editor
}

type shortcutWindow interface {
	IsDestroyed() bool
	Close()
	ToggleFullScreen()
	Invalidate()
}

// closeFocusedPane closes the active tab of a focused Right Panel (closing the
// Right Panel itself when its last tab closes), or closes the pane that has the
// focus in the active workspace window, and the workspace window with it when
// that was its last pane. It reports whether something closed: the last pane of
// the only window stays, so the caller closes that window instead.
func (a *app) closeFocusedPane() bool {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil || win.FocusedBlockID == "" {
		return false
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk != nil && blk.Kind == blockKindRightPanel && a.closeActiveRightPanelSurface(blk.ID) {
		return true
	}
	// Never close the sole draft primary chat pane and leave an orphaned Right Panel behind.
	if blk != nil && blk.Kind == blockKindAgentChat && !a.isCompanionBlock(blk) && blk.SessionID == "" && a.countPrimaryChatBlocksInWindow(win) == 1 {
		if rpBlk := a.findOwnedRightPanelBlock(win, blk); rpBlk != nil {
			if a.closeActiveRightPanelSurface(rpBlk.ID) {
				return true
			}
			if wl.closeBlock(rpBlk.ID) {
				win.FocusedBlockID = blk.ID
				a.syncAgentAttachments()
				a.recordWorkspaceNav()
				a.invalidateAllWindows()
				return true
			}
		}
	}
	isSideChat := blk != nil && (len(blk.SideChatTabs) > 0 || (blk.Kind == blockKindRightPanel && a.rightPanelHasSideChat(blk.ID)))
	if blk != nil && !isSideChat {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			isSideChat = sess.IsHiddenChild()
		}
	}
	if isSideChat {
		if !a.closeSideChatPaneBlock(blk) {
			return false
		}
	} else if !wl.closeBlock(win.FocusedBlockID) {
		return false
	} else {
		a.syncAgentAttachments()
	}
	a.recordWorkspaceNav()
	a.invalidateAllWindows()
	return true
}

// performCloseShortcut is Close (⌘W): the main window loses its focused
// pane first, and closes itself only once that was the last one. Windows
// of their own, as Settings and the theme editor, close whole.
func (a *app) performCloseShortcut(target *mygo.Window) bool {
	if target == nil || target.IsDestroyed() {
		return false
	}
	if target == a.win && a.usage.open {
		if a.usage.dialogs.priceDialogOpen {
			a.usage.dialogs.priceDialogOpen = false
			a.invalidateAllWindows()
			return true
		}
		if a.usage.dialogs.modelDialogOpen {
			a.usage.dialogs.modelDialogOpen = false
			a.invalidateAllWindows()
			return true
		}
		a.closeUsage()
		return true
	}
	if target == a.win && a.closeFocusedPane() {
		return true
	}
	return performShortcutWindowAction("client.close", target)
}

func performShortcutWindowAction(id string, target shortcutWindow) bool {
	if target == nil || target.IsDestroyed() {
		return false
	}
	switch id {
	case "client.window.close", "client.close":
		target.Close()
	case "client.window.fullscreen.toggle":
		target.ToggleFullScreen()
		target.Invalidate()
	default:
		return false
	}
	return true
}

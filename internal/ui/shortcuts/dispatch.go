package shortcuts

import (
	"maps"
	"runtime"
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// binding is a key of the window with the action it runs.
type binding struct {
	id   string
	mods ui.Modifiers
	key  ui.Key
}

type nativeMenuKey struct {
	item        *mygo.MenuItem
	accelerator string
}

// Controller owns shortcut filtering, recording, native menu sync, and dispatch.
type Controller struct {
	host       Host
	Query      string
	Recording  string
	menu       *mygo.MenuItem
	nativeKeys []nativeMenuKey

	// bindings are the keys the preferences of recorded and order give, and
	// round counts how often they changed.
	bindings []binding
	round    int
	recorded map[string]string
	order    []string
}

// New constructs a shortcuts Controller bound to host.
func New(host Host) *Controller {
	return &Controller{host: host}
}

// DisplayFor returns the localized display string for action id only when id currently owns its key.
func (s *Controller) DisplayFor(id string) string {
	p := s.host.Prefs().Shortcuts
	key := Key(p, id)
	if key == "" || ExecutableWinner(p, key) != id {
		return ""
	}
	return Display(key)
}

// Execute dispatches a shortcut action by ID and reports whether it was handled.
func (s *Controller) Execute(id string) bool {
	if handled, ok := s.executeClientControl(id); ok {
		return handled
	}
	if handled, ok := s.executeWorkspaceTab(id); ok {
		return handled
	}
	if handled, ok := s.executePane(id); ok {
		return handled
	}
	return false
}

func (s *Controller) executeClientControl(id string) (bool, bool) {
	p := s.host.Prefs()
	switch id {
	case "client.settings":
		s.host.OpenSettings()
	case "client.diagnostics":
		s.host.OpenDiagnosticsSettings()
	case "client.shortcuts.edit":
		s.host.OpenShortcutsSettings()
	case "client.sidebar.toggle":
		s.host.ToggleSidebar()
	case "client.sections.toggle":
		s.host.ToggleSideColumn()
	case "client.sidebar.filter.focus":
		return s.host.FocusSidebarSearch(), true
	case "client.navigation.back":
		return s.host.NavigateHistory(-1), true
	case "client.navigation.forward":
		return s.host.NavigateHistory(1), true
	case "session.new":
		s.host.TriggerNewSession()
	case "session.pin":
		return s.host.ToggleActiveOrSelectedPin(), true
	case "session.settle":
		return s.host.SettleActiveOrSelectedSession(), true
	case "session.next_attention":
		return s.host.JumpNextAttentionSession(), true
	case "session.decision_deck":
		return s.host.ToggleDecisionDeck(), true
	case "session.overview":
		s.host.ToggleSessionOverview()
	case "bots.apps":
		s.host.OpenBotApps()
	case "client.tasks.show":
		s.host.ShowTasks()
	case "client.tasks.copy_name":
		return s.host.CopyTaskName(), true
	case "client.tasks.delete":
		return s.host.DeleteTask(), true
	case "session.switch":
		s.host.ToggleQuickPalette(false)
	case "client.palette.toggle":
		s.host.ToggleQuickPalette(true)
	case "client.close":
		// Close targets the window that received the keyboard. In particular,
		// a shortcut from Settings must never close the main window.
		target := mygo.FocusedWindow()
		if target == nil {
			return false, true
		}
		return s.PerformCloseShortcut(target), true
	case "client.window.close", "client.window.fullscreen.toggle":
		// Window commands target the window that received the keyboard. In
		// particular, a shortcut from Settings must never close the main window.
		target := mygo.FocusedWindow()
		if target == nil {
			return false, true
		}
		if id == "client.window.fullscreen.toggle" && !s.WindowSupportsFullScreen(target) {
			return false, true
		}
		return PerformWindowAction(id, target), true
	case "client.screensaver":
		s.host.ToggleScreensaver()
	case "client.layout_guides.toggle":
		s.host.ToggleLayoutGuides()
	case "client.update.check":
		s.host.CheckUpdatesInteractive(mygo.FocusedWindow())
	case "client.update.install", "client.update.accept":
		s.host.AcceptOrInstallUpdate(mygo.FocusedWindow())
	case "client.update.accept_when_idle":
		s.host.AcceptUpdateWhenIdle(mygo.FocusedWindow())
	case "client.update.status":
		s.host.ShowUpdateStatus()
	case "client.creation.open":
		if runtime.GOOS != "darwin" {
			return false, true
		}
		s.host.CreationOpenSession(false)
	case "client.creation.workshop":
		if runtime.GOOS != "darwin" {
			return false, true
		}
		s.host.CreationOpenWorkshop()
	case "client.usage.open":
		s.host.UsageToggle()
	case "client.find.open":
		return s.host.HandleFindShortcut("open"), true
	case "client.find.next":
		return s.host.HandleFindShortcut("next"), true
	case "client.find.previous":
		return s.host.HandleFindShortcut("prev"), true
	case "client.font.increase":
		if s.fontShortcutTargetsTerminal() {
			p.Terminal.FontSize = min(32, p.Terminal.FontSize+1)
		} else {
			p.Interface.FontSize = min(20, s.host.ContentFontSizeFloat()+1)
		}
		s.host.PreferencesChanged()
	case "client.font.decrease":
		if s.fontShortcutTargetsTerminal() {
			p.Terminal.FontSize = max(9, p.Terminal.FontSize-1)
		} else {
			p.Interface.FontSize = max(12, s.host.ContentFontSizeFloat()-1)
		}
		s.host.PreferencesChanged()
	case "client.font.reset":
		if s.fontShortcutTargetsTerminal() {
			p.Terminal.FontSize = 13
		} else {
			p.Interface.FontSize = 14
			p.Interface.UIScale = 100
		}
		s.host.PreferencesChanged()
	default:
		return false, false
	}
	return true, true
}

func (s *Controller) executeWorkspaceTab(id string) (bool, bool) {
	switch id {
	case "client.tab.new":
		return s.host.TabNew(), true
	case "client.tab.close":
		return s.host.TabClose(), true
	case "client.tab.close_others":
		return s.host.TabCloseOthers(), true
	case "client.tab.next":
		if s.host.CycleRightPanelSurface(1) {
			return true, true
		}
		return s.host.CycleWorkspaceTab(1), true
	case "client.tab.previous":
		if s.host.CycleRightPanelSurface(-1) {
			return true, true
		}
		return s.host.CycleWorkspaceTab(-1), true
	default:
		return false, false
	}
}

func (s *Controller) executePane(id string) (bool, bool) {
	switch id {
	case "pane.split.left":
		return s.host.SplitPane("left"), true
	case "pane.split.right":
		return s.host.SplitPane("right"), true
	case "pane.split.up":
		return s.host.SplitPane("up"), true
	case "pane.split.down":
		return s.host.SplitPane("down"), true
	case "pane.split.auto":
		return s.host.SplitPane("auto"), true
	case "pane.focus.left":
		return s.host.FocusPane("left"), true
	case "pane.focus.right":
		return s.host.FocusPane("right"), true
	case "pane.focus.up":
		return s.host.FocusPane("up"), true
	case "pane.focus.down":
		return s.host.FocusPane("down"), true
	case "pane.float":
		return s.host.FloatFocusedPane(), true
	case "pane.new_floating":
		s.host.NewFloatingPane()
	case "pane.minimize_floating":
		return s.host.MinimizeFocusedFloating(), true
	case "pane.minimize_all_floating":
		return s.host.MinimizeAllFloating(), true
	case "pane.zoom":
		return s.host.ZoomFocusedPane(), true
	case "pane.toggle_terminal":
		return s.host.ToggleTerminalSplit(), true
	case "pane.toggle_changes":
		return s.host.ToggleRightPanel(), true
	case "pane.close":
		return s.host.CloseFocusedPane(), true
	case "pane.close_others":
		return s.host.CloseOtherPanes(), true
	case "pane.balance":
		return s.host.BalanceActiveWindow(), true
	case "pane.golden_ratio":
		ok := s.host.ApplyGoldenRatio()
		if ok {
			s.host.RefreshMain()
		}
		return ok, true
	case "pane.copy_id", "pane.paste", "pane.copy", "pane.select_all":
		return s.host.HasActiveTerminalBlock(), true
	default:
		return false, false
	}
	return true, true
}

func (s *Controller) fontShortcutTargetsTerminal() bool {
	if s.host.IsToolsCategoryActive() {
		return true
	}
	return s.host.HasActiveTerminalBlock()
}

// Bindings are the keys that run an action now, with a number that changes
// when they do.
func (s *Controller) Bindings() ([]binding, int) {
	sp := &s.host.Prefs().Shortcuts
	if s.round > 0 && maps.Equal(s.recorded, sp.Recorded) && slices.Equal(s.order, sp.Order) {
		return s.bindings, s.round
	}
	s.round++
	s.recorded, s.order = maps.Clone(sp.Recorded), slices.Clone(sp.Order)
	s.bindings = nil
	for _, action := range Actions {
		key := Key(*sp, action.ID)
		if !Supported(action.ID) || ExecutableWinner(*sp, key) != action.ID {
			continue
		}
		if mods, k, ok := Parse(key); ok {
			s.bindings = append(s.bindings, binding{action.ID, mods, k})
		}
	}
	// Cmd+Shift+= makes text larger, and so does Cmd+= while it is free: the
	// same key without reaching for Shift.
	if Key(*sp, "client.font.increase") == "cmd+shift+=" && ExecutableWinner(*sp, "cmd+=") == "" {
		s.bindings = append(s.bindings, binding{"client.font.increase", ui.Cmd, ui.KeyEqual})
	}
	return s.bindings, s.round
}

// press runs action id for a key pressed in window c.
func (s *Controller) press(c *ui.Context, id string) {
	switch id {
	case "client.version.copy":
		c.WriteClipboard(s.host.VersionClipboardText(s.host.Tx().ServerNotStarted()))
	case "client.debug.copy":
		c.WriteClipboard(s.host.DebugSummaryClipboardText())
	case "client.config.copy_path":
		c.WriteClipboard(s.host.ClientStateConfigPath())
	case "pane.copy_id":
		if block := s.host.FocusedBlockID(); block != "" {
			c.WriteClipboard(block)
		}
	case "pane.paste":
		s.host.PasteToActiveTerminal(c.Clipboard().Text)
	default:
		s.Execute(id)
	}
}

// WindowSupportsFullScreen reports whether target supports native fullscreen toggling.
func (s *Controller) WindowSupportsFullScreen(target *mygo.Window) bool {
	return target != nil && !s.host.IsAuxiliaryWindow(target)
}

// PerformCloseShortcut handles Close (Cmd/Ctrl+W): overlays and focused panes close before the window itself.
func (s *Controller) PerformCloseShortcut(target *mygo.Window) bool {
	if target == nil || target.IsDestroyed() {
		return false
	}
	if target == s.host.MainWindow() && s.host.UsageHandleCloseShortcut() {
		return true
	}
	if target == s.host.MainWindow() && s.host.CloseFocusedPane() {
		return true
	}
	return PerformWindowAction("client.close", target)
}

// PerformWindowAction applies close or fullscreen toggle to target when alive.
func PerformWindowAction(id string, target WindowTarget) bool {
	if target == nil || target.IsDestroyed() {
		return false
	}
	switch id {
	case "client.window.close", "client.close":
		target.Close()
	case "client.window.fullscreen.toggle":
		target.ToggleFullScreen()
	default:
		return false
	}
	return true
}

// SetNativeMenuChecked updates checked state on matching attached native menu items.
func (s *Controller) SetNativeMenuChecked(id string, checked bool) {
	for _, native := range s.nativeKeys {
		if native.item != nil && native.item.ID == id {
			native.item.SetChecked(checked)
		}
	}
}

package shortcuts

import (
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	prefs             prefs.Preferences
	shortcutsActive   bool
	toolsActive       bool
	hasActiveTerminal bool
	sidebarToggled    int
	prefChanges       int
	fullscreenTarget  *mygo.Window
	auxiliaryWindow   *mygo.Window
}

func (f *fakeHost) Prefs() *prefs.Preferences            { return &f.prefs }
func (f *fakeHost) Messages() locales.Messages           { return locales.In("en") }
func (f *fakeHost) EffectiveLocale(_ *ui.Context) string { return "en" }
func (f *fakeHost) PreferencesChanged()                  { f.prefChanges++ }
func (f *fakeHost) ApplyTheme(c *ui.Context) (*ui.Theme, kit.Palette, kit.UIMetrics) {
	return c.Theme(), kit.Colors(c.Theme().Dark), kit.Metrics(false)
}
func (f *fakeHost) MainWindow() *mygo.Window               { return f.fullscreenTarget }
func (f *fakeHost) IsAuxiliaryWindow(w *mygo.Window) bool  { return w == f.auxiliaryWindow }
func (f *fakeHost) IsToolsCategoryActive() bool            { return f.toolsActive }
func (f *fakeHost) IsShortcutsSubpageActive() bool         { return f.shortcutsActive }
func (f *fakeHost) OpenSettings()                          {}
func (f *fakeHost) OpenDiagnosticsSettings()               {}
func (f *fakeHost) OpenShortcutsSettings()                 {}
func (f *fakeHost) ToggleSideColumn()                      {}
func (f *fakeHost) ToggleSidebar()                         { f.sidebarToggled++ }
func (f *fakeHost) FocusSidebarSearch() bool               { return true }
func (f *fakeHost) NavigateHistory(_ int) bool             { return true }
func (f *fakeHost) TriggerNewSession()                     {}
func (f *fakeHost) ToggleActiveOrSelectedPin() bool        { return true }
func (f *fakeHost) SettleActiveOrSelectedSession() bool    { return true }
func (f *fakeHost) JumpNextAttentionSession() bool         { return true }
func (f *fakeHost) ToggleDecisionDeck() bool               { return true }
func (f *fakeHost) ToggleSessionOverview()                 {}
func (f *fakeHost) OpenBotApps()                           {}
func (f *fakeHost) ShowTasks()                             {}
func (f *fakeHost) TaskAtHand() bool                       { return false }
func (f *fakeHost) CopyTaskName() bool                     { return false }
func (f *fakeHost) DeleteTask() bool                       { return false }
func (f *fakeHost) ToggleQuickPalette(_ bool)              {}
func (f *fakeHost) ToggleScreensaver()                     {}
func (f *fakeHost) ToggleLayoutGuides()                    {}
func (f *fakeHost) CheckUpdatesInteractive(_ *mygo.Window) {}
func (f *fakeHost) AcceptOrInstallUpdate(_ *mygo.Window)   {}
func (f *fakeHost) AcceptUpdateWhenIdle(_ *mygo.Window)    {}
func (f *fakeHost) ShowUpdateStatus()                      {}
func (f *fakeHost) CreationOpenSession(_ bool)             {}
func (f *fakeHost) CreationOpenWorkshop()                  {}
func (f *fakeHost) UsageToggle()                           {}
func (f *fakeHost) UsageHandleCloseShortcut() bool         { return false }
func (f *fakeHost) VersionClipboardText(fb string) string  { return fb }
func (f *fakeHost) DebugSummaryClipboardText() string      { return "" }
func (f *fakeHost) ClientStateConfigPath() string          { return "" }
func (f *fakeHost) ActionBlockedToast(_, _ string)         {}
func (f *fakeHost) BindConfigurationMenuButton(_ *ui.Context, _ kit.Palette, _ ui.Element, _, _ string, _ []MenuActionItem) {
}
func (f *fakeHost) ContentFontSizeFloat() float64         { return 14 }
func (f *fakeHost) InvalidateAllWindows()                 {}
func (f *fakeHost) TabNew() bool                          { return true }
func (f *fakeHost) TabClose() bool                        { return false }
func (f *fakeHost) TabCloseOthers() bool                  { return false }
func (f *fakeHost) CycleRightPanelSurface(_ int) bool     { return false }
func (f *fakeHost) CycleWorkspaceTab(_ int) bool          { return false }
func (f *fakeHost) SplitPane(_ string) bool               { return true }
func (f *fakeHost) FocusPane(_ string) bool               { return true }
func (f *fakeHost) FloatFocusedPane() bool                { return true }
func (f *fakeHost) NewFloatingPane()                      {}
func (f *fakeHost) MinimizeFocusedFloating() bool         { return false }
func (f *fakeHost) MinimizeAllFloating() bool             { return false }
func (f *fakeHost) ZoomFocusedPane() bool                 { return true }
func (f *fakeHost) ToggleTerminalSplit() bool             { return true }
func (f *fakeHost) ToggleRightPanel() bool                { return true }
func (f *fakeHost) CloseFocusedPane() bool                { return false }
func (f *fakeHost) CloseOtherPanes() bool                 { return false }
func (f *fakeHost) BalanceActiveWindow() bool             { return true }
func (f *fakeHost) ApplyGoldenRatio() bool                { return false }
func (f *fakeHost) RefreshMain()                          {}
func (f *fakeHost) HasActiveTerminalBlock() bool          { return f.hasActiveTerminal }
func (f *fakeHost) PasteToActiveTerminal(_ func() string) {}
func (f *fakeHost) FocusedBlockID() string                { return "" }
func (f *fakeHost) HandleFindShortcut(_ string) bool      { return false }

func TestActionsCatalogAndResolution(t *testing.T) {
	t.Parallel()
	if len(Actions) != 71 {
		t.Fatalf("expected 71 bundled actions, got %d", len(Actions))
	}
	if !Supported("session.decision_deck") {
		t.Fatal("expected session.decision_deck supported")
	}
	if !Supported("session.overview") {
		t.Fatal("expected session.overview supported")
	}
	p := prefs.DefaultShortcutPreferences()
	p.Set("client.settings", "cmd+k")
	p.Set("client.sidebar.toggle", "cmd+k")
	if Winner(p, "cmd+k") != "client.sidebar.toggle" {
		t.Fatal("Winner precedence mismatch")
	}
	if ExecutableWinner(p, "cmd+k") != "client.sidebar.toggle" {
		t.Fatal("ExecutableWinner precedence mismatch")
	}
	p2 := prefs.DefaultShortcutPreferences()
	p2.Set("client.settings", "cmd+k")
	p2.Set("client.host.switch", "cmd+k")
	if Winner(p2, "cmd+k") != "client.settings" || ExecutableWinner(p2, "cmd+k") != "client.settings" {
		t.Fatal("stale removed action shadowed client.settings")
	}
	if got := SortedIn(p, "Toggle Sidebar", "en"); len(got) == 0 {
		t.Fatal("SortedIn failed to match Toggle Sidebar")
	}
	if _, _, ok := Parse("Command+Shift+K"); !ok {
		t.Fatal("Parse failed for Command+Shift+K")
	}
	if Display("cmd+k") == "" {
		t.Fatal("expected non-empty Display")
	}
}

func TestSessionOverviewDefaultKeyForNonDarwin(t *testing.T) {
	t.Parallel()
	action, ok := ActionByID("session.overview")
	if !ok {
		t.Fatal("session.overview action is missing")
	}
	macKey := DefaultKeyForOS(action, "darwin")
	windowsKey := DefaultKeyForOS(action, "windows")
	if windowsKey == macKey {
		t.Fatalf("Windows kept the macOS overview key %q", windowsKey)
	}
	if strings.Contains(windowsKey, "cmd") {
		t.Fatalf("Windows overview key uses Command: %q", windowsKey)
	}
}

func TestControllerRecordingMenuAndDispatch(t *testing.T) {
	t.Parallel()
	fh := &fakeHost{}
	fh.prefs.Shortcuts = prefs.DefaultShortcutPreferences()
	ctl := New(fh)

	item := ctl.SettingsMenuItem()
	if item.Accelerator != "CmdOrCtrl+," {
		t.Fatalf("default settings accelerator = %q", item.Accelerator)
	}
	ctl.SetRecording("client.sidebar.toggle")
	if item.Accelerator != "" {
		t.Fatalf("expected accelerator cleared while recording, got %q", item.Accelerator)
	}
	ctl.SettingsDidNavigate()
	if ctl.Recording != "" || item.Accelerator != "CmdOrCtrl+," {
		t.Fatalf("SettingsDidNavigate did not cancel recording and restore accelerator")
	}
	if !ctl.Execute("client.sidebar.toggle") || fh.sidebarToggled != 1 {
		t.Fatalf("Execute(client.sidebar.toggle) did not invoke host")
	}
	if !strings.Contains(ctl.DisplayFor("client.settings"), "K") && ctl.DisplayFor("client.settings") == "" {
		t.Fatal("expected DisplayFor(client.settings)")
	}
}

func TestSortedInKeepsCategoriesContiguous(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	prev := ""
	for _, a := range SortedIn(prefs.DefaultShortcutPreferences(), "", "en") {
		if a.Category == prev {
			continue
		}
		if seen[a.Category] {
			t.Fatalf("category %q appears in more than one run; the settings list would repeat its heading", a.Category)
		}
		seen[a.Category] = true
		prev = a.Category
	}
}

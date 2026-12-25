package shortcuts

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

// WindowTarget abstracts a native window for shortcut close and fullscreen operations.
type WindowTarget interface {
	IsDestroyed() bool
	Close()
	ToggleFullScreen()
	Invalidate()
}

// MenuActionItem describes a command rendered inside the shortcuts configuration popover or bottom sheet.
type MenuActionItem struct {
	Label       string
	Icon        *kit.IconRef
	Destructive bool
	Run         func()
}

// Host supplies application services, navigation, workspace mutations, and native hooks required by Controller.
type Host interface {
	Prefs() *prefs.Preferences
	Messages() locales.Messages
	EffectiveLocale(c *ui.Context) string
	PreferencesChanged()
	ApplyTheme(c *ui.Context) (*ui.Theme, kit.Palette, kit.UIMetrics)
	MainWindow() *mygo.Window
	IsAuxiliaryWindow(target *mygo.Window) bool
	IsToolsCategoryActive() bool
	IsShortcutsSubpageActive() bool

	OpenSettings()
	OpenDiagnosticsSettings()
	OpenShortcutsSettings()
	ToggleSidebar()
	ToggleSideColumn()
	FocusSidebarSearch() bool
	NavigateHistory(delta int) bool
	TriggerNewSession()
	ToggleActiveOrSelectedPin() bool
	SettleActiveOrSelectedSession() bool
	JumpNextAttentionSession() bool
	ToggleDecisionDeck() bool
	ToggleSessionOverview()
	// OpenBotApps opens Connect apps.
	OpenBotApps()
	// ShowTasks turns to the Tasks page. TaskAtHand says whether the page shows
	// and has a task the keys act on; CopyTaskName and DeleteTask act on it.
	ShowTasks()
	TaskAtHand() bool
	CopyTaskName() bool
	DeleteTask() bool
	ToggleQuickPalette(commandMode bool)
	ToggleScreensaver()
	ToggleLayoutGuides()
	CheckUpdatesInteractive(win *mygo.Window)
	AcceptOrInstallUpdate(win *mygo.Window)
	AcceptUpdateWhenIdle(win *mygo.Window)
	ShowUpdateStatus()
	CreationOpenSession(bool)
	CreationOpenWorkshop()
	UsageToggle()
	UsageHandleCloseShortcut() bool

	VersionClipboardText(fallback string) string
	DebugSummaryClipboardText() string
	ClientStateConfigPath() string
	ActionBlockedToast(title, body string)
	BindConfigurationMenuButton(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, items []MenuActionItem)
	ContentFontSizeFloat() float64
	InvalidateAllWindows()

	// Workspace, pane, terminal, and find callbacks
	TabNew() bool
	TabClose() bool
	TabCloseOthers() bool
	CycleRightPanelSurface(delta int) bool
	CycleWorkspaceTab(delta int) bool
	SplitPane(side string) bool
	FocusPane(dir string) bool
	FloatFocusedPane() bool
	NewFloatingPane()
	MinimizeFocusedFloating() bool
	MinimizeAllFloating() bool
	ZoomFocusedPane() bool
	ToggleTerminalSplit() bool
	ToggleRightPanel() bool
	CloseFocusedPane() bool
	CloseOtherPanes() bool
	BalanceActiveWindow() bool
	ApplyGoldenRatio() bool
	RefreshMain()
	HasActiveTerminalBlock() bool
	PasteToActiveTerminal(readClipboard func() string)
	FocusedBlockID() string
	HandleFindShortcut(op string) bool
}

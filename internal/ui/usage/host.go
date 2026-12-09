package usage

import (
	"context"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Host bridges internal/ui/usage to root application state, RPC transport,
// adaptive dialog styling, and window invalidation.
type Host interface {
	UsagePrefs() *prefs.UsagePreferences
	PreferencesChanged()
	Material() int
	MotionMode() kit.MotionMode
	MotionDisabled(c *ui.Context) bool
	PopoverSurface(t *ui.Theme, p kit.Palette) (bg, border ui.Color)
	UsesTouchUI(c *ui.Context) bool
	IsDesktopPlatform() bool
	EmbeddedVisible() bool
	ActivateEmbeddedHost() bool
	Viewport() kit.ViewportProfile
	EnsureViewport(c *ui.Context) kit.ViewportProfile
	TouchControlSize(c *ui.Context, base float32) float32
	GestureNavAnim(c *ui.Context) ui.Animation
	TouchHapticSelection(c *ui.Context)
	TouchHapticLight(c *ui.Context)
	Tx(c *ui.Context) locales.Messages
	Msg() locales.Messages
	FormatAppError(tx locales.Messages, err error) string
	PaletteOpen() bool
	DismissOffset() *ui.Point
	RefreshControl() *ui.RefreshState
	CloseCompactSidebar()
	ShowMainWindow()
	MobileToggleAppearance(c *ui.Context)
	OpenSettings()
	AnySessionRunning() bool
	OpenInternalBrowserURL(serverID, rawURL string)
	InvalidateAllWindows()
	MarkVisibleActiveSessionRead()
	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (bool, float32)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool
	AllHostIDs() []string
	HostReady(serverID string) (connected, connecting bool, errMsg string)
	ServerLabel(serverID string) string
	CallUsageRPC(ctx context.Context, hostID, method string, params, out any) error
	RunAsync(fn func())
	RunRPC(fn func())
	PublishUI(fn func())
}

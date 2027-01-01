package usage

import (
	"context"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Host bridges internal/ui/usage to root application state, RPC transport and
// window invalidation.
type Host interface {
	UsagePrefs() *prefs.UsagePreferences
	PreferencesChanged()
	Material() int
	PopoverSurface(t *ui.Theme, p kit.Palette) (bg, border s.Color)
	IsDesktopPlatform() bool
	EmbeddedVisible() bool
	ActivateEmbeddedHost() bool
	Viewport() kit.ViewportProfile
	Tx() locales.Messages
	FormatAppError(tx locales.Messages, err error) string
	PaletteOpen() bool
	CloseCompactSidebar()
	ShowMainWindow()
	MobileToggleAppearance()
	OpenSettings()
	AnySessionRunning() bool
	OpenInternalBrowserURL(serverID, rawURL string)
	InvalidateAllWindows()
	MarkVisibleActiveSessionRead()
	AllHostIDs() []string
	HostReady(serverID string) (connected, connecting bool, errMsg string)
	ServerLabel(serverID string) string
	CallUsageRPC(ctx context.Context, hostID, method string, params, out any) error
	RunAsync(fn func())
	RunRPC(fn func())
	PublishUI(fn func())
}

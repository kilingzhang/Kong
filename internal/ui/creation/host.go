package creation

import (
	"context"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// VirtualProjectID identifies the uninitialized Creative Workshop entry in
// project selectors before a Creation session is opened on disk.
const VirtualProjectID = agentproto.CreationVirtualProjectID

// PopoverButtonOpts describes a standard pill/action button inside Creation
// popovers without exposing root-internal theme tone structs.
type PopoverButtonOpts struct {
	Palette       kit.Palette
	Key           string
	Label         string
	Primary       bool
	Disabled      bool
	DisableMotion bool
	OnClick       func()
}

// Host bridges internal/ui/creation to the root shell, RPC gateway,
// workspace routing, settings navigation, and slot-respawn lifecycle.
type Host interface {
	LaunchSlot() string
	BootFallbackReason() string
	UpgradedFromSlot() string
	CoreBuildID() string
	StateDir() string
	ServerGen() uint64
	ServerConnected() bool
	GatewayAvailable() bool
	CreationModeEnabled() bool
	SetCreationModeEnabled(enabled bool, done func(error))
	RuntimeReady() bool
	WithMetalHUDLaunchEnv(env []string) []string

	CallLocalNode(ctx context.Context, method string, params, out any) error
	RunOnMain(fn func())
	ConnectServerAsync()

	Tx(c *ui.Context) locales.Messages
	Msg() locales.Messages
	InvalidateAllWindows()
	RecordLocalMutationAgentIndex(idx *agentproto.IndexSnapshot)
	SwitchToWorkspaceSession(sessionID, draft string)
	FirstCreationSessionTitle() string
	OpenMainWindow()
	OpenWorkshopSettings()
	RevealErrorInSettings()
	CloseSettingsSubpageAndWindow()
	OpenCreationPopoverOnFocusedPane()
	CloseCreationPopoverOnFocusedPane()
	HandleActivity(id, title, body, status string)
	ClearActivity(id string)

	SaveUISnapshot(path string) error
	DisconnectServerClient()
	StopLocalServerForce(ctx context.Context)
	AllowQuitAndExit()

	AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec
	ChatTones(t *ui.Theme, p kit.Palette) (secondary, tertiary, cardBorder ui.Color)
	PillMotionDisabled(c *ui.Context) bool
	HD2DEnergyScale(c *ui.Context) float32
	MonoFontFamily() string
	ScaledCardMonoFont(base float32) float32
	RenderNoticeBanner(c *ui.Context, p kit.Palette, key, status, msg string)
	StyleTrayFieldSurface(c *ui.Context, el ui.Element, dark bool, p kit.Palette)
	RenderPopoverActionButton(c *ui.Context, o PopoverButtonOpts)
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

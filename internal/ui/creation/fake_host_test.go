package creation

import (
	"context"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	launchSlot       string
	fallbackReason   string
	upgradedFromSlot string
	coreBuildID      string
	stateDir         string
	serverGen        uint64
	serverConnected  bool
	gatewayAvail     bool
	modeEnabled      bool
	runtimeReady     bool
	firstTitle       string
	rpcHandler       func(ctx context.Context, method string, params, out any) error
	invalidated      int
	openedWorkshop   int
	revealedErr      int
	openedPopover    int
	closedPopover    int
	disconnected     int
	stoppedServer    int
	allowedQuit      int
	savedSnapPath    string
	activities       []string
	cleared          []string
	agentMarkdown    func(c *ui.Context, opts AgentMarkdownOpts) ui.Element
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		coreBuildID:     "factory",
		gatewayAvail:    true,
		serverConnected: true,
	}
}

func (f *fakeHost) LaunchSlot() string         { return f.launchSlot }
func (f *fakeHost) BootFallbackReason() string { return f.fallbackReason }
func (f *fakeHost) UpgradedFromSlot() string   { return f.upgradedFromSlot }
func (f *fakeHost) CoreBuildID() string        { return f.coreBuildID }
func (f *fakeHost) StateDir() string           { return f.stateDir }
func (f *fakeHost) ServerGen() uint64          { return f.serverGen }
func (f *fakeHost) ServerConnected() bool      { return f.serverConnected }
func (f *fakeHost) GatewayAvailable() bool     { return f.gatewayAvail }
func (f *fakeHost) RuntimeReady() bool         { return f.runtimeReady }
func (f *fakeHost) CreationModeEnabled() bool  { return f.modeEnabled }
func (f *fakeHost) SetCreationModeEnabled(enabled bool, done func(error)) {
	f.modeEnabled = enabled
	done(nil)
}
func (f *fakeHost) WithMetalHUDLaunchEnv(e []string) []string {
	return append(append([]string(nil), e...), "MTL_HUD_ENABLED=0")
}

func (f *fakeHost) CallLocalNode(ctx context.Context, method string, params, out any) error {
	if f.rpcHandler != nil {
		return f.rpcHandler(ctx, method, params, out)
	}
	return nil
}

func (f *fakeHost) RunOnMain(fn func())                                     { fn() }
func (f *fakeHost) ConnectServerAsync()                                     {}
func (f *fakeHost) Tx(*ui.Context) locales.Messages                         { return locales.In("en") }
func (f *fakeHost) Msg() locales.Messages                                   { return locales.In("en") }
func (f *fakeHost) InvalidateAllWindows()                                   { f.invalidated++ }
func (f *fakeHost) RecordLocalMutationAgentIndex(*agentproto.IndexSnapshot) {}
func (f *fakeHost) SwitchToWorkspaceSession(string, string)                 {}
func (f *fakeHost) FirstCreationSessionTitle() string                       { return f.firstTitle }
func (f *fakeHost) OpenMainWindow()                                         {}
func (f *fakeHost) OpenWorkshopSettings()                                   { f.openedWorkshop++ }
func (f *fakeHost) RevealErrorInSettings()                                  { f.revealedErr++ }
func (f *fakeHost) CloseSettingsSubpageAndWindow()                          {}
func (f *fakeHost) OpenCreationPopoverOnFocusedPane()                       { f.openedPopover++ }
func (f *fakeHost) CloseCreationPopoverOnFocusedPane()                      { f.closedPopover++ }
func (f *fakeHost) HandleActivity(id, _, _, _ string) {
	f.activities = append(f.activities, id)
}
func (f *fakeHost) ClearActivity(id string) {
	f.cleared = append(f.cleared, id)
}
func (f *fakeHost) SaveUISnapshot(path string) error {
	f.savedSnapPath = path
	return nil
}
func (f *fakeHost) DisconnectServerClient()              { f.disconnected++ }
func (f *fakeHost) StopLocalServerForce(context.Context) { f.stoppedServer++ }
func (f *fakeHost) AllowQuitAndExit()                    { f.allowedQuit++ }

func (f *fakeHost) AgentSurfaces(_ *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaceSpec{PopoverBg: p.SurfaceRaised, PopoverBorder: p.Border}
}
func (f *fakeHost) ChatTones(_ *ui.Theme, p kit.Palette) (ui.Color, ui.Color, ui.Color) {
	return p.Muted, p.Muted, p.Border
}
func (f *fakeHost) PillMotionDisabled(*ui.Context) bool                                 { return true }
func (f *fakeHost) HD2DEnergyScale(*ui.Context) float32                                 { return 1 }
func (f *fakeHost) MonoFontFamily() string                                              { return "monospace" }
func (f *fakeHost) ScaledCardMonoFont(base float32) float32                             { return base }
func (f *fakeHost) RenderNoticeBanner(*ui.Context, kit.Palette, string, string, string) {}
func (f *fakeHost) StyleTrayFieldSurface(*ui.Context, ui.Element, bool, kit.Palette)    {}
func (f *fakeHost) RenderPopoverActionButton(*ui.Context, PopoverButtonOpts)            {}
func (f *fakeHost) RenderAgentMarkdown(c *ui.Context, opts AgentMarkdownOpts) ui.Element {
	if f.agentMarkdown != nil {
		return f.agentMarkdown(c, opts)
	}
	return ui.Text(c, opts.Source)
}

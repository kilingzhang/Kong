package gitpanel

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// CardPalette holds header and diff-line semantic colors for diff rendering.
type CardPalette struct {
	HeaderBg ui.Color
	Sep      ui.Color
	AddBg    ui.Color
	DelBg    ui.Color
	HunkBg   ui.Color
}

// SelectionOverlayArgs groups parameters for rendering panel-wide selection chrome.
type SelectionOverlayArgs struct {
	Theme      *ui.Theme
	Palette    kit.Palette
	Tones      kit.AgentTones
	Tx         locales.Messages
	BlockID    string
	SurfaceKey string
}

// AdaptiveSheetGestureOpts configures drag-to-dismiss behavior for adaptive modal sheets.
type AdaptiveSheetGestureOpts struct {
	Key              string
	Sheet            bool
	Open             *bool
	OnDismiss        func()
	BaseAlpha        float32
	BorderColor      ui.Color
	DragHeaderHeight float32
	TrackUnderlay    bool
}

// Host supplies layout resolution, git RPCs, theme colors, and review overlays required by Controller.
type Host interface {
	ResolveTarget(blockID string) (serverID, rootPath, baseRef string, ok bool)
	SetBlockBaseRef(blockID, baseRef string)
	BlockFileListHeight(blockID string) float32
	SetBlockFileListHeight(blockID string, h float32)
	BlockLastHeight(blockID string) float32
	NormalizeServerID(serverID string) string

	GitSummary(serverID, rootPath, baseRef string, force bool) (kongrpc.FSGitSummaryOutput, bool, string)
	FetchBranches(serverID, rootPath string, onDone func(kongrpc.FSGitBranchesOutput, error))
	FetchDiff(serverID string, in kongrpc.FSGitDiffInput, onDone func(kongrpc.FSGitDiffOutput, error))
	InvalidateAllWindows()

	Tx(c *ui.Context) locales.Messages
	AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones
	AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec
	CardColors(t *ui.Theme, p kit.Palette, tones kit.AgentTones) CardPalette
	MotionDisabled(c *ui.Context) bool
	DisclosureAnim() ui.Animation
	AnimateProgress(el ui.Element, key string, open bool, c *ui.Context) float32
	UseTouchUI(c *ui.Context) bool
	TouchControlSize(c *ui.Context, standard float32) float32
	TouchHapticSelection(c *ui.Context)
	TouchHapticLight(c *ui.Context)
	TouchHapticSuccess(c *ui.Context)
	MonoFontFamily() string
	ScaledCardMonoFont(base float32) float32
	DockedComposerBottomInset() float32
	Msg() locales.Messages
	Viewport() kit.ViewportProfile

	IsRightPanelSubBlock(blockID string) bool
	AttachSelectable(c *ui.Context, blockID string, src kit.TextSelectionSource, el ui.Element)
	RenderSelectionOverlay(c *ui.Context, root ui.Element, args SelectionOverlayArgs)
	RenderSummaryActionButton(c *ui.Context, p kit.Palette, surf kit.AgentSurfaceSpec, tx locales.Messages, blockID string, disableMotion bool)
	OpenFilePreview(blockID, serverID, rootPath, relPath string)
	// AttachFileMenu gives a file of the list the ways to save it to the device
	// in hand, on a right click or a long press.
	AttachFileMenu(c *ui.Context, p kit.Palette, row ui.Element, key, serverID, rootPath, relPath string)
	RenderMobileTopScrollEdge(c *ui.Context, key string, bg ui.Color, height float32)

	SendReviewCommentsToAgent(c *ui.Context, blockID, formattedText string) bool
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts AdaptiveSheetGestureOpts) bool
}

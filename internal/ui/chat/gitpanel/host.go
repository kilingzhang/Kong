package gitpanel

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// CardPalette holds header and diff-line semantic colors for diff rendering.
type CardPalette struct {
	HeaderBg s.Color
	Sep      s.Color
	AddBg    s.Color
	DelBg    s.Color
	HunkBg   s.Color
}

// SelectionOverlayArgs groups parameters for rendering panel-wide selection chrome.
type SelectionOverlayArgs struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	BlockID string
	// SurfaceKey names what the text is of: another file is another surface.
	SurfaceKey func() string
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

	Tx() locales.Messages
	AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones
	AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec
	CardColors(t *ui.Theme, p kit.Palette, tones kit.AgentTones) CardPalette
	MonoFontFamily() string
	ScaledCardMonoFont(base float32) float32
	DockedComposerBottomInset() float32
	Viewport() kit.ViewportProfile

	IsRightPanelSubBlock(blockID string) bool
	AttachSelectable(blockID string, src kit.TextSelectionSource, el ui.Element)
	RenderSelectionOverlay(root ui.Element, args SelectionOverlayArgs)
	RenderSummaryActionButton(p kit.Palette, surf kit.AgentSurfaceSpec, tx locales.Messages, blockID string)
	OpenFilePreview(blockID, serverID, rootPath, relPath string)
	// AttachFileMenu gives a file of the list the ways to save it to the device
	// in hand, on a right click or a long press.
	AttachFileMenu(p kit.Palette, row ui.Element, key, serverID, rootPath, relPath string)

	SendReviewCommentsToAgent(blockID, formattedText string) bool
}

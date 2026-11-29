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

// DiffRowCommentsArgs groups parameters for rendering inline review comments under one diff row.
type DiffRowCommentsArgs struct {
	Palette       kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	BlockID       string
	ScopeKey      string
	FilePath      string
	MaxLine       int
	Row           kit.DiffRow
	Rendered      map[string]bool
	DisableMotion bool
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
	MonoFontFamily() string
	ScaledCardMonoFont(base float32) float32
	DockedComposerBottomInset() float32

	IsRightPanelSubBlock(blockID string) bool
	AttachSelectable(c *ui.Context, blockID string, src kit.TextSelectionSource, el ui.Element)
	RenderSelectionOverlay(c *ui.Context, root ui.Element, args SelectionOverlayArgs)
	RenderSummaryActionButton(c *ui.Context, p kit.Palette, surf kit.AgentSurfaceSpec, tx locales.Messages, blockID string, disableMotion bool)
	OpenFilePreview(blockID, serverID, rootPath, relPath string)
	RenderMobileTopScrollEdge(c *ui.Context, key string, bg ui.Color, height float32)

	ReviewScopeKey(serverID, rootPath string) string
	ReviewScopeCount(scopeKey string) int
	HasFileReviewComments(scopeKey, filePath string) bool
	IsDiffRowInReviewRange(scopeKey, filePath string, row kit.DiffRow) bool
	OpenReviewCommentEditor(blockID, scopeKey, filePath string, line, maxLine int, side, snippet string)
	RenderDiffRowInlineComments(c *ui.Context, args DiffRowCommentsArgs)
	RenderReviewBottomBar(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, blockID, reviewScope string, disableMotion bool)
	RenderReviewEditorModal(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, blockID string)
}

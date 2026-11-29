package gitpanel

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeTarget struct {
	serverID       string
	rootPath       string
	baseRef        string
	fileListHeight float32
	lastHeight     float32
}

type fakeHost struct {
	targets      map[string]*fakeTarget
	summaryCalls int
	summaryFn    func(serverID, rootPath, baseRef string, force bool) (kongrpc.FSGitSummaryOutput, bool, string)
	diffCalls    int
	branchCalls  int
	invalids     int
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		targets: make(map[string]*fakeTarget),
	}
}

func (f *fakeHost) ResolveTarget(blockID string) (string, string, string, bool) {
	t, ok := f.targets[blockID]
	if !ok {
		return "", "", "", false
	}
	return t.serverID, t.rootPath, t.baseRef, true
}

func (f *fakeHost) SetBlockBaseRef(blockID, baseRef string) {
	if t := f.targets[blockID]; t != nil {
		t.baseRef = baseRef
	}
}

func (f *fakeHost) BlockFileListHeight(blockID string) float32 {
	if t := f.targets[blockID]; t != nil {
		return t.fileListHeight
	}
	return 0
}

func (f *fakeHost) SetBlockFileListHeight(blockID string, h float32) {
	if t := f.targets[blockID]; t != nil {
		t.fileListHeight = h
	}
}

func (f *fakeHost) BlockLastHeight(blockID string) float32 {
	if t := f.targets[blockID]; t != nil {
		return t.lastHeight
	}
	return 0
}

func (f *fakeHost) NormalizeServerID(serverID string) string {
	s := strings.TrimSpace(serverID)
	if s == "" {
		return localServerID
	}
	return s
}

func (f *fakeHost) GitSummary(serverID, rootPath, baseRef string, force bool) (kongrpc.FSGitSummaryOutput, bool, string) {
	f.summaryCalls++
	if f.summaryFn != nil {
		return f.summaryFn(serverID, rootPath, baseRef, force)
	}
	return kongrpc.FSGitSummaryOutput{}, false, ""
}

func (f *fakeHost) FetchBranches(_, _ string, onDone func(kongrpc.FSGitBranchesOutput, error)) {
	f.branchCalls++
	if onDone != nil {
		onDone(kongrpc.FSGitBranchesOutput{IsRepo: true}, nil)
	}
}

func (f *fakeHost) FetchDiff(_ string, _ kongrpc.FSGitDiffInput, onDone func(kongrpc.FSGitDiffOutput, error)) {
	f.diffCalls++
	if onDone != nil {
		onDone(kongrpc.FSGitDiffOutput{}, nil)
	}
}

func (f *fakeHost) InvalidateAllWindows() {
	f.invalids++
}

func (f *fakeHost) Tx(_ *ui.Context) locales.Messages {
	return locales.In("en")
}

func (f *fakeHost) AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return kit.AgentChatTones(1, t, p)
}

func (f *fakeHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(1, t, p)
}

func (f *fakeHost) CardColors(_ *ui.Theme, p kit.Palette, _ kit.AgentTones) CardPalette {
	return CardPalette{HeaderBg: p.SurfaceRaised, Sep: p.Border}
}

func (f *fakeHost) MotionDisabled(_ *ui.Context) bool { return true }
func (f *fakeHost) DisclosureAnim() ui.Animation      { return ui.Animation{} }
func (f *fakeHost) AnimateProgress(el ui.Element, key string, open bool, _ *ui.Context) float32 {
	return el.Jump(key, kit.BoolToFloat(open))
}
func (f *fakeHost) UseTouchUI(_ *ui.Context) bool                     { return false }
func (f *fakeHost) TouchControlSize(_ *ui.Context, s float32) float32 { return s }
func (f *fakeHost) TouchHapticSelection(_ *ui.Context)                {}
func (f *fakeHost) TouchHapticLight(_ *ui.Context)                    {}
func (f *fakeHost) MonoFontFamily() string                            { return "Menlo" }
func (f *fakeHost) ScaledCardMonoFont(base float32) float32           { return base }
func (f *fakeHost) DockedComposerBottomInset() float32                { return 0 }
func (f *fakeHost) IsRightPanelSubBlock(_ string) bool                { return false }
func (f *fakeHost) AttachSelectable(_ *ui.Context, _ string, _ kit.TextSelectionSource, _ ui.Element) {
}
func (f *fakeHost) RenderSelectionOverlay(_ *ui.Context, _ ui.Element, _ SelectionOverlayArgs) {}
func (f *fakeHost) RenderSummaryActionButton(_ *ui.Context, _ kit.Palette, _ kit.AgentSurfaceSpec, _ locales.Messages, _ string, _ bool) {
}
func (f *fakeHost) OpenFilePreview(_, _, _, _ string)                            {}
func (f *fakeHost) RenderMobileTopScrollEdge(_ *ui.Context, _ string, _ ui.Color, _ float32) {}
func (f *fakeHost) ReviewScopeKey(serverID, rootPath string) string {
	return f.NormalizeServerID(serverID) + "::" + strings.TrimSpace(rootPath)
}
func (f *fakeHost) ReviewScopeCount(_ string) int                      { return 0 }
func (f *fakeHost) HasFileReviewComments(_, _ string) bool             { return false }
func (f *fakeHost) IsDiffRowInReviewRange(_, _ string, _ kit.DiffRow) bool { return false }
func (f *fakeHost) OpenReviewCommentEditor(_, _, _ string, _, _ int, _, _ string) {}
func (f *fakeHost) RenderDiffRowInlineComments(_ *ui.Context, _ DiffRowCommentsArgs) {}
func (f *fakeHost) RenderReviewBottomBar(_ *ui.Context, _ kit.Palette, _ kit.AgentTones, _ locales.Messages, _, _ string, _ bool) {
}
func (f *fakeHost) RenderReviewEditorModal(_ *ui.Context, _ kit.Palette, _ kit.AgentTones, _ locales.Messages, _ string) {
}
